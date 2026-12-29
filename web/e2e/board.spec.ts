import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { type Locator, type Page, type Response, type Route, expect, test } from "@playwright/test";
import type { Board } from "../app/api";
import { modeRules, settableModes } from "../app/delivery-modes.gen";
import { ReadProgress } from "../app/read-progress";
import { openPanelSections } from "./panel-open";

// One isolated machine: its own home directory, local server port and aboard binary
// built with the UI embedded. Nothing touches the real home directory.
const repo = resolve(__dirname, "../..");
const home = mkdtempSync(join(tmpdir(), "aboard-web-e2e-"));
const bin = join(home, "aboard");
let env: Record<string, string | undefined> = {};

function aboard(...args: string[]): string {
  return execFileSync(bin, args, { cwd: env.HOME ?? home, env: env as NodeJS.ProcessEnv, encoding: "utf8" });
}

function freePort(): Promise<number> {
  return new Promise((done, fail) => {
    const srv = createServer();
    srv.on("error", fail);
    srv.listen(0, "127.0.0.1", () => {
      const { port } = srv.address() as { port: number };
      srv.close(() => done(port));
    });
  });
}

test.beforeAll(async () => {
  execFileSync("go", ["build", "-tags", "ui,webtest", "-o", bin, "./server/cmd/aboard"], { cwd: repo, stdio: "inherit" });
  env = {
    PATH: process.env.PATH,
    HOME: home,
    USER: "alex",
    XDG_CONFIG_HOME: join(home, ".config"),
    XDG_DATA_HOME: join(home, ".local", "share"),
    XDG_STATE_HOME: join(home, ".local", "state"),
    ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}`,
    BROWSER: "true", // the test opens the link itself
  };
});

test.afterAll(() => {
  try {
    aboard("down");
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
});

// The board view runs under a strict Content-Security-Policy; every test fails if the
// browser reports breaking it, which would mean a script the policy doesn't allow.
let violations: string[] = [];
test.beforeEach(async ({ page }, testInfo) => {
  violations = [];
  if (!testInfo.tags.includes("@panel-default")) await openPanelSections(page);
  page.on("console", (m) => {
    if (m.text().includes("Content Security Policy")) violations.push(m.text());
  });
});
test.afterEach(async ({ page }) => {
  expect(violations).toEqual([]);
  // A test that holds requests may leave one in flight as it ends; it isn't answered.
  await page.unrouteAll({ behavior: "ignoreErrors" });
});

// hoverUntil hovers a target and runs check, moving the pointer away and hovering again
// until check passes. The timeline re-pins as it loads and can move a target from under
// the pointer, so a single hover may never open its tooltip.
async function hoverUntil(page: Page, target: Locator, check: () => Promise<void>) {
  await expect(async () => {
    await page.mouse.move(0, 0);
    await target.hover();
    await check();
  }).toPass();
}

// base is the local server's address, as aboard open links to it.
function base(): string {
  return `http://${env.ABOARD_LOCAL_ADDR}`;
}

// openLink opens an aboard open link in a browser with no session, as alex: the page asks
// first, naming alex, and signs in on Continue. It returns the page's response.
async function openLink(page: Page, url: string): Promise<Response | null> {
  const resp = await page.goto(url);
  await expect(page.getByRole("heading", { name: /^Sign in to .* as @alex\?$/ })).toBeVisible();
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
  return resp;
}

// agentToken reads an agent's token from the isolated home's saved credentials, to act
// as that agent's delivery daemon would. board picks among agents of the same name.
function agentToken(name: string, board?: string): string {
  const found = execFileSync("find", [home, "-name", "credentials.json"], { encoding: "utf8" }).trim().split("\n")[0];
  const creds = JSON.parse(readFileSync(found, "utf8")) as { agents: { name: string; board: string; token: string }[] };
  const agent = creds.agents.find((a) => a.name === name && (board === undefined || a.board === board));
  if (!agent) throw new Error(`no saved token for ${name}`);
  return agent.token;
}

test("temporary web servers can provision more than thirty agents without throttling", async ({ request }) => {
  const probeHome = mkdtempSync(join(tmpdir(), "aboard-web-joins-"));
  const probeEnv: NodeJS.ProcessEnv = { ...env, NODE_ENV: "test", HOME: probeHome, ABOARD_HOME: join(probeHome, "aboard"), ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}` };
  const run = (...args: string[]) => execFileSync(bin, args, { cwd: probeHome, env: probeEnv, encoding: "utf8" });
  try {
    run("board", "new", "join-limit", "--json");
    const key = readFileSync(join(probeHome, "aboard/config/local-owner-token"), "utf8").trim();
    for (let i = 0; i < 35; i++) {
      const response = await request.post(`http://${probeEnv.ABOARD_LOCAL_ADDR}/v1/join`, {
        headers: { Authorization: `Bearer ${key}` },
        data: { board: "join-limit", role: "member", name: `join-${i}`, harness: "codex", session: `codex:join-${i}` },
      });
      expect(response.status(), `join ${i}: ${await response.text()}`).toBe(201);
    }
  } finally {
    try { run("down"); } finally { rmSync(probeHome, { recursive: true, force: true }); }
  }
});

test("the board view shows the room live, posts as the person and verifies the record", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--title", "Docs review", "--json"));
  aboard("join", pair.join.line);

  const open = JSON.parse(aboard("open", "--board", pair.board.name, "--json"));
  expect(open.url).toMatch(/\/#code=abl_[^&]+&board=writer-reviewer$/);
  await openLink(page, open.url);

  // The page swaps the code for a session in a cookie its scripts can't read: the address
  // bar loses the code, and nothing secret is in the page's storage.
  await expect(page).toHaveURL(/\/\?board=writer-reviewer$/);
  expect(page.url()).not.toContain("code");
  expect(await page.evaluate(() => document.cookie)).toBe("");
  const cookies = await page.context().cookies();
  expect(cookies.map((c) => [c.name.startsWith("aboard_session_"), c.httpOnly, c.sameSite, c.value.startsWith("abb_")])).toEqual([
    [true, true, "Lax", true],
  ]);
  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
  expect(stored).not.toContain("abb_");
  expect(stored).not.toContain("abh_");

  // The header shows the board's title with its name beside it.
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Docs review");
  await expect(page.getByRole("heading", { level: 1 })).toContainText("writer-reviewer");

  // The tab shows Aboard's icon: every icon the head links to is served with its type.
  const icons = await page.locator('link[rel="icon"], link[rel="apple-touch-icon"]').evaluateAll((links) =>
    links.map((l) => [(l as HTMLLinkElement).href, l.getAttribute("type") ?? ""]),
  );
  expect(icons.map(([, type]) => type).sort()).toEqual(["image/png", "image/png", "image/svg+xml"]);
  for (const [href, type] of icons) {
    const resp = await page.request.get(href);
    expect(resp.status()).toBe(200);
    expect(resp.headers()["content-type"]).toBe(type);
  }

  // The top bar says who you are, on which server, and keeps this browser's theme.
  const account = page.getByRole("button", { name: /^You are alex/ });
  await expect(account).toContainText("alex");
  await account.click();
  const menu = page.locator(".account-menu");
  await expect(menu).toContainText("This computer (local)");
  await expect(menu).not.toContainText("Admin");
  await page.getByRole("menuitemradio", { name: "Dark" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.getByRole("button", { name: /^You are alex/ }).click();
  await page.getByRole("menuitemradio", { name: "Same as this computer" }).click();
  await expect(page.locator("html")).not.toHaveAttribute("data-theme", /./);
  await page.keyboard.press("Escape");

  // A new board says what to do next, shows the starter policy and its verified record.
  await expect(page.getByText("Nothing has been said on this board yet.")).toBeVisible();
  await expect(page.getByRole("banner").getByText("Starter policy")).toBeVisible();
  await expect(page.locator(".record")).toContainText(/Record verified · \d+ events/);
  // The header shows Aboard's own mark, drawn from the theme's colours.
  const mark = page.getByRole("banner").getByRole("link", { name: "aboard" }).locator("svg");
  await expect(mark.locator("rect")).toHaveCount(3);

  // The left panel is navigation only: the boards, the current one selected, each with
  // its message count. Nothing about one board sits there.
  const nav = page.getByRole("complementary", { name: "Boards" });
  await expect(nav.getByRole("navigation", { name: "Boards" }).getByRole("link", { name: /Docs review/ })).toHaveAttribute(
    "aria-current",
    "page",
  );
  await expect(nav.locator(".unread-count")).toHaveCount(0);
  await expect(nav.locator(".charter, .record, .agent")).toHaveCount(0);
  await expect(nav).not.toContainText("Rules Aboard enforces");

  // The right panel is this board, headed by its title, in sections: agents, charter,
  // rules and details. Without a current session report, the status is unknown here and in the
  // "Now:" line.
  const crew = page.getByRole("complementary", { name: "Docs review" });
  for (const section of ["Agents", "Charter", "Rules Aboard enforces", "Details"]) {
    await expect(crew.getByRole("heading", { level: 3, name: section })).toBeVisible();
  }
  await expect(crew.getByRole("button", { name: "Add an agent" })).toBeVisible();
  await expect(crew.locator('[data-agent="writer"]')).toBeVisible();
  await expect(crew.locator('[data-agent="reviewer"]')).toContainText("session status unknown");
  await expect(page.locator(".now")).toContainText("2 agents with unknown session status");
  await expect(crew.locator(".board-facts")).toContainText("writer-reviewer");
  await expect(crew.locator(".board-facts")).toContainText("Starter policy");

  // The charter reads as paragraphs, not the template's hard line breaks, and both the
  // charter and the enforced rules explain themselves.
  const charter = page.locator(".charter");
  await expect(charter.locator("p").first()).toContainText("one document together. The writer drafts");
  await hoverUntil(page, page.getByRole("button", { name: "About Charter" }), async () => {
    await expect(page.locator(".help-text").first()).toContainText("Every agent reads it when it joins", { timeout: 2000 });
  });
  await page.mouse.move(0, 0);
  await page.getByRole("button", { name: "About Rules Aboard enforces" }).focus();
  await expect(page.locator(".help-text").first()).toContainText("checked by the server on every message");

  // The message box is one field, marked focused while any part of it has focus.
  const field = page.locator(".composer-field");
  await expect(field).not.toHaveAttribute("data-focused", /./);
  await page.getByRole("combobox", { name: "Message everyone" }).focus();
  await expect(field).toHaveAttribute("data-focused", "true");
  await page.getByRole("combobox", { name: "Message everyone" }).blur();
  await expect(field).not.toHaveAttribute("data-focused", /./);

  // Joins show inline as board events; the Filter panel hides them, a chip says so, and
  // removing the chip shows them again.
  const joins = page.locator(".board-event", { hasText: "reviewer joined as reviewer" });
  await expect(joins).toBeVisible();
  await page.getByRole("button", { name: "Filter" }).click();
  await page.getByRole("menuitemcheckbox", { name: "Show board events" }).click();
  await page.keyboard.press("Escape");
  await expect(joins).toHaveCount(0);
  await page.getByRole("button", { name: "Remove filter: Board events hidden" }).click();
  await expect(joins).toBeVisible();

  // A message from the CLI arrives live, as text, never HTML.
  aboard("say", "--as", "writer", "--to", "@reviewer", "Draft is in notes.md. <b>not bold</b>");
  await expect(page.getByText("Draft is in notes.md. <b>not bold</b>")).toBeVisible();
  await expect(page.locator(".message b")).toHaveCount(0);

  // Presence reported for an agent shows in who's here, without a reload.
  const resp = await fetch(`http://${env.ABOARD_LOCAL_ADDR}/v1/me/presence`, {
    method: "PUT",
    headers: { Authorization: `Bearer ${agentToken("reviewer")}`, "Content-Type": "application/json" },
    body: JSON.stringify({ presence: "working" }),
  });
  expect(resp.status).toBe(200);
  await expect(crew.locator('[data-agent="reviewer"] .presence')).toHaveText("working");

  // The browser posts as the person; the CLI reads it back.
  await page.getByRole("combobox", { name: "Message everyone" }).fill("Thanks both. Ship it after the review.");
  await page.getByRole("button", { name: "Post" }).click();
  await expect(page.locator(".message", { hasText: "Ship it after the review." })).toContainText("You");
  const read = JSON.parse(aboard("read", "--as", "writer", "--json"));
  const mine = read.messages.find((m: { body: string }) => m.body === "Thanks both. Ship it after the review.");
  expect(mine.from.kind).toBe("human");
  expect(mine.to).toEqual(["all"]);
  await expect(page.locator(".record")).toContainText(/Record verified · \d+ events/);

  // Messages from one sender in a row share one header; another sender starts a new one.
  aboard("say", "--as", "writer", "--to", "@reviewer", "Second thought: the intro needs a diagram.");
  aboard("say", "--as", "writer", "--to", "@reviewer", "And the glossary link is broken.");
  aboard("say", "--as", "reviewer", "--to", "@writer", "Agreed, I'll sketch one.");
  await expect(page.locator(".message", { hasText: "Second thought" })).not.toHaveAttribute("data-grouped", "true");
  await expect(page.locator(".message", { hasText: "And the glossary link" })).toHaveAttribute("data-grouped", "true");
  await expect(page.locator(".message", { hasText: "Agreed, I'll sketch one." })).not.toHaveAttribute("data-grouped", "true");

  for (const body of ["Second thought", "And the glossary link"]) {
    const row = page.locator(".message", { hasText: body });
    await expect(row.locator(".message-seq")).toHaveText("#" + await row.getAttribute("data-seq"));
    await expect(row.locator(".message-stamp time")).toHaveText(/^\d{2}:\d{2}$/);
    await expect(row.locator(".message-stamp time")).toHaveAttribute("datetime", /T/);
  }

  // Clicking a member in Who's here filters the timeline to them; the chip removes it.
  const writerSays = page.locator(".message", { hasText: "Draft is in notes.md." });
  const reviewerSays = page.locator(".message", { hasText: "Agreed, I'll sketch one." });
  // An agent's row opens its details: role, harness, delivery, its latest message and
  // all its messages.
  await crew.locator('[data-agent="reviewer"] .agent-row').click();
  const details = crew.getByRole("dialog", { name: "reviewer's details" });
  await expect(details).toContainText("Role");
  await expect(details.locator(".latest-message")).toContainText("Agreed, I'll sketch one.");
  await details.getByRole("button", { name: "All its messages" }).click();
  await expect(details).toBeHidden();
  await expect(page.getByRole("button", { name: "Remove filter: From reviewer" })).toBeVisible();
  await expect(writerSays).toHaveCount(0);
  await expect(reviewerSays).toBeVisible();
  await page.getByRole("button", { name: "Remove filter: From reviewer" }).click();
  await expect(writerSays).toBeVisible();

  // The Filter panel does the same, with the API's filters.
  await page.getByRole("button", { name: "Filter" }).click();
  await page.getByRole("menuitem", { name: /^From/ }).click();
  await page.getByRole("menuitemradio", { name: "writer" }).click();
  await page.keyboard.press("Escape");
  const chip = page.getByRole("button", { name: "Remove filter: From writer" });
  await expect(chip).toBeVisible();
  await expect(reviewerSays).toHaveCount(0);
  await expect(writerSays).toBeVisible();
  await chip.click();
  await expect(chip).toHaveCount(0);
  await expect(reviewerSays).toBeVisible();

  // The selected board shows only messages the person has not seen, not its total.
  await expect.poll(() => unreadOn("writer-reviewer")).toBe(0);
  await expect(nav.locator(".unread-count")).toHaveCount(0);

  // A closed section and a side panel collapsed to its strip stay that way after a
  // reload, and open again.
  await page.setViewportSize({ width: 1280, height: 800 });
  await crew.getByRole("button", { name: "Charter", exact: true }).click();
  await expect(charter).toBeHidden();
  await page.getByRole("button", { name: "Hide board panel" }).click();
  await expect(crew.locator('[data-agent="writer"]')).toBeHidden();
  await page.reload();
  await expect(page.getByRole("button", { name: "Show board panel" })).toBeVisible();
  await expect(crew.locator('[data-agent="writer"]')).toBeHidden();
  await page.getByRole("button", { name: "Show board panel" }).click();
  await expect(crew.locator('[data-agent="writer"]')).toBeVisible();
  await expect(charter).toBeHidden();
  await crew.getByRole("button", { name: "Charter", exact: true }).click();
  await expect(charter).toBeVisible();

  // The board's title in the header opens the board panel, even when hidden, at Details,
  // and opens that section if it was closed.
  await crew.getByRole("button", { name: "Details", exact: true }).click();
  await expect(crew.locator(".board-facts")).toBeHidden();
  await page.getByRole("button", { name: "Hide board panel" }).click();
  await hoverUntil(page, page.getByRole("button", { name: /Docs review.*board details/ }), async () => {
    await expect(page.getByRole("tooltip")).toHaveText("Board details", { timeout: 2000 });
  });
  await page.getByRole("button", { name: /Docs review.*board details/ }).click();
  await expect(crew.locator(".board-facts")).toBeInViewport();
  await expect(crew.getByRole("button", { name: "Details", exact: true })).toBeFocused();
  await expect(page.getByRole("button", { name: "Hide board panel" })).toBeVisible();

  await page.screenshot({ path: process.env.ABOARD_SCREENSHOT ?? "test-results/board-view.png", fullPage: true });

  // The list of boards shows the title, the name beside it, and the board's facts.
  await page.getByRole("link", { name: "aboard" }).click();
  const row = page.locator(".board-row", { hasText: "Docs review" });
  await expect(row.getByRole("link", { name: "Docs review" })).toBeVisible();
  await expect(row).toContainText("writer-reviewer");
  await expect(row).toContainText("2 agents");
  await expect(row).toContainText("Starter policy");
  // The count comes from the board itself: five messages were posted above.
  await expect(row.locator(".messages")).toContainText("5");
  aboard("say", "--as", "reviewer", "--to", "@writer", "One more.");
  await expect(row.locator(".messages")).toContainText("6");

  // The session outlasts a restart of the server; once the person ends it, the page shows
  // the login page.
  aboard("down");
  aboard("up");
  await page.reload();
  await expect(page.locator(".board-row", { hasText: "Docs review" })).toBeVisible();
  aboard("logout", "--browsers");
  await page.reload();
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();
});

test("a Help button beside the account menu opens the keys sheet, which lists [ and ] and links the docs", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Help check", "--json"));
  await openLink(page, JSON.parse(aboard("open", "--board", pair.board.name, "--json")).url);
  await page.setViewportSize({ width: 1280, height: 800 });
  const help = page.getByRole("button", { name: "Help and keyboard shortcuts" });
  await expect(help).toBeVisible();
  await hoverUntil(page, help, async () => {
    await expect(page.getByRole("tooltip").getByText("Help")).toBeVisible({ timeout: 2000 });
  });
  await help.click();
  const sheet = page.getByRole("dialog", { name: "Keys on a board" });
  await expect(sheet).toBeVisible();
  await expect(sheet).toContainText("Previous / next: Inbox and boards");
  await expect(sheet.locator("kbd", { hasText: /^\[$/ }).first()).toBeVisible();
  await expect(sheet.locator("kbd", { hasText: /^\]$/ }).first()).toBeVisible();
  await expect(sheet.getByRole("link", { name: "docs" })).toHaveAttribute("href", "https://docs.comeaboard.dev");
});

test("the board panel's sections start closed, keep what the person opens across a reload and toggle by keyboard", { tag: "@panel-default" }, async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Collapsed check", "--json"));
  const board: string = pair.board.name;
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  await page.setViewportSize({ width: 1280, height: 800 });
  const panel = page.getByRole("complementary", { name: "Collapsed check" });
  const names = ["Agents", "Charter", "Rules Aboard enforces", "Details"];
  const head = (name: string) => panel.getByRole("button", { name, exact: true });

  // Every header shows with its chevron and help button, and every section is closed.
  for (const name of names) await expect(head(name)).toHaveAttribute("aria-expanded", "false");
  await expect(panel.getByRole("button", { name: "About Rules Aboard enforces" })).toBeVisible();
  await expect(panel.locator('[data-agent="writer"]')).toBeHidden();
  await expect(panel.locator(".board-facts")).toBeHidden();

  // Opening one persists across a reload; the others stay closed.
  await head("Details").click();
  await expect(panel.locator(".board-facts")).toBeVisible();
  await page.reload();
  await expect(head("Details")).toHaveAttribute("aria-expanded", "true");
  await expect(panel.locator(".board-facts")).toBeVisible();
  for (const name of ["Agents", "Rules Aboard enforces"]) await expect(head(name)).toHaveAttribute("aria-expanded", "false");

  // Enter and Space toggle a header from the keyboard.
  await head("Rules Aboard enforces").focus();
  await page.keyboard.press("Enter");
  await expect(head("Rules Aboard enforces")).toHaveAttribute("aria-expanded", "true");
  await page.keyboard.press("Space");
  await expect(head("Rules Aboard enforces")).toHaveAttribute("aria-expanded", "false");
  await head("Agents").focus();
  await page.keyboard.press("Space");
  await expect(panel.locator('[data-agent="writer"]')).toBeVisible();
});

test("an agent whose session reports a delivery warning shows it on its row, with the step that fixes it", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Warning check", "--json"));
  aboard("join", pair.join.line);
  const board: string = pair.board.name;
  const report = async (body: Record<string, string>) => {
    const resp = await fetch(`${base()}/v1/me/presence`, {
      method: "PUT",
      headers: { Authorization: `Bearer ${agentToken("reviewer", board)}`, "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    expect(resp.status).toBe(200);
  };
  // Reported before the page opens: the members list carries it.
  await report({ presence: "idle", delivery_warning: "codex_no_daemon" });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const panel = page.getByRole("complementary", { name: "Warning check" });
  const warning = panel.locator('[data-agent="reviewer"] .delivery-warning');
  await expect(warning).toContainText("Messages can't reach it on their own.");
  await expect(warning).toContainText("Codex is running with --no-daemon. Restart Codex without it.");
  await expect(panel.locator('[data-agent="writer"] .delivery-warning')).toHaveCount(0);

  // A later report changes it live: under Orca, the step names Orca's setting. The page
  // rereads the members on each new head; a reread the server answered before the report
  // and that reaches the page after it must not bring the old warning back. The test
  // holds one such answer until the report's live update has shown.
  const orca = "set export ORCA_CODEX_ISOLATE=0 in ~/.zshrc or run command codex, then restart Codex.";
  let answered: () => void = () => {};
  const read = new Promise<void>((done) => (answered = done));
  let release: () => void = () => {};
  const held = new Promise<void>((done) => (release = done));
  await page.route(
    `**/v1/boards/${board}/members`,
    async (route) => {
      const stale = await route.fetch();
      answered();
      await held;
      await route.fulfill({ response: stale });
    },
    { times: 1 },
  );
  const posted = await fetch(`${base()}/v1/boards/${board}/messages`, {
    method: "POST",
    headers: { Authorization: `Bearer ${agentToken("writer", board)}`, "Content-Type": "application/json" },
    body: JSON.stringify({ body: "A new head, so the page rereads the members." }),
  });
  expect(posted.status).toBe(201);
  await read;
  await report({ presence: "idle", delivery_warning: "codex_no_daemon_orca" });
  await expect(warning).toContainText(orca);
  release();
  // The reread is done once the message it brought shows.
  await expect(page.getByText("A new head, so the page rereads the members.")).toBeVisible();
  await expect(warning).toContainText(orca);
  await page.unroute(`**/v1/boards/${board}/members`);

  // A report without a warning clears it.
  await report({ presence: "idle" });
  await expect(warning).toHaveCount(0);
});

test("the board panel shows the board's details and adds an agent with a prompt the CLI can join with", async ({ page, context }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Invite check", "--json"));
  const board: string = pair.board.name;
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: new URL(open.url).origin });
  await openLink(page, open.url);

  // The board's title opens the board panel at Details, with the board's facts.
  await page.getByRole("button", { name: /Invite check.*board details/ }).click();
  const panel = page.getByRole("complementary", { name: "Invite check" });
  const details = panel.locator(".board-facts");
  await expect(details).toBeInViewport();
  await expect(details).toContainText(board);
  // The board's raw id isn't a fact a person needs: commands name the board.
  await expect(details).not.toContainText(pair.board.id);
  await expect(details).toContainText(new URL(open.url).origin);
  await expect(details).toContainText("Starter policy");

  // Copy details puts the facts on the clipboard as plain text.
  await details.getByRole("button", { name: "Copy details" }).click();
  await expect(details.locator(".copy-status")).toContainText("Copied");
  const facts = await page.evaluate(() => navigator.clipboard.readText());
  expect(facts).toContain(`Board: Invite check (${board})`);
  expect(facts).not.toContain(pair.board.id);
  expect(facts).toContain("Agents: 1\nPeople: 1");

  // Add an agent, at the top of the agents section, makes a code for the member role and
  // shows the prompt; picking another role (the board has several) makes a new one.
  await panel.getByRole("button", { name: "Add an agent" }).click();
  const add = panel.locator(".add-agent");
  await expect(add.locator(".invite-prompt")).toContainText(`Join Aboard board ${board} on `);
  await expect(add.locator(".invite-prompt")).toContainText(" as member with code ");
  await add.getByLabel("Joins as").selectOption("reviewer");
  await expect(add.locator(".invite-prompt")).toContainText(" as reviewer with code ");
  await expect(add).toContainText("Joins as reviewer. Works until");
  await add.getByRole("button", { name: "Copy prompt" }).click();
  await expect(add.locator(".copy-status")).toContainText("Copied");
  const prompt = await page.evaluate(() => navigator.clipboard.readText());
  const [line, sentence] = prompt.split("\n");
  expect(line).toMatch(new RegExp(`^Join Aboard board ${board} on localhost:\\d+ as reviewer with code [0-9A-Z]{3}-[0-9A-Z]{3}$`));
  expect(sentence).toBe("You have the Aboard skill. Join with this line, read the charter in the join output, then say hello on the board.");
  await expect(add.locator(".copy-status")).toBeEmpty();

  // Closing it puts focus back on the button.
  await add.getByRole("button", { name: "Close Add an agent" }).click();
  await expect(panel.getByRole("button", { name: "Add an agent" })).toBeFocused();

  // The copied prompt joins a new agent from the CLI, and it shows up on the board.
  const joined = JSON.parse(aboard("join", line, "--name", "invited", "--json"));
  expect(joined.board.name).toBe(board);
  expect(joined.agent.role).toBe("reviewer");
  await expect(panel.locator('[data-agent="invited"]')).toBeVisible();
});

// This machine's server is a local one, so the page is told it is on a team server
// (GET /v1/info) to show what a team server's people see; the rest is the real server.
test("on a team server, Add an agent gives the join command for the person's own agents, with no code", async ({ page, context }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Team invite", "--json"));
  const board: string = pair.board.name;
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: new URL(open.url).origin });
  await page.route("**/v1/info", async (route) => {
    const resp = await route.fetch();
    await route.fulfill({ response: resp, json: { ...(await resp.json()), mode: "team" } });
  });
  const codes: string[] = [];
  page.on("request", (r) => {
    if (r.url().includes("/join-codes")) codes.push(r.url());
  });
  await openLink(page, open.url);

  await page.getByRole("button", { name: /Team invite.*board details/ }).click();
  const panel = page.getByRole("complementary", { name: "Team invite" });
  await panel.getByRole("button", { name: "Add an agent" }).click();
  const add = panel.locator(".add-agent");
  const server = new URL(open.url).origin;
  await expect(add.locator(".invite-prompt")).toContainText(`aboard join --board ${board} --server ${server}`);
  await expect(add).toContainText("no code needed");
  await add.getByLabel("Joins as").selectOption("reviewer");
  await expect(add.locator(".invite-prompt")).toContainText(`aboard join --board ${board} --role reviewer --server ${server}`);
  await add.getByRole("button", { name: "Copy prompt" }).click();
  const prompt = await page.evaluate(() => navigator.clipboard.readText());
  expect(prompt.split("\n")).toEqual([
    `aboard join --board ${board} --role reviewer --server ${server}`,
    "You have the Aboard skill. Run this command to join, read the charter in the join output, then say hello on the board.",
  ]);
  expect(codes).toEqual([]);
});

// A guest's agents come only from guest codes, so the board view offers a guest no
// Add an agent.
test("a guest of a team server sees no Add an agent", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Guest view", "--json"));
  const board: string = pair.board.name;
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await page.route("**/v1/me", async (route) => {
    const resp = await route.fetch();
    await route.fulfill({ response: resp, json: { ...(await resp.json()), server_role: "guest" } });
  });
  await openLink(page, open.url);
  await page.getByRole("button", { name: /Guest view.*board details/ }).click();
  const panel = page.getByRole("complementary", { name: "Guest view" });
  await expect(panel.locator(".board-facts")).toBeVisible();
  await expect(panel.locator('[data-agent="writer"]')).toBeVisible();
  await expect(panel.getByRole("button", { name: "Add an agent" })).toHaveCount(0);
});

test("replies form threads that open in place, remember how they were left and surface what is new", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Threads", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const say = (...args: string[]) => JSON.parse(aboard("say", "--board", board, "--json", ...args)).message;
  const ask = say("--as", "writer", "--to", "@reviewer", "The retry design is in design.md. Can you review it?");
  const first = say("--as", "reviewer", "--reply", ask.id, "--to", "@writer", "The jitter range is too narrow.");
  say("--as", "writer", "--reply", first.id, "--to", "@reviewer", "Fair, switching to full jitter.");
  say("--as", "reviewer", "Tests pass locally.");

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);

  // The thread's first message says how many replies and when the last came; a reply to
  // a reply is in the same thread, and closed, the replies stay out of the timeline.
  const thread = page.locator(`[data-thread="${ask.id}"]`);
  const toggle = thread.locator(".thread-toggle");
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(toggle).toContainText("2 replies");
  await expect(toggle).toContainText("last just now");
  await expect(page.getByText("The jitter range is too narrow.")).toHaveCount(0);
  await expect(page.locator(".message", { hasText: "Tests pass locally." })).toBeVisible();

  // Opened, the replies show in order, one level deep, and stay open after a reload.
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(thread.locator(".reply .body")).toHaveText(["The jitter range is too narrow.", "Fair, switching to full jitter."]);
  await expect(thread.locator(".reply .message-seq").first()).toHaveText("#" + first.seq);
  await expect(thread.locator(".reply .message-stamp time").first()).toHaveText(/^\d{2}:\d{2}$/);
  await page.reload();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await toggle.click();
  await page.reload();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");

  // A reply that arrives while the thread is closed shows as new, there and in the "Now:"
  // line, which opens the thread at it.
  say("--as", "reviewer", "--reply", ask.id, "--to", "@writer", "One more: cap the delay.");
  await expect(thread.locator(".thread-new")).toHaveText("1 new");
  await expect(toggle).toContainText("3 replies");
  const fresh = page.locator(".now").getByRole("button", { name: "1 new reply in a thread" });
  await fresh.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(thread.locator(".message", { hasText: "One more: cap the delay." })).toBeInViewport();
  await expect(thread.locator(".thread-new")).toHaveCount(0);
  await expect(fresh).toHaveCount(0);

  // Replying in the thread posts a reply to its first message, shown in the thread.
  await thread.getByRole("button", { name: "Reply in thread" }).click();
  await expect(page.locator(".composer")).toContainText("Replying to writer");
  await page.getByRole("combobox", { name: "Message writer and reviewer" }).fill("Looks good once the cap is in.");
  await page.getByRole("button", { name: "Post" }).click();
  await expect(thread.locator(".message", { hasText: "Looks good once the cap is in." })).toContainText("You");
  expect(aboard("read", "--as", "writer", "--board", board, "--thread", String(ask.seq))).toContain("Looks good once the cap is in.");

  // A question to the person inside a closed thread still waits for them: in the thread,
  // and in the "Now:" line, which opens the thread at the question.
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  say("--as", "reviewer", "--reply", ask.id, "--to", "@alex", "--expect-reply", "Alex, can I merge after the cap?");
  await expect(thread).toContainText("reviewer is waiting for your reply in this thread.");
  await page.locator(".now").getByRole("button", { name: "reviewer asked you a question" }).click();
  const asked = thread.locator(".message", { hasText: "Alex, can I merge after the cap?" });
  await expect(asked).toBeInViewport();
  await expect(asked).toContainText("reviewer is waiting for your reply.");
  await asked.getByRole("button", { name: "Reply", exact: true }).click();
  await page.getByRole("combobox", { name: "Message reviewer and writer" }).fill("Yes, merge it.");
  await page.getByRole("button", { name: "Post" }).click();
  await expect(asked).not.toContainText("waiting for your reply");
  await expect(page.locator(".now")).toContainText("nothing waiting on you");

  // A filter finds replies inside threads: the thread shows its first message with only
  // the replies that match, open.
  await page.getByRole("button", { name: "Filter" }).click();
  await page.getByRole("menuitem", { name: /^From/ }).click();
  await page.getByRole("menuitemradio", { name: "writer" }).click();
  await page.keyboard.press("Escape");
  await expect(thread.locator(".thread-toggle")).toContainText("1 of 6 replies match");
  await expect(thread.locator(".reply .body")).toHaveText(["Fair, switching to full jitter."]);
  await expect(page.locator(".message", { hasText: "Tests pass locally." })).toHaveCount(0);
  await page.getByRole("button", { name: "Remove filter: From writer" }).click();
  await expect(thread.locator(".thread-toggle")).toContainText("6 replies");
});

test("reactions show under messages, toggle as the person and follow the board live, in threads too", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Reactions", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const say = (...args: string[]) => JSON.parse(aboard("say", "--board", board, "--json", ...args)).message;
  const react = (...args: string[]) => aboard("react", "--board", board, ...args);
  const ask = say("--as", "writer", "--to", "@reviewer", "The draft is ready. Can you look?");
  const answer = say("--as", "reviewer", "--reply", ask.id, "--to", "@writer", "Looking now.");
  react("--as", "reviewer", String(ask.seq), "👍");

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);

  // A reaction shows under the message with how many, and who on hover.
  const msg = page.locator(`.message[data-id="${ask.id}"]`);
  const thumbs = msg.locator('[data-reaction="thumbsup"]');
  await expect(thumbs).toHaveText("👍1");
  await expect(thumbs).toHaveAttribute("aria-pressed", "false");
  await hoverUntil(page, thumbs, async () => {
    await expect(page.getByRole("tooltip")).toHaveText("reviewer reacted with 👍", { timeout: 2000 });
  });

  // Clicking it adds the person's own, which the CLI then reads, and clicking again takes it back.
  await thumbs.click();
  await expect(thumbs).toHaveAttribute("aria-pressed", "true");
  await expect(thumbs).toHaveText("👍2");
  await expect(thumbs).toHaveAccessibleName("thumbs up 👍, 2: reviewer and You. Take yours back");
  expect(aboard("read", "--as", "writer", "--board", board)).toContain(`#${ask.seq}  @writer → @reviewer · 1 reply · 👍 2`);
  await thumbs.click();
  await expect(thumbs).toHaveAttribute("aria-pressed", "false");
  await expect(thumbs).toHaveText("👍1");

  // The React button beside Reply offers the whole set.
  await msg.hover();
  await msg.getByRole("button", { name: "React to writer" }).click();
  await expect(page.getByRole("menuitem")).toHaveCount(6);
  await page.getByRole("menuitem", { name: "React with celebrate" }).click();
  await expect(msg.locator('[data-reaction="tada"]')).toHaveAttribute("aria-pressed", "true");

  // An agent's reaction appears live, and goes when it is taken back.
  react("--as", "writer", String(ask.seq), "eyes");
  await expect(msg.locator('[data-reaction="eyes"]')).toHaveText("👀1");
  react("--as", "writer", String(ask.seq), "eyes", "--remove");
  await expect(msg.locator('[data-reaction="eyes"]')).toHaveCount(0);

  // Replies in a thread take reactions the same way, live and from the person.
  const thread = page.locator(`[data-thread="${ask.id}"]`);
  await thread.locator(".thread-toggle").click();
  const reply = thread.locator(`.message[data-id="${answer.id}"]`);
  react("--as", "writer", String(answer.seq), "heart");
  await expect(reply.locator('[data-reaction="heart"]')).toHaveText("❤️1");
  await reply.hover();
  await reply.getByRole("button", { name: "React to reviewer" }).click();
  await page.getByRole("menuitem", { name: "React with done" }).click();
  await expect(reply.locator('[data-reaction="check"]')).toHaveAttribute("aria-pressed", "true");
  expect(aboard("read", "--as", "reviewer", "--board", board, "--thread", String(ask.seq))).toContain(
    `#${answer.seq}  @reviewer → @writer · reply to #${ask.seq} · ✅ 1 ❤️ 1`,
  );

  // Reactions are part of the record, and it still verifies; they never show as board events.
  await page.reload();
  await expect(page.locator(".record")).toContainText(/Record verified · \d+ events/);
  await expect(page.locator(".board-event", { hasText: "react" })).toHaveCount(0);
  await expect(msg.locator('[data-reaction="tada"]')).toHaveAttribute("aria-pressed", "true");
});

test("the message box addresses by mention, and a reply adds anyone to the thread's people", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Mentions", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const invite = JSON.parse(aboard("invite", "--board", board, "--json"));
  aboard("join", invite.join_line, "--name", "scout");
  const say = (...args: string[]) => JSON.parse(aboard("say", "--board", board, "--json", ...args)).message;
  type Sent = { body: string; to: string[]; reply_to: string | null };
  const posted = (body: string) =>
    (JSON.parse(aboard("read", "--as", "writer", "--board", board, "--json")).messages as Sent[]).find((m) => m.body === body);

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);

  const field = page.getByRole("combobox", { name: /^Message / });
  const list = page.getByRole("listbox", { name: "People, agents and roles to mention" });
  const to = page.locator(".to-label");
  await expect(to).toHaveText("To everyone");

  // Typing "@" offers the board's agents, then its roles; what follows filters them,
  // names that start with it first.
  await field.pressSequentially("Hi @");
  await expect(list).toBeVisible();
  await expect(field).toHaveAttribute("aria-expanded", "true");
  await expect(list.getByRole("option", { name: /^scout/ })).toBeVisible();
  await expect(list.getByRole("option", { name: /^role:reviewer/ })).toBeVisible();
  await field.pressSequentially("rev");
  await expect(list.locator(".mention-name")).toHaveText(["reviewer", "role:reviewer"]);

  // Arrow keys move the choice and Enter picks it: the name goes into the text, marked,
  // and the "To" label follows.
  await field.press("ArrowDown");
  await expect(list.getByRole("option").nth(1)).toHaveAttribute("aria-selected", "true");
  await field.press("ArrowUp");
  await field.press("Enter");
  await expect(list).toBeHidden();
  await expect(field).toHaveValue("Hi @reviewer ");
  await expect(to).toHaveText("To reviewer");
  await expect(page.locator(".mention-mark")).toHaveText(["@reviewer"]);

  // A click picks too, and so does Tab; past two names the label counts the others.
  await field.pressSequentially("and @");
  await list.getByRole("option", { name: /^scout/ }).click();
  await expect(to).toHaveText("To reviewer, scout");
  await field.pressSequentially("and @wri");
  await field.press("Tab");
  await expect(to).toHaveText("To reviewer and 2 others");
  await expect(field).toHaveAccessibleName("Message reviewer, scout and writer");

  // Escape closes the suggestions and leaves the text alone.
  await field.pressSequentially("@");
  await expect(list).toBeVisible();
  await field.press("Escape");
  await expect(list).toBeHidden();
  await expect(field).toBeFocused();

  // Taking a mention out of the text takes it out of the recipients; the post sends
  // exactly the names left, and keeps the text as written.
  await field.fill("@reviewer and @writer, please check the intro.");
  await expect(to).toHaveText("To reviewer, writer");
  await page.getByRole("button", { name: "Post" }).click();
  const sent = page.locator(".message", { hasText: "please check the intro." });
  await expect(sent).toContainText("You");
  expect(posted("@reviewer and @writer, please check the intro.")?.to).toEqual(["@reviewer", "@writer"]);
  await expect(to).toHaveText("To everyone");
  // The post is one message on the board, and its body, mentions and all, shows once.
  const all = JSON.parse(aboard("read", "--as", "writer", "--board", board, "--json")).messages as Sent[];
  expect(all.filter((m) => m.body === "@reviewer and @writer, please check the intro.")).toHaveLength(1);
  await expect(sent).toHaveCount(1);
  await expect(sent.locator(".body")).toHaveCount(1);
  await expect(sent.locator(".body")).toHaveText("@reviewer and @writer, please check the intro.");
  expect((await sent.innerText()).split("please check the intro.").length - 1).toBe(1);

  // In the timeline, mentions show as names, in people's and agents' messages alike;
  // one shows its agent in the board panel.
  say("--as", "writer", "--to", "@scout", "@scout can you check role:reviewer's notes, ask @role:reviewer, or mail a@b.dev?");
  const fromAgent = page.locator(".message", { hasText: "can you check" });
  await expect(fromAgent.locator(".mention")).toHaveText(["@scout", "@role:reviewer"]);
  await expect(sent.locator(".mention")).toHaveText(["@reviewer", "@writer"]);
  await sent.locator(".mention", { hasText: "@writer" }).click();
  await expect(page.locator('[data-agent="writer"]')).toBeInViewport();

  // The timeline marks the mentions the server recorded when the message was posted:
  // never a name in code, and never someone who joined after it.
  say("--as", "writer", "Run `aboard say --to @scout` when @scout is free, and @late too.");
  aboard("join", invite.join_line, "--name", "late");
  await page.reload();
  const coded = page.locator(".message", { hasText: "when @scout is free" });
  await expect(coded.locator(".mention")).toHaveText(["@scout"]);

  // The "To" menu is the other way to pick: a name ticked there becomes a chip, and the
  // chip removes it.
  await to.click();
  await page.getByRole("menuitemcheckbox", { name: "scout" }).click();
  await page.keyboard.press("Escape");
  await expect(to).toHaveText("To scout");
  await page.getByRole("button", { name: "Remove scout from the recipients" }).click();
  await expect(to).toHaveText("To everyone");

  // A reply starts from the asker and the thread's people, as chips; a mention adds an
  // agent who isn't in the thread, a chip comes off, and the post sends that set.
  const ask = say("--as", "writer", "--to", "@reviewer", "--expect-reply", "Is the retry section clear?");
  say("--as", "reviewer", "--reply", ask.id, "--to", "@writer", "Mostly; the cap is missing.");
  const thread = page.locator(`[data-thread="${ask.id}"]`);
  await thread.locator(".thread-toggle").click();
  await thread.getByRole("button", { name: "Reply in thread" }).click();
  await expect(page.locator(".recipient-chip")).toHaveText(["writer", "reviewer"]);
  await expect(to).toHaveText("To writer, reviewer");
  await field.pressSequentially("Adding @sc");
  await field.press("Enter");
  await expect(to).toHaveText("To writer and 2 others");
  await page.getByRole("button", { name: "Remove reviewer from the recipients" }).click();
  await expect(to).toHaveText("To writer, scout");
  await field.pressSequentially("to look at the cap.");
  await field.press("Enter");
  await expect(thread.locator(".message", { hasText: "to look at the cap." })).toContainText("You");
  const reply = posted("Adding @scout to look at the cap.");
  expect(reply?.to).toEqual(["@writer", "@scout"]);
  expect(reply?.reply_to).toBe(ask.id);
  await expect(page.locator(".recipient-chip")).toHaveCount(0);
});

test("a browser without a session signs in with a pasted key it never keeps, and signs out", async ({ page }) => {
  aboard("up");
  const key: string = JSON.parse(aboard("keys", "create", "web-browser", "--json")).key.token;
  await page.goto(`${base()}/`);
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();
  const field = page.getByLabel("Access key");
  await expect(field).toHaveAttribute("type", "password");

  // A wrong key says so, and nothing is signed in.
  await field.fill("abh_not-a-real-key");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.locator(".problem")).toContainText("That access key doesn't work");
  await expect(field).toHaveValue("");
  expect(await page.context().cookies()).toEqual([]);

  await field.fill(key);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
  // The page says plainly who it signed in as.
  await expect(page.locator(".signed-in-as")).toHaveText(/Signed in as @alex with the key web-browser\./);
  // The address bar never had the key, and the page keeps it nowhere: the session is in
  // a cookie its scripts can't read.
  expect(page.url()).toBe(`${base()}/`);
  const secret = key.slice(4);
  const kept = await page.evaluate(
    () => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }) + document.cookie + document.documentElement.outerHTML,
  );
  expect(kept).not.toContain(secret);
  const cookies = await page.context().cookies();
  expect(cookies).toHaveLength(1);
  expect(cookies[0].httpOnly).toBe(true);
  expect(cookies[0].value).not.toContain(secret);

  // The menu says until when this browser is signed in, without the key's name, and
  // signs this browser out.
  await page.getByRole("button", { name: /^You are alex/ }).click();
  await expect(page.locator(".account-menu .signed-in-until")).toHaveText(/^until /);
  await expect(page.locator(".account-menu")).not.toContainText("web-browser");
  await page.getByRole("menuitem", { name: "Sign out of this browser" }).click();
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();
  await expect(page.locator(".signed-out")).toContainText("You signed out of this browser");
  expect(await page.context().cookies()).toEqual([]);
  await page.reload();
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();

  // Signing out ended that one session; the key keeps working.
  expect(JSON.parse(aboard("keys", "sessions", "web-browser", "--json")).sessions).toEqual([]);
  const keys = JSON.parse(aboard("keys", "--json")).keys as { name: string; state: string }[];
  expect(keys.find((k) => k.name === "web-browser")?.state).toBe("working");
  aboard("keys", "revoke", "web-browser");
});

test("a login an older page kept in storage moves into a cookie once", async ({ page }) => {
  const upgrade = await newBoard("Upgrade check");
  const open = JSON.parse(aboard("open", "--board", upgrade.name, "--json"));
  const code = new URLSearchParams(new URL(open.url).hash.slice(1)).get("code");
  // An older page traded the code for a token it kept in localStorage.
  const resp = await fetch(`${base()}/v1/browser-tokens`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ code }),
  });
  const { token } = (await resp.json()) as { token: string };
  expect(token).toMatch(/^abb_/);
  await page.goto(`${base()}/icon.svg`);
  await page.evaluate((t) => localStorage.setItem("aboard.browserToken", t), token);

  await page.goto(`${base()}/`);
  await expect(page.locator(".board-row", { hasText: "Upgrade check" })).toBeVisible();
  expect(await page.evaluate(() => localStorage.getItem("aboard.browserToken"))).toBeNull();
  const cookies = await page.context().cookies();
  expect(cookies.map((c) => [c.value === token, c.httpOnly])).toEqual([[true, true]]);
  await page.reload();
  await expect(page.locator(".board-row", { hasText: "Upgrade check" })).toBeVisible();
});

test("chat Markdown formats an existing report and a live reply without changing the source", async ({ page }) => {
  const b = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--json")).board;
  const note = join(home, "report.md");
  writeFileSync(note, "# Source");
  aboard("file", "put", note, "--name", "report.md", "--board", b.name, "--as", "writer");
  const task = JSON.parse(aboard("task", "new", "--board", b.name, "--as", "writer", "--json", "Review the report")).task;
  const text = [
    "## План на день",
    "**Проверка** до обеда",
    "Вторая строка",
    "• **Срок** завтра",
    "• *Сводка* и ~~черновик~~",
    "",
    "| Приоритет | Задача | Следующий шаг |",
    "|:---:|---|---|",
    `| 🔴 | **${task.ref}** | @alex, открыть report.md |`,
    "| 🟡 | `a\\|b` | [Описание](https://example.org/doc#one) |",
    "",
    "> Проверить вместе",
    "```text",
    "**literal** @alex [example](https://example.org/) report.md",
    "```",
  ].join("\n");
  const root = JSON.parse(aboard("say", "--board", b.name, "--as", "writer", "--to", "@alex", "--json", text)).message;
  await openLink(page, JSON.parse(aboard("open", "--board", b.name, "--json")).url);
  await useOverlay(page);
  const body = page.locator(`.message[data-id="${root.id}"] .body`);
  await expect(body.getByRole("heading", { name: "План на день" })).toBeVisible();
  await expect(body.locator("p").first()).toHaveText("Проверка до обеда\nВторая строка", { useInnerText: true });
  await expect(body.locator("ul li strong")).toHaveText("Срок");
  await expect(body.locator("em")).toHaveText("Сводка");
  await expect(body.locator("del")).toHaveText("черновик");
  await expect(body.locator("blockquote")).toHaveText("Проверить вместе");
  await expect(body.locator("th")).toHaveText(["Приоритет", "Задача", "Следующий шаг"]);
  await expect(body.locator("td").first()).toHaveCSS("text-align", "center");
  await expect(body.locator("td strong button")).toHaveText(task.ref);
  await expect(body.locator(".mention")).toHaveText("@alex");
  await expect(body.locator(".file-link")).toHaveText("report.md");
  await expect(body.locator("td code")).toHaveText("a|b");
  await expect(body.locator("pre code")).toHaveText("**literal** @alex [example](https://example.org/) report.md");
  await expect(body.locator("pre :is(a,button,strong)")).toHaveCount(0);
  const link = body.getByRole("link", { name: "Описание" });
  await expect(link).toHaveAttribute("href", "https://example.org/doc#one");
  await expect(link).toHaveAttribute("rel", /noreferrer/);
  const message = page.locator(`.message[data-id="${root.id}"]`);
  await message.hover();
  await message.locator(".reply-button").click();
  await expect(page.locator(".composer")).toContainText("План на день");
  await expect(page.locator(".composer")).not.toContainText("##");
  await page.locator(".composer textarea").press("Escape");
  const reply = [
    "**Все готово**",
    "3. Проверить",
    "4. Завершить",
    "",
    "A | B | C | D | E | F | G | H | I",
    "---|---|---|---|---|---|---|---|---",
    "Один | Два | Три | Четыре | Пять | Шесть | Семь | Восемь | Девять",
    "",
    "[bad](javascript:alert) [local](file:///tmp/test) ![photo](https://example.org/pixel)",
  ].join("\n");
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/messages`, { body: reply, reply_to: root.id });
  const thread = page.locator(`[data-thread="${root.id}"]`);
  const toggle = thread.locator(".thread-toggle");
  if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
  const response = thread.locator(".reply .body");
  await expect(response.locator("strong")).toHaveText("Все готово");
  await expect(response.locator("ol")).toHaveAttribute("start", "3");
  await expect(response.locator("img, a, script")).toHaveCount(0);
  await expect(response).toContainText("[bad](javascript:alert)");
  await page.setViewportSize({ width: 390, height: 844 });
  const table = response.getByRole("region").filter({ has: page.locator("table") });
  await expect(table).toBeVisible();
  await expect.poll(() => table.evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true);
  expect(await page.locator(".timeline").evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
  const messages = await api(ownerKey(), "GET", `/v1/boards/${b.name}/messages`);
  expect(messages.messages).toEqual(expect.arrayContaining([expect.objectContaining({ body: text }), expect.objectContaining({ body: reply })]));
});

test("a hostile message is shown as text and runs nothing", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Hostile", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const hostile = `<img src=x onerror="window.__xss=1"><script>window.__xss=2</script><a href="javascript:window.__xss=3">link</a>`;
  aboard("say", "--as", "writer", "--board", board, "--to", "@reviewer", hostile);

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  const resp = await openLink(page, open.url);
  // The page allows only its own scripts and the inline ones it was built with, by hash.
  const policy = resp?.headers()["content-security-policy"] ?? "";
  const scripts = policy.split(";").find((d) => d.trim().startsWith("script-src")) ?? "";
  expect(scripts).toMatch(/^\s*script-src 'self'( 'sha256-[A-Za-z0-9+/=]+')+$/);
  expect(resp?.headers()["referrer-policy"]).toBe("no-referrer");
  const message = page.locator(".message", { hasText: "window.__xss=2" });
  await expect(message.locator(".body")).toHaveText(hostile);
  await expect(message.locator("img, script, a[href^='javascript:']")).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __xss?: number }).__xss)).toBeUndefined();
});

let samKey = "";

// linkFor makes an aboard open link for sam, a second person on the server, the way sam
// would and could then send it to someone else.
async function linkFor(): Promise<string> {
  if (samKey === "") {
    const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
    const admin = readFileSync(found, "utf8").trim();
    const invite = (await api(admin, "POST", "/v1/invites", {})) as { invite: string };
    const resp = await fetch(`${base()}/v1/connect`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ invite: invite.invite, handle: "sam", key_name: "sam-laptop" }),
    });
    samKey = ((await resp.json()) as { key: { token: string } }).key.token;
  }
  const { code } = (await api(samKey, "POST", "/v1/login-codes")) as { code: string };
  return `${base()}/#code=${encodeURIComponent(code)}`;
}

// signIns records every request that would sign the page in or look up a code.
function signIns(page: Page): string[] {
  const seen: string[] = [];
  page.on("request", (r) => {
    const path = new URL(r.url()).pathname;
    if (path === "/v1/browser-sessions" || path === "/v1/browser-tokens" || path === "/v1/login-codes/preview") {
      seen.push(`${r.method()} ${path}`);
    }
  });
  return seen;
}

test("another person's login link never signs in or switches the browser without a click", async ({ page }) => {
  aboard("up");
  const sent = signIns(page);

  // With no session, the link names sam and waits; Cancel leaves the browser signed out.
  await page.goto(await linkFor());
  await expect(page.getByRole("heading", { name: /^Sign in to .* as @sam\?$/ })).toBeVisible();
  expect(page.url()).toBe(`${base()}/`);
  expect(sent).toEqual(["POST /v1/login-codes/preview"]);
  expect(await page.context().cookies()).toEqual([]);
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();
  expect(await page.context().cookies()).toEqual([]);

  // Signed in as alex, sam's link says it would switch, names both, and changes nothing
  // until Continue.
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  sent.length = 0;
  await page.goto(await linkFor());
  await expect(page.getByRole("heading", { name: /^Sign in to .* as @sam\?$/ })).toBeVisible();
  await expect(page.locator(".switch-warning")).toContainText("You're signed in as @alex. This link would sign you in as @sam instead.");
  expect(sent).toEqual(["POST /v1/login-codes/preview"]);
  const me = async () => ((await (await page.request.get(`${base()}/v1/me`)).json()) as { name: string }).name;
  expect(await me()).toBe("alex");
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
  expect(await me()).toBe("alex");

  // Continue is the only way to switch.
  await page.goto(await linkFor());
  await page.getByRole("button", { name: "Continue" }).click();
  await expect(page.getByRole("button", { name: /^You are sam/ })).toBeVisible();
  await expect(page.locator(".signed-in-as")).toContainText("Signed in as @sam with the key sam-laptop.");
  expect(await me()).toBe("sam");
});

test("aboard open for the person already signed in refreshes without asking", async ({ page }) => {
  aboard("up");
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  const sent = signIns(page);
  // The old identity remains visible until the fragment change reloads the page.
  const refreshed = page.waitForResponse((response) =>
    new URL(response.url()).pathname === "/v1/browser-sessions" &&
    response.request().method() === "POST" && response.ok(),
  );
  await page.goto(JSON.parse(aboard("open", "--json")).url);
  await refreshed;
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
  await expect(page.getByRole("heading", { name: /^Sign in to / })).toHaveCount(0);
  expect(sent).toEqual(["POST /v1/login-codes/preview", "POST /v1/browser-sessions"]);
});

test("over plain HTTP away from this computer, the page sends no key, code or token", async ({ page }) => {
  aboard("up");
  // The test's server is on 127.0.0.1, which browsers count as secure; this makes the
  // page see what it would on http://team.example.com.
  await page.addInitScript(() => Object.defineProperty(window, "isSecureContext", { get: () => false }));
  const sent = signIns(page);
  await page.goto(`${base()}/icon.svg`);
  await page.evaluate(() => localStorage.setItem("aboard.browserToken", "abb_stored"));

  await page.goto(JSON.parse(aboard("open", "--json")).url);
  await expect(page.locator(".insecure")).toContainText("Signing in with a key needs https.");
  expect(page.url()).not.toContain("code");

  await page.goto(`${base()}/`);
  await expect(page.locator(".insecure")).toContainText("Signing in with a key needs https.");
  await expect(page.getByLabel("Access key")).toBeDisabled();
  await expect(page.getByRole("button", { name: "Sign in" })).toBeDisabled();
  // Even a submit forced past the disabled button sends nothing.
  await page.evaluate(() => document.querySelector("form")?.requestSubmit());
  expect(sent).toEqual([]);
  expect(await page.evaluate(() => localStorage.getItem("aboard.browserToken"))).toBeNull();
});

test("a used login link leads to the login page with a note, or leaves a signed-in browser as it was", async ({ page }) => {
  aboard("up");
  const url: string = JSON.parse(aboard("open", "--json")).url;
  await openLink(page, url);
  await page.goto(`${base()}/icon.svg`);
  await page.goto(url);
  await expect(page.locator(".signed-in-as")).toContainText("That login link doesn't work");
  await expect(page.locator(".signed-in-as")).toContainText("You're still signed in as @alex");

  await page.context().clearCookies();
  await page.goto(`${base()}/icon.svg`);
  await page.goto(url);
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toBeVisible();
  await expect(page.locator(".login-note")).toContainText("That login link doesn't work: it is wrong, expired or already used.");
  await expect(page.getByLabel("Access key")).toBeEnabled();
});

test("a sign-out the server didn't confirm says so and keeps the browser signed in", async ({ page }) => {
  aboard("up");
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  await page.route("**/v1/me/browser-session", (route) =>
    route.request().method() === "DELETE" ? route.abort() : route.continue(),
  );
  await page.getByRole("button", { name: /^You are alex/ }).click();
  await page.getByRole("menuitem", { name: "Sign out of this browser" }).click();
  await expect(page.locator(".sign-out-problem")).toContainText("Couldn't sign out");
  await expect(page.locator(".sign-out-problem")).toContainText("This browser is still signed in.");
  await expect(page.getByRole("heading", { name: "Sign in to Aboard" })).toHaveCount(0);
  await page.unroute("**/v1/me/browser-session");
  await page.reload();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
});

// The security review's regression: a link to another person's login code, opened in a
// browser signed in with a pasted key, must leave that session in place. The review's
// version waited for the page to exchange the code; the page now asks first, so this
// waits for the question instead and declines it.
test("review: another persons fragment cannot silently replace an existing session", async ({ page }) => {
  aboard("up");
  const victimKey = JSON.parse(aboard("keys", "create", "victim-review", "--json")).key.token;
  const invite = JSON.parse(aboard("invite", "--server", "--json"));
  const connected = await fetch(`${base()}/v1/connect`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ invite: new URL(invite.link).hash.slice(1), handle: "attacker", key_name: "review-machine" }),
  });
  const person = (await connected.json()) as { key: { token: string } };
  const { code } = (await api(person.key.token, "POST", "/v1/login-codes")) as { code: string };
  await page.goto(`${base()}/`);
  await page.getByLabel("Access key").fill(victimKey);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible();
  await page.goto(`${base()}/icon.svg`);
  const sent = signIns(page);
  await page.goto(`${base()}/#code=${encodeURIComponent(code)}`);
  await expect(page.locator(".switch-warning")).toContainText("You're signed in as @alex. This link would sign you in as @attacker instead.");
  expect(sent).toEqual(["POST /v1/login-codes/preview"]);
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("button", { name: /^You are alex/ })).toBeVisible({ timeout: 3000 });
  aboard("keys", "revoke", "victim-review");
});

// api calls the local server with a token, as a client of the public API.
async function api(token: string, method: string, path: string, body?: unknown): Promise<Record<string, unknown>> {
  const resp = await fetch(`http://${env.ABOARD_LOCAL_ADDR}${path}`, {
    method,
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const out = (await resp.json()) as Record<string, unknown>;
  if (!resp.ok) throw new Error(`${method} ${path}: ${resp.status} ${JSON.stringify(out)}`);
  return out;
}

test("the header, the board list and the people on a board show open, private and owners", async ({ page }) => {
  const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
  const owner = readFileSync(found, "utf8").trim();
  // A second person, maya, comes onto the server, and alex makes a private board with her on it.
  const invite = await api(owner, "POST", "/v1/invites", {});
  await api("", "POST", "/v1/connect", { invite: invite.invite, handle: "maya", key_name: "laptop" });
  const created = await api(owner, "POST", "/v1/boards", { template: "general", name: "secret-plans", title: "Secret plans", visibility: "private" });
  expect(created.visibility).toBe("private");
  await api(owner, "POST", "/v1/boards/secret-plans/people", { handle: "maya" });

  const open = JSON.parse(aboard("open", "--board", "secret-plans", "--json"));
  await openLink(page, open.url);
  const banner = page.getByRole("banner");
  await expect(banner.locator('[data-visibility="private"]')).toHaveText("Private");
  const people = page.locator('section[aria-labelledby="people"]');
  await expect(people.locator('[data-person="alex"] .board-role')).toHaveText("Owner");
  await expect(people.locator('[data-person="maya"] .board-role')).toHaveText("Member");

  // lee, from outside the server, comes on through a guest code and shows as a guest.
  const code = await api(owner, "POST", "/v1/boards/secret-plans/join-codes", { role: "member", guest: "lee" });
  await api("", "POST", "/v1/guest-join", { code: code.code, key_name: "lees-laptop", harness: "codex" });
  await page.reload();
  await expect(people.locator('[data-person="lee"] .board-role')).toHaveText("Guest");

  for (const theme of ["Dark", "Light"]) {
    await page.getByRole("button", { name: /^You are alex/ }).click();
    await page.getByRole("menuitemradio", { name: theme }).click();
    await page.keyboard.press("Escape");
    await expect(banner.locator('[data-visibility="private"]')).toBeVisible();
  }

  // Turned open, the header says so, since others are on the board.
  await api(owner, "POST", "/v1/boards/secret-plans/visibility", { visibility: "open" });
  await page.reload();
  await expect(banner.locator('[data-visibility="open"]')).toHaveText("Open");
  await api(owner, "POST", "/v1/boards/secret-plans/visibility", { visibility: "private" });

  // The board list marks the private board, and says nothing on a board only alex is on.
  const solo = await newBoard("Only alex here");
  await page.goto(`http://${env.ABOARD_LOCAL_ADDR}/`);
  const row = page.locator(".board-row", { hasText: "Secret plans" });
  await expect(row.locator('[data-visibility="private"]')).toHaveText("Private");
  const alone = page.locator(".board-row", { has: page.locator(`a[href="/?board=${solo.name}"]`) });
  await expect(alone).toBeVisible();
  await expect(alone.locator(".visibility")).toHaveCount(0);
});

// unreadOn reads the person's unread count on a board from the CLI, as another machine of
// theirs would see it.
for (const theme of ["light", "dark"] as const) {
  test(`sidebar separates questions from unread and sorts recent conversations (${theme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme });
    const older = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Sidebar earlier", "--json"));
    const newer = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Sidebar recent", "--json"));
    const a: string = older.board.name;
    const b: string = newer.board.name;
    // Empty boards can share a creation timestamp; establish conversation activity.
    aboard("say", "--as", "writer", "--board", b, "Start the recent conversation.");
    const earlier = await api(ownerKey(), "GET", `/v1/boards/${a}`);
    const recent = await api(ownerKey(), "GET", `/v1/boards/${b}`);
    expect(Date.parse(String(recent.last_message_at))).toBeGreaterThan(Date.parse(String(earlier.created_at)));
    const open = JSON.parse(aboard("open", "--board", b, "--json"));
    await openLink(page, open.url);
    const nav = page.getByRole("navigation", { name: "Boards" });
    const relevant = nav.locator(`a[href="/?board=${a}"], a[href="/?board=${b}"]`);
    await expect(relevant.first()).toHaveAttribute("href", `/?board=${b}`);
    const question = JSON.parse(aboard("say", "--as", "writer", "--board", a, "--to", "@alex", "--expect-reply", "Which wording should we use?", "--json"));
    const row = nav.locator(`a[href="/?board=${a}"]`);
    await expect(nav.getByRole("region", { name: "Needs you" }).locator(`a[href="/?board=${a}"]`)).toBeVisible();
    await expect(row.locator(".needs-reply-count [aria-hidden]")).toHaveText("1");
    await expect(row.locator(".unread-count [aria-hidden]")).toHaveText("1");
    if (process.env.ABOARD_SIDEBAR_REVIEW) {
      const dir = process.env.ABOARD_SIDEBAR_REVIEW;
      mkdirSync(dir, { recursive: true });
      for (const [viewport, width, height] of [["desktop", 1280, 800], ["mobile", 390, 844]] as const) {
        await page.setViewportSize({ width, height });
        await page.emulateMedia({ reducedMotion: "reduce" });
        await expect(row).toBeVisible();
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
        await page.screenshot({ path: join(dir, `${viewport}-${theme}.png`), fullPage: true, animations: "disabled" });
      }
      await page.setViewportSize({ width: 1280, height: 800 });
    }
    aboard("read", "--mark-read", "--board", a);
    await expect(row.locator(".unread-count")).toHaveCount(0);
    await expect(row.locator(".needs-reply-count [aria-hidden]")).toHaveText("1");
    const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
    const owner = readFileSync(found, "utf8").trim();
    await api(owner, "POST", `/v1/boards/${a}/messages`, { body: "Use the shorter wording.", reply_to: question.message.id, to: ["all"] });
    await expect(row.locator(".needs-reply-count")).toHaveCount(0);
    await expect(nav.getByRole("region", { name: "Needs you" }).locator(`a[href="/?board=${a}"]`)).toHaveCount(0);
    await expect(relevant.first()).toHaveAttribute("href", `/?board=${a}`);
    aboard("say", "--as", "writer", "--board", b, "A newer conversation.");
    await expect(relevant.first()).toHaveAttribute("href", `/?board=${b}`);
    await expect(nav.locator(`a[href="/?board=${b}"]`)).toHaveAttribute("aria-current", "page");
  });
}

function unreadOn(board: string): number {
  const out = JSON.parse(aboard("boards", "--json")) as { boards: { name: string; unread: number | null }[] };
  return out.boards.find((b) => b.name === board)?.unread ?? -1;
}

test("the desktop room scrolls its timeline and panels without moving the page", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 720 });
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Scroll room", "--json"));
  aboard("join", pair.join.line);
  for (let i = 1; i <= 30; i++) aboard("say", "--as", "writer", "--board", pair.board.name, `Scroll message ${i}.`);
  const open = JSON.parse(aboard("open", "--board", pair.board.name, "--json"));
  await openLink(page, open.url);
  await expect(page.getByText("Scroll message 30.", { exact: true })).toBeVisible();
  const timeline = page.getByRole("log", { name: "Timeline" });
  expect(await timeline.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
  await page.getByRole("button", { name: /Scroll room.*board details/ }).click();
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0);
  expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBeLessThanOrEqual(720);
  const composer = await page.getByRole("button", { name: "Post", exact: true }).boundingBox();
  expect(composer!.y + composer!.height).toBeLessThanOrEqual(720);
  for (const theme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: theme });
    await timeline.evaluate((el) => { el.scrollTop = 0; });
    await expect(page.getByText("Scroll message 1.", { exact: true })).toBeVisible();
    await timeline.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await expect(page.getByText("Scroll message 30.", { exact: true })).toBeVisible();
    await page.screenshot({ path: join(tmpdir(), `aboard-scroll-desktop-${theme}.png`) });
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    // On a phone the board panel is a sheet over the conversation (D219).
    await page.getByRole("button", { name: /^Board panel/ }).click();
    await expect(page.getByRole("dialog", { name: "Scroll room" })).toBeVisible();
    await page.screenshot({ path: join(tmpdir(), `aboard-scroll-mobile-${theme}.png`) });
    await page.getByRole("button", { name: "Conversation", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "Scroll room" })).toBeHidden();
    await page.setViewportSize({ width: 1440, height: 720 });
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0);
  }
  await page.getByRole("button", { name: "Dismiss", exact: true }).click();
  await expect(page.locator(".signed-in-as")).toHaveCount(0);
  await page.setViewportSize({ width: 1100, height: 500 });
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
  const shortComposer = await page.getByRole("button", { name: "Post", exact: true }).boundingBox();
  expect(shortComposer!.y + shortComposer!.height).toBeLessThanOrEqual(500);
  expect(await timeline.evaluate((el) => el.clientHeight)).toBeGreaterThan(60);
});

test("the person's read position moves only with what they saw, and receipts say who has a message", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Attention", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  for (let i = 1; i <= 30; i++) aboard("say", "--as", "writer", "--board", board, `Step ${i} of the plan, written out so the timeline scrolls.`);
  expect(unreadOn(board)).toBe(30);

  // Opening at the newest message does not read the older rows above the viewport.
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  await expect(page.getByText("Step 30 of the plan")).toBeVisible();
  expect(unreadOn(board)).toBeGreaterThan(0);
  const rows = page.locator(".message");
  for (let i = (await rows.count()) - 1; i >= 0; i--) await rows.nth(i).scrollIntoViewIfNeeded();
  await expect.poll(() => unreadOn(board)).toBe(0);
  await page.getByText("Step 30 of the plan").scrollIntoViewIfNeeded();

  // Reading further back shows nothing new, so what arrives meanwhile stays unread until
  // the person comes back down to it.
  await page.locator(".timeline").evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event("scroll"));
  });
  await expect(page.getByRole("button", { name: /Jump to newest/ })).toBeVisible();
  aboard("say", "--as", "writer", "--board", board, "Something new while you read back.");
  await expect(page.getByRole("button", { name: /Jump to newest · 1 new/ })).toBeVisible();
  expect(unreadOn(board)).toBe(1);
  await expect(page.getByRole("navigation", { name: "Boards" }).getByRole("link", { name: /Attention/ }).locator(".unread-count [aria-hidden]")).toHaveText("1");
  await page.getByRole("button", { name: /Jump to newest/ }).click();
  await expect.poll(() => unreadOn(board)).toBe(0);

  // Another board with something unread shows how many in the board list, and marking it
  // read from the CLI clears it here too. The test makes that board itself, with pat to
  // write on it, so it never depends on what an earlier test left.
  const second = await newBoard("Second look");
  const pat = await person("pat");
  await api(ownerKey(), "POST", `/v1/boards/${second.name}/people`, { handle: "pat" });
  const nav = page.getByRole("navigation", { name: "Boards" });
  const docs = nav.locator(`a[href="/?board=${second.name}"]`);
  await expect(docs).toBeVisible();
  await expect(docs.locator(".unread-count")).toHaveCount(0);
  await api(pat, "POST", `/v1/boards/${second.name}/messages`, { body: "A note on the other board.", to: ["all"] });
  await expect(docs.locator(".unread-count [aria-hidden]")).toHaveText("1");
  aboard("read", "--mark-read", "--board", second.name);
  await expect(docs.locator(".unread-count")).toHaveCount(0);
  await expect(docs.locator(".message-count")).toHaveCount(0);

  // A message from the person's agent to the reviewer is pending until the reviewer's
  // inbox takes it, then received; the mark lists who, on hover.
  aboard("say", "--as", "writer", "--board", board, "--to", "@reviewer", "Please check the intro.");
  const toReviewer = page.locator(".message", { hasText: "Please check the intro." }).locator(".receipt-mark");
  await expect(toReviewer).toHaveText("@reviewer · Pending");
  aboard("inbox", "--as", "reviewer", "--board", board);
  await expect(toReviewer).toHaveText("@reviewer · Received");
  await hoverUntil(page, toReviewer, async () => {
    await expect(page.locator(".receipt-list")).toHaveText("reviewer: received", { timeout: 2000 });
  });
  await page.mouse.move(0, 0);

  // A message to the person is read once the page has shown it; one to everyone has no mark.
  aboard("say", "--as", "writer", "--board", board, "--to", "@alex", "Can you decide on the title?");
  await expect(page.locator(".message", { hasText: "Can you decide on the title?" }).locator(".receipt-mark")).toHaveText("@alex · Read");
  await expect(page.locator(".message", { hasText: "Step 30 of the plan" }).locator(".receipt-mark")).toHaveCount(0);

  // The other board opens with "New since you last looked" where the server's position
  // says, which the CLI moved above, and showing it marks it read.
  await api(pat, "POST", `/v1/boards/${second.name}/messages`, { body: "Back on the first board.", to: ["all"] });
  await expect(docs.locator(".unread-count [aria-hidden]")).toHaveText("1");
  await docs.click();
  await expect(page.locator(".new-divider + .message")).toContainText("Back on the first board.");
  await expect.poll(() => unreadOn(second.name)).toBe(0);
});

test("the newest page does not acknowledge older unloaded messages", async ({ page }) => {
 const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--json"));
 const board = pair.board.name;
 for (let i=1; i<=51; i++) aboard("say", "--as", "writer", "--board", board, `review unseen item ${i}`);
 expect(unreadOn(board)).toBe(51);
 const open = JSON.parse(aboard("open", "--board", board, "--json"));
 await openLink(page, open.url);
 await expect(page.getByText("review unseen item 51", {exact:true})).toBeVisible();
 await expect(page.getByText("review unseen item 1", {exact:true})).toHaveCount(0);
 await expect.poll(() => unreadOn(board)).toBeGreaterThan(0);
});


test("a collapsed reply is not read by showing its thread summary", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--json"));
  const board = pair.board.name;
  const root = JSON.parse(aboard("say", "--as", "writer", "--board", board, "Read this root", "--json")).message;
  // A reaction consumes a sequence without becoming an unread message.
  aboard("react", "--as", "writer", "--board", board, String(root.seq), "👍");
  aboard("say", "--as", "writer", "--board", board, "--reply", root.id, "--to", "all", "This reply is still hidden");
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  await expect(page.getByText("Read this root", { exact: true })).toBeVisible();
  await expect(page.getByText("This reply is still hidden", { exact: true })).toHaveCount(0);
  await expect.poll(() => unreadOn(board)).toBe(1);
  await page.getByRole("button", { name: /^Show 1 reply/ }).click();
  await expect(page.getByText("This reply is still hidden", { exact: true })).toBeVisible();
  await expect.poll(() => unreadOn(board)).toBe(0);
});

test("each agent shows its delivery mode and its mid-turn setting, and its person changes them from menus", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Delivery check", "--json"));
  const board: string = pair.board.name;
  const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
  const owner = readFileSync(found, "utf8").trim();
  // kim, another person on the server, has an agent on alex's board too.
  const invite = await api(owner, "POST", "/v1/invites", {});
  const kim = await api("", "POST", "/v1/connect", { invite: invite.invite, handle: "kim", key_name: "laptop" });
  const kimKey = (kim.key as { token: string }).token;
  await api(kimKey, "POST", `/v1/boards/${board}/people`, { handle: "kim" });
  const kimAgent = ((await api(kimKey, "POST", "/v1/join", { board, role: "reviewer" })).agent as { name: string }).name;

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const panel = page.getByRole("complementary", { name: "Delivery check" });
  const writer = panel.locator('[data-agent="writer"]');
  // details opens an agent's details in the board panel, unless they are open already.
  const details = async (row: typeof writer) => {
    if ((await row.locator(".agent-row").getAttribute("aria-expanded")) !== "true") await row.locator(".agent-row").click();
  };

  // alex's own agent's mode is a menu; kim's agent shows its mode as a label only.
  const theirs = panel.locator(`[data-agent="${kimAgent}"]`);
  await details(theirs);
  await expect(theirs.locator(".delivery-mode")).toHaveText("focused");
  await expect(theirs.locator(".delivery-mode")).toHaveAttribute("title", modeRules.focused);
  await expect(theirs.getByRole("button", { name: /^Delivery mode of/ })).toHaveCount(0);

  for (const theme of ["Dark", "Light"]) {
    await page.getByRole("button", { name: /^You are alex/ }).click();
    await page.getByRole("menuitemradio", { name: theme }).click();
    await page.keyboard.press("Escape");
    await details(writer);
    await writer.getByRole("button", { name: "Delivery mode of writer: focused. Change it" }).click();
    // Each mode comes with the rule the agent is told, in the same words as the CLI's.
    const menu = page.locator(".delivery-modes");
    for (const mode of settableModes) {
      await expect(menu.getByRole("menuitemradio", { name: new RegExp(`^${mode}`) })).toContainText(modeRules[mode]);
    }
    await expect(menu.getByRole("menuitemradio", { name: /^focused/ })).toHaveAttribute("aria-checked", "true");
    // Escape closes the menu and leaves the details open.
    await page.keyboard.press("Escape");
    await expect(menu).toHaveCount(0);
    await expect(writer.locator(".agent-row")).toHaveAttribute("aria-expanded", "true");
  }

  await writer.getByRole("button", { name: /^Delivery mode of writer/ }).click();
  await page.getByRole("menuitemradio", { name: /^off/ }).click();
  await expect(writer.getByRole("button", { name: "Delivery mode of writer: off. Change it" })).toBeVisible();

  // The server holds it: the record says who changed it, and then the CLI reads the same
  // mode. The menu shows the change at once, before the server has answered, so the record
  // comes first.
  await expect(page.locator(".board-event", { hasText: "alex set writer's delivery mode to off" })).toBeVisible();
  expect(JSON.parse(aboard("delivery", "--as", "writer", "--board", board, "--json")).mode).toBe("off");

  // A change made elsewhere shows live.
  aboard("delivery", "humans", "--as", "writer", "--board", board);
  await expect(writer.getByRole("button", { name: "Delivery mode of writer: humans. Change it" })).toBeVisible();

  // kim's agent is kim's to set: alex is refused, through the API too.
  const refused = await fetch(`http://${env.ABOARD_LOCAL_ADDR}/v1/boards/${board}/members/${kimAgent}/delivery`, {
    method: "PUT",
    headers: { Authorization: `Bearer ${owner}`, "Content-Type": "application/json" },
    body: JSON.stringify({ mode: "off" }),
  });
  expect(refused.status).toBe(403);
  expect(((await refused.json()) as { error: { code: string } }).error.code).toBe("agent_owner_required");

  // The mid-turn setting (D221): the person's default is my-agents, changed in Settings, under
  // Agents, and held by the server; the agent follows it, carries an override, and kim's agent has no control.
  const policy = async () =>
    (await (await fetch(`http://${env.ABOARD_LOCAL_ADDR}/v1/me/midturn`, { headers: { Authorization: `Bearer ${owner}` } })).json()) as {
      policy: string;
      overrides?: { policy: string }[];
    };
  expect((await policy()).policy).toBe("my-agents");
  const boardAddress = page.url();
  await page.getByRole("button", { name: /^You are alex/ }).click();
  await expect(page.locator(".account-menu")).not.toContainText("Urgent messages while an agent works");
  await page.getByRole("menuitem", { name: "Settings" }).click();
  await page.getByRole("tab", { name: "Agents" }).click();
  await expect(page).toHaveURL(/[?&]tab=agents\b/);
  const midturnSetting = page.locator(".midturn-setting");
  await expect(midturnSetting).toContainText("An urgent message from you reaches your agent at its next step, without waiting for its turn to end.");
  await expect(midturnSetting.getByRole("radio", { name: "You and your agents", exact: true })).toBeChecked();
  await midturnSetting.getByRole("radio", { name: "Only you", exact: true }).check();
  await expect.poll(async () => (await policy()).policy).toBe("owner-only");
  await page.goto(boardAddress);

  await details(writer);
  const follows = /^Mid-turn messages for writer: only you, from your setting/;
  await expect(writer.getByRole("button", { name: follows })).toBeVisible();
  await writer.getByRole("button", { name: /^Mid-turn messages for writer/ }).click();
  await expect(page.locator(".midturn-options").getByRole("menuitemradio", { name: /^Default/ })).toHaveAttribute("aria-checked", "true");
  await page.locator(".midturn-options").getByRole("menuitemradio", { name: "You and your agents", exact: true }).click();
  await expect(writer.getByRole("button", { name: "Mid-turn messages for writer: you and your agents. Change it" })).toBeVisible();
  await expect.poll(async () => (await policy()).overrides?.map((o) => o.policy)).toEqual(["my-agents"]);
  expect((await policy()).policy).toBe("owner-only");
  await expect(page.locator(".midturn-options")).toHaveCount(0);
  await writer.getByRole("button", { name: /^Mid-turn messages for writer/ }).click();
  await page.locator(".midturn-options").getByRole("menuitemradio", { name: /^Default/ }).click();
  await expect(writer.getByRole("button", { name: follows })).toBeVisible();
  await expect.poll(async () => (await policy()).overrides ?? []).toEqual([]);

  await expect(theirs.getByRole("button", { name: /^Mid-turn/ })).toHaveCount(0);
  await expect(theirs.locator(".midturn")).toHaveCount(0);
  const members = (await api(owner, "GET", `/v1/boards/${board}/members`)) as { members: { id: string; name: string }[] };
  const kimId = members.members.find((m) => m.name === kimAgent)!.id;
  const noOverride = await fetch(`http://${env.ABOARD_LOCAL_ADDR}/v1/me/midturn`, {
    method: "PUT",
    headers: { Authorization: `Bearer ${owner}`, "Content-Type": "application/json" },
    body: JSON.stringify({ member_id: kimId, policy: "owner-only" }),
  });
  expect(noOverride.status).toBe(403);

  // A message to kim's agent which it reports queued shows as queued and stays pending. The
  // delivery daemon doesn't report queues yet, so the receipt answer is a fixture of the contract's shape.
  aboard("say", "--as", "writer", "--board", board, "--to", `@${kimAgent}`, "Urgent: check the intro.");
  await page.route("**/receipts", async (route) => {
    const real = await route.fetch();
    const body = (await real.json()) as { recipients: Record<string, unknown>[] };
    body.recipients = body.recipients.map((r) => ({ ...r, queued: { boundary: "turn_end", expires_at: new Date(Date.now() + 60_000).toISOString() } }));
    await route.fulfill({ response: real, json: body });
  });
  await page.reload();
  const mark = page.locator(".message", { hasText: "Urgent: check the intro." }).locator(".receipt-mark");
  await expect(mark).toHaveText(`@${kimAgent} · Queued`);
  await expect(mark).toHaveAttribute("aria-label", new RegExp(`${kimAgent}: queued for turn end`));
});

test("an own agent shows where it ran and copies the command to reopen it; other people's agents show nothing", async ({ page, context }) => {
  const sharedEnv = env;
  const locationHome = mkdtempSync(join(tmpdir(), "aboard-web-location-"));
  env = { ...sharedEnv, HOME: locationHome, XDG_CONFIG_HOME: join(locationHome, ".config"), XDG_DATA_HOME: join(locationHome, ".local", "share"), XDG_STATE_HOME: join(locationHome, ".local", "state"), ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}` };
  try {
    const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Where it ran", "--json"));
    const board: string = pair.board.name;
    const morganKey = await person("morgan");
    await api(morganKey, "POST", `/v1/boards/${board}/people`, { handle: "morgan" });
    const morganAgent = ((await api(morganKey, "POST", "/v1/join", { board, role: "reviewer" })).agent as { name: string }).name;

    // The server reports a location for the viewer's own agents only. This test gives the
    // writer one, then clears it, and also puts one on morgan's agent to prove the
    // board view never shows what the server would not send.
    const at = new Date(Date.now() - 5 * 60_000).toISOString();
    const place = { harness: "claude-code", session_id: "5f1c2d3e-aaaa-bbbb-cccc-1234567890ab", folder: "/work/it's a project", machine: "laptop", last_active: at };
    let reported = true;
    await page.route(`**/v1/boards/${board}/members`, async (route) => {
      const real = await route.fetch();
      const body = (await real.json()) as { members: { name: string; location?: unknown }[] };
      for (const m of body.members) {
        if ((m.name === "writer" && reported) || m.name === morganAgent) m.location = place;
      }
      await route.fulfill({ response: real, json: body });
    });

    const open = JSON.parse(aboard("open", "--board", board, "--json"));
    await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: new URL(open.url).origin });
    await openLink(page, open.url);
    const panel = page.getByRole("complementary", { name: "Where it ran" });
    const details = async (name: string) => {
      const row = panel.locator(`[data-agent="${name}"]`);
      if ((await row.locator(".agent-row").getAttribute("aria-expanded")) !== "true") await row.locator(".agent-row").click();
      return row;
    };

    const writer = await details("writer");
    const where = writer.locator(".agent-location");
    await expect(where.getByRole("heading", { name: "Where it ran" })).toBeVisible();
    await expect(where.locator(".loc-machine")).toHaveText("laptop");
    await expect(where.locator(".loc-harness")).toHaveText("Claude Code");
    await expect(where.locator(".loc-folder")).toHaveText("/work/it's a project");
    await expect(where.locator(".loc-session")).toHaveText("5f1c2d3e…");
    await expect(where.locator(".loc-session")).toHaveAttribute("title", place.session_id);
    await expect(where.locator(".loc-active")).toHaveText("5 min ago");

    await where.getByRole("button", { name: "Reopen that conversation" }).click();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe("cd '/work/it'\\''s a project' && claude --resume 5f1c2d3e-aaaa-bbbb-cccc-1234567890ab");

    // An agent with no reported location says so, and offers no commands.
    reported = false;
    await page.reload();
    const unreported = await details("writer");
    await expect(unreported.locator(".agent-location")).toContainText("No session reported yet.");
    await expect(unreported.getByRole("button", { name: "Reopen that conversation" })).toHaveCount(0);

    // Another person's agent never shows the section.
    await unreported.locator(".agent-row").click();
    const theirs = await details(morganAgent);
    await expect(theirs.locator(".agent-row")).toHaveAttribute("aria-expanded", "true");
    await expect(theirs.locator(".agent-location")).toHaveCount(0);
    await expect(theirs.getByRole("button", { name: "Reopen that conversation" })).toHaveCount(0);
  } finally {
    try {
      aboard("down");
    } finally {
      env = sharedEnv;
      rmSync(locationHome, { recursive: true, force: true });
    }
  }
});

// ownerKey is alex's key on the local server, started if it isn't running.
function ownerKey(): string {
  aboard("up");
  const found = execFileSync("find", [env.HOME ?? home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
  return readFileSync(found, "utf8").trim();
}

// newBoard makes a board as alex through the public API, with no agent seats. The
// server limits joins per client, and the whole spec shares one client, so tests that
// need no agent make their boards this way rather than with aboard pair.
async function newBoard(title: string): Promise<{ name: string; id: string }> {
  const b = await api(ownerKey(), "POST", "/v1/boards", { template: "general", title });
  return { name: b.name as string, id: b.id as string };
}

// person brings another person onto the server once per server, and returns their key.
// Tests that need someone other than alex to write use them instead of more agent seats.
const people = new Map<string, string>();
async function person(handle: string): Promise<string> {
  const known = people.get(`${base()} ${handle}`);
  if (known) return known;
  const invite = await api(ownerKey(), "POST", "/v1/invites", {});
  const made = await api("", "POST", "/v1/connect", { invite: invite.invite, handle, key_name: "laptop" });
  const key = (made.key as { token: string }).token;
  people.set(`${base()} ${handle}`, key);
  return key;
}

function archivedNames(): string[] {
  return (JSON.parse(aboard("boards", "--archived", "--json")) as { boards: { name: string }[] }).boards.map((b) => b.name);
}

test("an archived board is read-only, groups under Archived, restores and deletes behind its typed name", async ({ page, browser }) => {
  const { name: board } = await newBoard("Lifecycle check");
  const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
  const owner = readFileSync(found, "utf8").trim();
  // rae, another person on the server and not an admin, is on alex's board.
  const invite = await api(owner, "POST", "/v1/invites", {});
  const rae = await api("", "POST", "/v1/connect", { invite: invite.invite, handle: "rae", key_name: "laptop" });
  const raeKey = (rae.key as { token: string }).token;
  await api(owner, "POST", `/v1/boards/${board}/people`, { handle: "rae" });

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const panel = page.getByRole("complementary", { name: "Lifecycle check" });
  const composer = page.getByRole("form", { name: "Post a message" });
  await expect(composer).toBeVisible();
  await expect(panel.getByRole("button", { name: "Delete board" })).toHaveCount(0);

  // alex made the board, so Details offers Archive; archiving swaps the message box for
  // a calm notice, and the record says who archived it.
  await panel.getByRole("button", { name: "Archive board" }).click();
  const notice = page.getByRole("region", { name: "Archived board", exact: true });
  await expect(notice).toContainText("This board is archived. It's read-only.");
  await expect(composer).toHaveCount(0);
  await expect(panel.getByRole("button", { name: "Archive board" })).toHaveCount(0);
  await expect(panel.getByRole("button", { name: "Add an agent" })).toHaveCount(0);
  await expect(page.locator(".board-event", { hasText: "alex archived the board" })).toBeVisible();
  expect(archivedNames()).toContain(board);

  // The board list keeps it in an Archived group at the bottom, open here since it is
  // the board on screen.
  const nav = page.getByRole("navigation", { name: "Boards" });
  await expect(nav.getByRole("region", { name: "Archived boards" }).locator(`a[href="/?board=${board}"]`)).toBeVisible();
  for (const theme of ["Dark", "Light"]) {
    await page.getByRole("button", { name: /^You are alex/ }).click();
    await page.getByRole("menuitemradio", { name: theme }).click();
    await page.keyboard.press("Escape");
    await expect(notice).toBeVisible();
  }

  // rae is on the board but neither made it nor runs the server: her board list keeps
  // the group closed, and she reads the notice with no Restore, Archive or Delete.
  const raeContext = await browser.newContext();
  const raePage = await raeContext.newPage();
  await openPanelSections(raePage);
  await raePage.goto(`${base()}/`);
  await raePage.getByLabel("Access key").fill(raeKey);
  await raePage.getByRole("button", { name: "Sign in" }).click();
  await expect(raePage.getByRole("button", { name: /^You are rae/ })).toBeVisible();
  const raeGroup = raePage.getByRole("region", { name: "Archived boards" });
  await expect(raeGroup.locator(`a[href="/?board=${board}"]`)).toBeHidden();
  await raeGroup.getByRole("button", { name: /Archived/ }).click();
  await raeGroup.locator(`a[href="/?board=${board}"]`).click();
  const raeNotice = raePage.getByRole("region", { name: "Archived board", exact: true });
  await expect(raeNotice).toContainText("This board is archived. It's read-only.");
  await expect(raeNotice.getByRole("button", { name: "Restore" })).toHaveCount(0);
  const raePanel = raePage.getByRole("complementary", { name: "Lifecycle check" });
  await expect(raePanel.locator(".board-facts")).toBeVisible();
  await expect(raePanel.getByRole("button", { name: /Archive board|Delete board/ })).toHaveCount(0);
  await raeContext.close();

  // Restore brings the message box back.
  await notice.getByRole("button", { name: "Restore" }).click();
  await expect(composer).toBeVisible();
  await expect(notice).toHaveCount(0);
  await expect(page.locator(".board-event", { hasText: "alex restored the board" })).toBeVisible();

  // Delete shows only on an archived board, and needs the board's name typed exactly.
  await panel.getByRole("button", { name: "Archive board" }).click();
  await expect(notice).toBeVisible();
  const opener = panel.getByRole("button", { name: "Delete board" });
  await opener.click();
  const dialog = page.getByRole("alertdialog", { name: `Delete ${board}?` });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("Nobody can open it again. Its record is kept.");
  const confirm = dialog.getByRole("button", { name: "Delete", exact: true });
  await expect(confirm).toBeDisabled();
  await dialog.getByLabel(`Type ${board} to confirm`).fill(board.slice(0, -1));
  await expect(confirm).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
  expect(archivedNames()).toContain(board);

  // Cancel closes it too; the field starts empty when it opens again.
  await opener.click();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toHaveCount(0);
  await opener.click();
  await expect(dialog.getByLabel(`Type ${board} to confirm`)).toHaveValue("");
  for (const theme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: theme });
    await expect(dialog).toBeVisible();
  }
  await dialog.getByLabel(`Type ${board} to confirm`).fill(board);
  await confirm.click();
  await expect(page).toHaveURL(`${base()}/`);
  await expect(page.locator(`a[href="/?board=${board}"]`)).toHaveCount(0);
  expect(archivedNames()).not.toContain(board);
});

test("archiving the board on screen opens a collapsed Archived group, and a later collapse stays", async ({ page }) => {
  const { name: done } = await newBoard("Already done");
  const { name: board } = await newBoard("Still going");
  aboard("board", "archive", done);
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const nav = page.getByRole("navigation", { name: "Boards" });
  const group = nav.getByRole("region", { name: "Archived boards" });
  const toggle = group.getByRole("button", { name: /Archived/ });
  await expect(toggle).toHaveAttribute("aria-expanded", "false");

  // The board on screen moves into the collapsed group, which opens so its link stays.
  await page.getByRole("complementary", { name: "Still going" }).getByRole("button", { name: "Archive board" }).click();
  await expect(group.locator(`a[href="/?board=${board}"]`)).toBeVisible();

  // Closed by hand, it stays closed as the list is read again.
  await toggle.click();
  await expect(group.locator(`a[href="/?board=${board}"]`)).toBeHidden();
  aboard("board", "restore", done); // the list is read again with the head it moves
  await expect(nav.locator(`a[href="/?board=${done}"]`)).toBeVisible();
  await expect(group.locator(`a[href="/?board=${board}"]`)).toBeHidden();
  aboard("board", "restore", board);
});

test("an archived board offers no replies or reactions, but shows its reactions and threads", async ({ page }) => {
  const { name: board } = await newBoard("Read only");
  const owner = ownerKey();
  const root = await api(owner, "POST", `/v1/boards/${board}/messages`, { body: "Finished the draft", to: ["all"] });
  await api(owner, "PUT", `/v1/messages/${root.id as string}/reactions/thumbsup`);
  await api(owner, "POST", `/v1/boards/${board}/messages`, { body: "Looks right to me", to: ["all"], reply_to: root.id });
  aboard("board", "archive", board);
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const timeline = page.locator(".message", { hasText: "Finished the draft" });
  await expect(timeline).toBeVisible();
  await timeline.hover();
  await expect(page.getByRole("button", { name: /^Reply to / })).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^React to / })).toHaveCount(0);
  const reaction = timeline.locator('[data-reaction="thumbsup"]');
  await expect(reaction).toContainText("1");
  await expect(timeline.getByRole("button", { name: /Add yours|Take yours back/ })).toHaveCount(0);
  await page.getByRole("button", { name: /^Show 1 reply/ }).click();
  await expect(page.getByText("Looks right to me", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Reply in thread" })).toHaveCount(0);
});

test("a board another person deletes while it is open says it is no longer available", async ({ page }) => {
  aboard("up");
  const found = execFileSync("find", [home, "-name", "local-owner-token"], { encoding: "utf8" }).trim().split("\n")[0];
  const owner = readFileSync(found, "utf8").trim();
  // sol makes a board and puts alex on it; sol, its creator, deletes it later.
  const invite = await api(owner, "POST", "/v1/invites", {});
  const sol = await api("", "POST", "/v1/connect", { invite: invite.invite, handle: "sol", key_name: "laptop" });
  const solKey = (sol.key as { token: string }).token;
  const made = await api(solKey, "POST", "/v1/boards", { template: "general", title: "Sol's board" });
  const board = made.name as string;
  await api(solKey, "POST", `/v1/boards/${board}/people`, { handle: "alex" });
  const { name: other } = await newBoard("Untouched");

  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const nav = page.getByRole("navigation", { name: "Boards" });
  await expect(nav.locator(`a[href="/?board=${board}"]`)).toBeVisible();
  await api(solKey, "POST", `/v1/boards/${board}/archive`, {});
  await expect(page.getByRole("region", { name: "Archived board", exact: true })).toBeVisible();
  await api(solKey, "POST", `/v1/boards/${board}/delete`, {});

  const gone = page.getByRole("region", { name: "Board unavailable" });
  await expect(gone).toContainText("This board is no longer available.");
  await expect(page.getByRole("form", { name: "Post a message" })).toHaveCount(0);
  await expect(page.getByText("Sol's board")).toHaveCount(0);
  await gone.getByRole("link", { name: "your boards" }).click();
  await expect(page.locator(`a[href="/?board=${board}"]`)).toHaveCount(0);
  await expect(page.locator(`a[href="/?board=${other}"]`)).toBeVisible();
});

// holdStream keeps the page's event stream connections waiting, so a test decides what
// arrives: hint(id) answers the waiting connection with one board_unavailable for id,
// and the page connects again, to wait for the next. Nothing else reaches the stream.
async function holdStream(page: Page): Promise<{ hint: (id: string) => Promise<void> }> {
  const waiting: Route[] = [];
  await page.route("**/v1/stream", (route) => {
    waiting.push(route);
  });
  return {
    hint: async (id: string) => {
      await expect.poll(() => waiting.length).toBeGreaterThan(0);
      await waiting.shift()!.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream" },
        body: `event: board_unavailable\ndata: ${JSON.stringify({ board_id: id })}\n\n`,
      });
    },
  };
}

test("a board_unavailable hint for a board never seen, or for another board still open, changes nothing", async ({ page }) => {
  const { name: board } = await newBoard("Hint check");
  const other = await newBoard("Hint neighbour");
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  const stream = await holdStream(page);
  await openLink(page, open.url);
  const composer = page.getByRole("form", { name: "Post a message" });
  const nav = page.getByRole("navigation", { name: "Boards" });
  await expect(composer).toBeVisible();
  await expect(nav.locator(`a[href="/?board=${other.name}"]`)).toBeVisible();

  // The list is read again only for a board the page has seen, and then shows it still.
  let listed = 0;
  page.on("request", (r) => {
    if (new URL(r.url()).pathname === "/v1/boards") listed++;
  });
  for (const [id, seen] of [
    ["brd_01JB8Z2Y5X4W3V2T1S0R9Q8P7Z", false],
    [other.id, true],
  ] as const) {
    const before = listed;
    await stream.hint(id);
    if (seen) await expect.poll(() => listed).toBeGreaterThan(before);
    await expect(nav.locator(`a[href="/?board=${other.name}"]`)).toBeVisible();
    await expect(page.getByRole("heading", { level: 1 })).toContainText("Hint check");
    await expect(composer).toBeVisible();
    await expect(page.getByRole("region", { name: "Board unavailable" })).toHaveCount(0);
    if (!seen) expect(listed).toBe(before);
  }
});

test("a board_unavailable hint hides stale data until a fresh read succeeds", async ({ page }) => {
  const flaky = await newBoard("Flaky read");
  const board = flaky.name;
  await api(ownerKey(), "POST", `/v1/boards/${board}/messages`, { body: "Finished the plan", to: ["all"] });
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  const stream = await holdStream(page);
  await openLink(page, open.url);
  const composer = page.getByRole("form", { name: "Post a message" });
  await expect(composer).toBeVisible();
  // The board has loaded (the message box shows before it does) before any read fails.
  await expect(page.getByText("Finished the plan", { exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Flaky read");

  for (const fail of ["5xx", "network"] as const) {
    let failed = 0;
    await page.route(`**/v1/boards/${board}`, (route) => {
      failed++;
      return fail === "5xx"
        ? route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: { code: "internal", message: "Try again.", hint: "" } }) })
        : route.abort("connectionreset");
    });
    await stream.hint(flaky.id);
    await expect.poll(() => failed).toBeGreaterThan(0);
    await expect(page.getByText("Finished the plan", { exact: true })).toBeHidden();
    await page.unroute(`**/v1/boards/${board}`);
    await expect(page.getByRole("region", { name: "Board unavailable" })).toHaveCount(0);
    await expect(page.getByRole("heading", { level: 1 })).toContainText("Flaky read");
    await expect(composer).toBeVisible();
    await expect(page.getByText("Finished the plan", { exact: true })).toBeVisible();
  }
});

// holdLists answers every board list the page asks for from the server at the moment it
// asks, then holds that answer until release(i), so a test can deliver an old list after
// newer news. edit may change the held answer, to mark it.
type ListBody = { boards: { id: string; title: string | null }[] };
async function holdLists(page: Page, edit: (body: ListBody) => void = () => {}) {
  const held: { route: Route; body: string; status: number }[] = [];
  await page.route(
    (url) => url.pathname === "/v1/boards",
    async (route) => {
      const resp = await route.fetch();
      const body = (await resp.json()) as ListBody;
      edit(body);
      held.push({ route, body: JSON.stringify(body), status: resp.status() });
    },
  );
  return {
    count: () => held.length,
    release: (i: number) => held[i].route.fulfill({ status: held[i].status, contentType: "application/json", body: held[i].body }),
  };
}

// retitle marks a held list's copy of one board, so a test sees when that list is shown.
function retitle(id: string, title: string) {
  return (body: ListBody) => {
    for (const b of body.boards) if (b.id === id) b.title = title;
  };
}

// otherWithUnread makes a board pat writes one message on, unread for alex.
async function otherWithUnread(title: string): Promise<{ name: string; id: string; seq: number }> {
  const pat = await person("pat");
  const b = await newBoard(title);
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/people`, { handle: "pat" });
  const m = await api(pat, "POST", `/v1/boards/${b.name}/messages`, { body: `A note on ${title}.`, to: ["all"] });
  return { ...b, seq: m.seq as number };
}

// archivedInList is how many archived boards the board list's Archived group counts; 0
// when it has none.
async function archivedInList(page: Page): Promise<number> {
  const group = page.getByRole("region", { name: "Archived boards" });
  if ((await group.count()) === 0) return 0;
  return Number((await group.getByRole("button", { name: /Archived/ }).innerText()).replace(/\D/g, ""));
}

// frames waits for the page to render twice, so work its scripts queued has shown.
async function frames(page: Page) {
  await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
}

test("a board list read before an acknowledgement never brings back the unread count (board view)", async ({ page }) => {
  const here = await newBoard("Stale list here");
  const other = await otherWithUnread("Stale list other");
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const link = page.getByRole("navigation", { name: "Boards" }).locator(`a[href="/?board=${other.name}"]`);
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText("1");

  const lists = await holdLists(page, retitle(other.id, "Stale snapshot"));
  // A message here makes the page read the list again; the server answers while the
  // other board still has one unread, and the answer is held.
  await api(ownerKey(), "POST", `/v1/boards/${here.name}/messages`, { body: "Moving on.", to: ["all"] });
  await expect.poll(lists.count).toBe(1);
  await api(ownerKey(), "POST", `/v1/boards/${other.name}/ack`, { up_to: other.seq });
  await expect(link.locator(".unread-count")).toHaveCount(0);
  await lists.release(0);
  await expect(link).toContainText("Stale snapshot");
  await expect(link.locator(".unread-count")).toHaveCount(0);
});

test("a board list read before an acknowledgement never brings back the unread count (board list)", async ({ page }) => {
  const here = await newBoard("Home stale here");
  const other = await otherWithUnread("Home stale other");
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  await page.goto(`${base()}/`);
  const row = page.locator(".board-row", { has: page.locator(`a[href="/?board=${other.name}"]`) });
  await expect(row.locator(".unread")).toHaveText("1 unread");

  const lists = await holdLists(page, retitle(other.id, "Home snapshot"));
  await api(ownerKey(), "POST", `/v1/boards/${here.name}/messages`, { body: "Moving on.", to: ["all"] });
  await expect.poll(lists.count).toBe(1);
  await api(ownerKey(), "POST", `/v1/boards/${other.name}/ack`, { up_to: other.seq });
  await expect(row.locator(".unread")).toHaveCount(0);
  await lists.release(0);
  await expect(row).toContainText("Home snapshot");
  await expect(row.locator(".unread")).toHaveCount(0);
});

test("an acknowledgement answered after a newer message never hides that message's unread", async ({ page }) => {
  const pat = await person("pat");
  const here = await otherWithUnread("Held ack");
  // The page acknowledges the message it shows; the server takes it, and its answer is held.
  const acks: { route: Route; status: number; body: string }[] = [];
  await page.route(
    (url) => url.pathname === `/v1/boards/${here.name}/ack`,
    async (route) => {
      const resp = await route.fetch();
      acks.push({ route, status: resp.status(), body: await resp.text() });
    },
  );
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const link = page.getByRole("navigation", { name: "Boards" }).locator(`a[href="/?board=${here.name}"]`);
  await expect.poll(() => acks.length).toBe(1);
  await expect.poll(() => unreadOn(here.name)).toBe(0);
  await expect(link.locator(".unread-count")).toHaveCount(0);
  // A reply in a closed thread isn't shown, so it stays unread, at the same read position.
  const page1 = await api(pat, "GET", `/v1/boards/${here.name}/messages?newest=true&limit=1`);
  const root = (page1.messages as { id: string }[])[0];
  // The reply's head makes the page read the board and then the list again; both finish
  // before the old answer is let through, so nothing read later can mend it.
  const reread = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/boards");
  await api(pat, "POST", `/v1/boards/${here.name}/messages`, { body: "A reply alex hasn't opened.", to: ["all"], reply_to: root.id });
  await (await reread).finished();
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText("1");
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname === `/v1/boards/${here.name}/ack`);
  await acks[0].route.fulfill({ status: acks[0].status, contentType: "application/json", body: acks[0].body });
  await (await answered).finished();
  await frames(page);
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText("1");
  expect(unreadOn(here.name)).toBe(1);
});

test("a board gone from a fresh list leaves the board view, and the others keep their newer read counts", async ({ page }) => {
  const here = await newBoard("Fresh view here");
  const keep = await otherWithUnread("Fresh view keep");
  const gone = await newBoard("Fresh view gone");
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const nav = page.getByRole("navigation", { name: "Boards" });
  const keepLink = nav.locator(`a[href="/?board=${keep.name}"]`);
  const goneLink = nav.locator(`a[href="/?board=${gone.name}"]`);
  await expect(keepLink.locator(".unread-count [aria-hidden]")).toHaveText("1");
  await expect(goneLink).toBeVisible();

  const lists = await holdLists(page);
  await api(ownerKey(), "POST", `/v1/boards/${here.name}/messages`, { body: "Board view.", to: ["all"] });
  await expect.poll(lists.count).toBe(1);
  await api(ownerKey(), "POST", `/v1/boards/${keep.name}/ack`, { up_to: keep.seq });
  await expect(keepLink.locator(".unread-count")).toHaveCount(0);
  await api(ownerKey(), "POST", `/v1/boards/${gone.name}/archive`, {});
  await api(ownerKey(), "POST", `/v1/boards/${gone.name}/delete`, {});
  // Keep the first snapshot pending until the deletion hint has invalidated
  // it. Otherwise the archive alone can legitimately start a second read
  // before the deletion arrives and requires a third.
  await expect(goneLink).toHaveCount(0);
  await expect.poll(lists.count).toBe(2);
  await lists.release(0);
  await expect(keepLink.locator(".unread-count")).toHaveCount(0);
  await lists.release(1);
  await expect(goneLink).toHaveCount(0);
  await expect(keepLink.locator(".unread-count")).toHaveCount(0);
});

test("a board gone from a fresh list leaves the board list, and an older list can't bring it back", async ({ page }) => {
  const here = await newBoard("Fresh home here");
  const keep = await otherWithUnread("Fresh home keep");
  const gone = await newBoard("Fresh home gone");
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  await page.goto(`${base()}/`);
  const keepRow = page.locator(".board-row", { has: page.locator(`a[href="/?board=${keep.name}"]`) });
  const goneRow = page.locator(".board-row", { has: page.locator(`a[href="/?board=${gone.name}"]`) });
  await expect(keepRow.locator(".unread")).toHaveText("1 unread");
  await expect(goneRow).toBeVisible();

  const lists = await holdLists(page);
  await api(ownerKey(), "POST", `/v1/boards/${here.name}/messages`, { body: "List page.", to: ["all"] });
  await expect.poll(lists.count).toBe(1);
  await api(ownerKey(), "POST", `/v1/boards/${keep.name}/ack`, { up_to: keep.seq });
  await expect(keepRow.locator(".unread")).toHaveCount(0);
  await api(ownerKey(), "POST", `/v1/boards/${gone.name}/archive`, {});
  // Archive is queued behind the pending list. Deletion invalidates it,
  // so only one more list is needed, even if the old response arrives last.
  await api(ownerKey(), "POST", `/v1/boards/${gone.name}/delete`, {});
  await expect.poll(lists.count).toBe(2);
  await lists.release(1);
  await expect(goneRow).toHaveCount(0);
  const archivedNow = await archivedInList(page);
  await lists.release(0);
  await frames(page);
  await expect(goneRow).toHaveCount(0);
  expect(await archivedInList(page)).toBe(archivedNow);
  await expect(keepRow).toBeVisible();
  await expect(keepRow.locator(".unread")).toHaveCount(0);
});

// holdEvents keeps the page's event stream connections waiting, like holdStream, and
// send answers the waiting one with any one event, so a test can deliver a stream event
// late. The page connects again after each, to wait for the next.
async function holdEvents(page: Page): Promise<{ send: (event: string, data: unknown) => Promise<void> }> {
  const waiting: Route[] = [];
  await page.route("**/v1/stream", (route) => {
    waiting.push(route);
  });
  return {
    send: async (event: string, data: unknown) => {
      await expect.poll(() => waiting.length).toBeGreaterThan(0);
      await waiting.shift()!.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream" },
        body: `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`,
      });
    },
  };
}

test("a board list read while an acknowledgement waits never moves the read position back", async ({ page }) => {
  const here = await otherWithUnread("Cursor ack held");
  const neighbour = await newBoard("Cursor neighbour");
  // The stream is held, so only the reads and the acknowledgement say how far alex read.
  const events = await holdEvents(page);
  const acks: Route[] = [];
  await page.route(
    (url) => url.pathname === `/v1/boards/${here.name}/ack`,
    (route) => {
      acks.push(route);
    },
  );
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const link = page.getByRole("navigation", { name: "Boards" }).locator(`a[href="/?board=${here.name}"]`);
  await expect(page.getByText(`A note on Cursor ack held.`, { exact: true })).toBeVisible();
  // The page asks to acknowledge the message it shows; the server hasn't taken it yet.
  await expect.poll(() => acks.length).toBe(1);
  expect(unreadOn(here.name)).toBe(1);

  // A list read now still has the old read position, and is held.
  const lists = await holdLists(page);
  await events.send("board_unavailable", { board_id: neighbour.id });
  await expect.poll(lists.count).toBe(1);

  // The server takes the acknowledgement and the page gets its answer.
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname === `/v1/boards/${here.name}/ack`);
  await acks[0].continue();
  await (await answered).finished();
  expect(unreadOn(here.name)).toBe(0);
  await expect(link.locator(".unread-count")).toHaveCount(0);

  // The old list arrives last, read later than the acknowledgement started.
  const shown = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/boards");
  await lists.release(0);
  await (await shown).finished();
  await frames(page);
  await expect(link.locator(".unread-count")).toHaveCount(0);
});

test("a stream event delayed from before an acknowledgement never moves the read position back", async ({ page }) => {
  const here = await otherWithUnread("Cursor late event");
  const before = await api(ownerKey(), "GET", `/v1/boards/${here.name}`);
  const events = await holdEvents(page);
  const acked = page.waitForResponse((r) => new URL(r.url()).pathname === `/v1/boards/${here.name}/ack`);
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const link = page.getByRole("navigation", { name: "Boards" }).locator(`a[href="/?board=${here.name}"]`);
  await (await acked).finished();
  expect(unreadOn(here.name)).toBe(0);
  await expect(link.locator(".unread-count")).toHaveCount(0);

  // The unread event the server sent before the acknowledgement arrives only now.
  await events.send("unread", { board: here.name, board_id: here.id, read_up_to: before.read_up_to, unread: 1 });
  await frames(page);
  await expect(link.locator(".unread-count")).toHaveCount(0);
});

test("leaving a board clears its read count, a late event can't bring it back, and rejoining starts afresh", async ({ page }) => {
  const pat = await person("pat");
  const alexKey = ownerKey();
  // pat's open board, with alex on it and one message alex hasn't read.
  const made = await api(pat, "POST", "/v1/boards", { template: "general", title: "Pat's open board" });
  const board = { name: made.name as string, id: made.id as string };
  await api(pat, "POST", `/v1/boards/${board.name}/people`, { handle: "alex" });
  await api(pat, "POST", `/v1/boards/${board.name}/messages`, { body: "Before alex left.", to: ["all"] });
  const before = await api(alexKey, "GET", `/v1/boards/${board.name}`);
  const here = await newBoard("Leave check here");

  // The page's board lists also show open boards alex isn't on (all=true), as the
  // server gives them: on_board false, with no read position or unread count.
  await page.route(
    (url) => url.pathname === "/v1/boards",
    (route) => {
      const url = new URL(route.request().url());
      url.searchParams.set("all", "true");
      return route.continue({ url: url.toString() });
    },
  );
  const events = await holdEvents(page);
  await openLink(page, JSON.parse(aboard("open", "--board", here.name, "--json")).url);
  const link = page.getByRole("navigation", { name: "Boards" }).locator(`a[href="/?board=${board.name}"]`);
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText("1");

  // alex leaves; the list read after it still shows the open board, without bookkeeping.
  await api(alexKey, "POST", `/v1/boards/${board.name}/leave`, {});
  const fresh = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/boards");
  await events.send("board_unavailable", { board_id: board.id });
  const listed = (await (await fresh).json()) as { boards: { id: string; on_board: boolean; unread?: number }[] };
  const row = listed.boards.find((b) => b.id === board.id);
  expect(row?.on_board).toBe(false);
  expect(row?.unread).toBeUndefined();
  await expect(link).toBeVisible();
  await expect(link.locator(".unread-count")).toHaveCount(0);

  // An unread event from before the leave, arriving late, changes nothing.
  await events.send("unread", { board: board.name, board_id: board.id, read_up_to: before.read_up_to, unread: 1 });
  await frames(page);
  await expect(link.locator(".unread-count")).toHaveCount(0);

  // alex comes back and pat writes again: the fresh list's bookkeeping shows.
  await api(alexKey, "POST", `/v1/boards/${board.name}/people`, { handle: "alex" });
  await api(pat, "POST", `/v1/boards/${board.name}/messages`, { body: "After alex came back.", to: ["all"] });
  const now = unreadOn(board.name);
  expect(now).toBeGreaterThan(0);
  const again = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/boards");
  await events.send("board_unavailable", { board_id: board.id });
  await (await again).finished();
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText(String(now));
});

// fakeBoard is a board as a fresh read returns it, for ReadProgress on its own: only the
// fields it reads matter.
function fakeBoard(id: string, read: { read_up_to: number; unread: number } | null): Board {
  return { id, name: "general", on_board: read !== null, ...(read ?? {}) } as unknown as Board;
}

test("a not-on-board read that started before a rejoin read never clears the rejoined bookkeeping", () => {
  const p = new ReadProgress();
  const id = "brd_01JB8Z2Y5X4W3V2T1S0R9Q8P7N";
  p.board(fakeBoard(id, { read_up_to: 3, unread: 1 }), p.next());
  // A read starts while the person is off the board; its answer is held (generation 10).
  const offRead = p.next();
  // They rejoin, and a read that started later is taken first (generation 11).
  const onRead = p.next();
  expect(p.board(fakeBoard(id, { read_up_to: 5, unread: 2 }), onRead)).toMatchObject({ read_up_to: 5, unread: 2 });
  // The older not-on-board answer arrives last and changes nothing.
  p.board(fakeBoard(id, null), offRead);
  expect(p.apply(fakeBoard(id, null))).toMatchObject({ read_up_to: 5, unread: 2 });
  // Bookkeeping carries on: a new message at the same position raises the count.
  p.note(id, p.next(), 5, 3);
  expect(p.apply(fakeBoard(id, null))).toMatchObject({ read_up_to: 5, unread: 3 });

  // The other way round: an older on-board read never undoes a newer leave.
  const onAgain = p.next();
  const offAgain = p.next();
  expect(p.board(fakeBoard(id, null), offAgain)).toMatchObject({ read_up_to: undefined, unread: undefined });
  p.board(fakeBoard(id, { read_up_to: 6, unread: 4 }), onAgain);
  expect(p.apply(fakeBoard(id, null))).toMatchObject({ read_up_to: undefined, unread: undefined });
});

test("direct replies appear separately from each recipient's delivery receipt", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Reply receipts", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const reviewer = agentToken("reviewer", board);
  const messages = `/v1/boards/${board}/messages`;
  const root = await api(ownerKey(), "POST", messages, { to: ["@writer", "@reviewer"], body: "Can you both check the dates?" });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const mark = page.locator(".message", { hasText: "Can you both check the dates?" }).locator(".receipt-mark");
  await expect(mark).toHaveText("Pending");
  const row = page.locator('[data-agent="reviewer"] .agent-row');
  await expect(row).toContainText("session status unknown");
  await row.click();
  await expect(page.getByText("Automatic delivery unconfirmed.")).toBeVisible();

  const answer = await api(reviewer, "POST", messages, { body: "The second date is correct.", reply_to: root.id, to: ["@alex"] });
  await expect(mark).toHaveText("Pending · 1 of 2 replied");
  await expect(mark).toHaveAttribute("aria-label", new RegExp(`reviewer: awaiting receipt, session status unknown · replied in #${answer.seq}`));
  await hoverUntil(page, mark, async () => {
    await expect(page.locator(".receipt-list")).toContainText(`reviewer: awaiting receipt, session status unknown · replied in #${answer.seq}`);
    await expect(page.locator(".receipt-list")).toContainText("writer: awaiting receipt, session status unknown");
  });
  aboard("inbox", "--as", "reviewer", "--board", board);
  await expect(mark).toHaveText("1 of 2 · 1 of 2 replied");
  await expect(mark).toHaveAttribute("aria-label", new RegExp(`reviewer: received · replied in #${answer.seq}`));
});

test("an agent's reply to the person opens its thread, so the person reads it and its receipt says so", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Replies to me", "--json"));
  const board: string = pair.board.name;
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  await page.getByRole("combobox", { name: "Message everyone" }).fill("What's the plan for the intro?");
  await page.getByRole("button", { name: "Post" }).click();
  const ask = page.locator(".message", { hasText: "What's the plan for the intro?" });
  await expect(ask).toContainText("You");

  // The writer replies in the thread, to the person by default; it arrives live.
  const read = JSON.parse(aboard("read", "--as", "writer", "--board", board, "--json"));
  const root = read.messages.find((m: { body: string }) => m.body === "What's the plan for the intro?");
  const reply = JSON.parse(aboard("say", "--as", "writer", "--board", board, "--reply", root.id, "Diagram first, then the text.", "--json")).message;
  expect(reply.to).toEqual(["@alex"]);
  const shown = page.locator(`[data-thread="${root.id}"] .message`, { hasText: "Diagram first, then the text." });
  await expect(shown).toBeVisible();
  await expect(shown.locator(".receipt-mark")).toHaveText("@alex · Read");
  await expect.poll(() => unreadOn(board)).toBe(0);
  expect(aboard("read", "--receipts", String(reply.seq), "--as", "writer", "--board", board)).toMatch(/alex\s+read/);
});

test("a message to a person is never pending, and a mixed one is pending for its agents only", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Receipts to people", "--json"));
  const board: string = pair.board.name;
  aboard("join", pair.join.line);
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const mark = (text: string) => page.locator(".message", { hasText: text }).locator(".receipt-mark");

  // Agent to agent: pending until the recipient's inbox takes it, then received.
  aboard("say", "--as", "writer", "--board", board, "--to", "@reviewer", "Agent to agent note.");
  await expect(mark("Agent to agent note.")).toHaveText("@reviewer · Pending");
  aboard("inbox", "--as", "reviewer", "--board", board);
  await expect(mark("Agent to agent note.")).toHaveText("@reviewer · Received");

  // Agent to person: never pending. It reads "Unread" while the person's read position is
  // before it, and "Read" once it has passed.
  aboard("read", "--mark-read", "--board", board);
  for (let i = 1; i <= 30; i++) aboard("say", "--as", "writer", "--board", board, `Filler ${i}, written out so the timeline scrolls.`);
  aboard("say", "--as", "writer", "--board", board, "--to", "@alex", "Brief is up for you.");
  aboard("say", "--as", "writer", "--board", board, "--to", "@alex,@reviewer", "Mixed note for you both.");
  await expect(page.getByText("Mixed note for you both.")).toBeVisible();
  await expect(mark("Brief is up for you.")).toHaveText(/^@alex · (Unread|Read)$/);

  // Mixed: the mark speaks for the agent. The person never makes it pending, and the
  // hover lists them as unread or read.
  await expect(mark("Mixed note for you both.")).toHaveText("@reviewer · Pending");
  await hoverUntil(page, mark("Mixed note for you both."), async () => {
    await expect(page.locator(".receipt-list")).toContainText(/alex: (unread|read)/, { timeout: 2000 });
    await expect(page.locator(".receipt-list")).toContainText("reviewer: awaiting receipt, session status unknown", { timeout: 2000 });
  });
  await page.mouse.move(0, 0);
  aboard("inbox", "--as", "reviewer", "--board", board);
  await expect(mark("Mixed note for you both.")).toHaveText("@reviewer · Received");

  // Once the person reads the board, the message to them reads "Read".
  const markAll = page.getByRole("button", { name: "Mark all as read", exact: true });
  if (await markAll.count()) await markAll.click();
  await expect.poll(() => unreadOn(board)).toBe(0);
  await expect(mark("Brief is up for you.")).toHaveText("@alex · Read");
});

test("Mark all as read moves the person's read position to the newest message, and what arrives after stays unread", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Catch up", "--json"));
  const board: string = pair.board.name;
  const say = (...args: string[]) => JSON.parse(aboard("say", "--as", "writer", "--board", board, ...args, "--json")).message as { seq: number };
  say("Before you left.");
  aboard("read", "--mark-read", "--board", board);
  const first = say("--to", "@alex", "First new one, for you.");
  for (let i = 1; i <= 30; i++) say(`Catch-up step ${i}, written out so the timeline scrolls.`);
  const last = say("--to", "@alex", "Last new one, also for you.");
  expect(unreadOn(board)).toBe(32);

  // Opening at the newest message reads nothing above it, so the board stays unread, with
  // the divider above the first new message and the control in the header.
  const open = JSON.parse(aboard("open", "--board", board, "--json"));
  await openLink(page, open.url);
  const newest = page.locator(".message", { hasText: "Last new one, also for you." });
  await expect(newest).toBeVisible();
  await expect(page.locator(".new-divider + .message")).toContainText("First new one, for you.");
  await expect(newest.locator(".receipt-mark")).toHaveText("@alex · Unread");
  const nav = page.getByRole("navigation", { name: "Boards" });
  const link = nav.locator(`a[href="/?board=${board}"]`);
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText(/\d+/);
  expect(unreadOn(board)).toBeGreaterThan(0);

  // Mark all as read clears the count, the divider and the control, and the person's
  // receipts read "read", here and from the CLI.
  await page.getByRole("button", { name: "Mark all as read", exact: true }).click();
  await expect(link.locator(".unread-count")).toHaveCount(0);
  await expect(page.locator(".new-divider")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Mark all as read", exact: true })).toHaveCount(0);
  await expect(newest.locator(".receipt-mark")).toHaveText("@alex · Read");
  expect(unreadOn(board)).toBe(0);
  for (const m of [first, last]) {
    expect(aboard("read", "--receipts", String(m.seq), "--as", "writer", "--board", board)).toMatch(/alex\s+read/);
  }

  // Reading further back, a message that arrives afterwards stays unread.
  await page.locator(".timeline").evaluate((el) => {
    el.scrollTop = 0;
    el.dispatchEvent(new Event("scroll"));
  });
  await expect(page.getByRole("button", { name: /Jump to newest/ })).toBeVisible();
  say("Arrived after you caught up.");
  await expect(link.locator(".unread-count [aria-hidden]")).toHaveText("1");
  await expect(page.getByRole("button", { name: "Mark all as read", exact: true })).toBeVisible();
  expect(unreadOn(board)).toBe(1);

  // Another board offers it in the board list, on hover. A message posted while the
  // request is on its way is newer than the click, and stays unread. The count can come
  // from the stream before a reread of the list brings the board's head, so the list is
  // held here: marking reads everything the count stood for, not only what the list knew.
  const other = await newBoard("Other catch up");
  const pat = await person("pat");
  await api(ownerKey(), "POST", `/v1/boards/${other.name}/people`, { handle: "pat" });
  const otherLink = nav.locator(`a[href="/?board=${other.name}"]`);
  await expect(otherLink).toBeVisible();
  let listed: () => void = () => {};
  const stale = new Promise<void>((done) => (listed = done));
  const isList = (url: URL) => url.pathname === "/v1/boards";
  await page.route(isList, async (route: Route) => {
    await stale;
    await route.continue();
  });
  for (const body of ["One on the other board.", "Two on the other board."]) {
    await api(pat, "POST", `/v1/boards/${other.name}/messages`, { body, to: ["all"] });
  }
  await expect(otherLink.locator(".unread-count [aria-hidden]")).toHaveText("2");

  let release: () => void = () => {};
  const held = new Promise<void>((done) => (release = done));
  let sent: () => void = () => {};
  const asked = new Promise<void>((done) => (sent = done));
  await page.route(`**/v1/boards/${other.name}/ack`, async (route: Route) => {
    sent();
    await held;
    await route.continue();
  });
  await otherLink.hover();
  await nav.getByRole("button", { name: "Mark all as read on Other catch up" }).click();
  await asked;
  await api(pat, "POST", `/v1/boards/${other.name}/messages`, { body: "Three, after the click.", to: ["all"] });
  await expect(otherLink.locator(".unread-count [aria-hidden]")).toHaveText("3");
  release();
  await expect(otherLink.locator(".unread-count [aria-hidden]")).toHaveText("1");
  await expect.poll(() => unreadOn(other.name)).toBe(1);
  // The held rereads of the list, answered now, leave it at the newest position.
  const reread = page.waitForResponse((r) => isList(new URL(r.url())));
  listed();
  await reread;
  await page.unroute(isList);
  await expect(otherLink.locator(".unread-count [aria-hidden]")).toHaveText("1");
});

test("a board owner removes another person's agent from the panel, and Show removed lists it", async ({ page }) => {
  const b = await newBoard("Removal check");
  const rowan = await person("rowan");
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/people`, { handle: "rowan" });
  const joined = await api(rowan, "POST", "/v1/join", { board: b.name, role: "member" });
  const agent = (joined.agent as { name: string }).name;
  const token = joined.token as string;

  const open = JSON.parse(aboard("open", "--board", b.name, "--json"));
  await openLink(page, open.url);
  const panel = page.getByRole("complementary", { name: "Removal check" });
  const item = panel.locator(`[data-agent="${agent}"]`);
  await expect(item).toBeVisible();

  // Cancel changes nothing; Remove, in the agent's details, asks first, then removes the
  // agent for good.
  await item.locator(".agent-row").click();
  await expect(item.getByRole("button", { name: "Rename agent" })).toHaveCount(0);
  await item.getByRole("button", { name: `Remove ${agent}` }).click();
  const dialog = page.getByRole("alertdialog");
  await expect(dialog).toContainText(`Remove ${agent}?`);
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(item).toBeVisible();
  await item.getByRole("button", { name: `Remove ${agent}` }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove", exact: true }).click();
  await expect(item).toHaveCount(0);

  // The record says who removed whose agent, and the agent's token is refused.
  await expect(page.locator(".board-event", { hasText: `alex removed rowan's agent ${agent}` })).toBeVisible();
  const refused = await fetch(`${base()}/v1/me/inbox`, { headers: { Authorization: `Bearer ${token}` } });
  expect(refused.status).toBe(403);
  expect(((await refused.json()) as { error: { code: string } }).error.code).toBe("agent_removed");

  await panel.getByRole("button", { name: "Show removed" }).click();
  await expect(panel.locator(`[data-removed-agent="${agent}"]`)).toContainText("removed by an owner");
  await expect(panel.locator(`[data-removed-agent="${agent}"] button`)).toHaveCount(0);
});

test("the owner restores a removed agent by name after confirming in the panel", async ({ page }) => {
  const b = await newBoard("Restore check");
  const owner = ownerKey();
  const join = () => api(owner, "POST", "/v1/join", { board: b.name, role: "member", name: "night-reviewer" });
  const first = await join();
  const id = (first.agent as { id: string }).id;
  await api(first.token as string, "POST", `/v1/boards/${b.name}/messages`, { body: "Original review" });
  await api(owner, "DELETE", `/v1/boards/${b.name}/members/${id}`);
  await openLink(page, JSON.parse(aboard("open", "--board", b.name, "--json")).url);
  const panel = page.getByRole("complementary", { name: "Restore check" });
  const row = panel.locator('[data-removed-agent="night-reviewer"]');
  await panel.getByRole("button", { name: "Show removed" }).click();
  const restore = row.getByRole("button", { name: "Restore", exact: true });
  const dialog = page.getByRole("alertdialog");
  await restore.click();
  await expect(dialog).toContainText("night-reviewer");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await restore.click();
  await dialog.getByRole("button", { name: "Allow reconnect" }).click();
  const command = `aboard join --board ${b.name} --name night-reviewer --server ${new URL(page.url()).origin}`;
  await expect(row.locator("code")).toHaveText(command);
  await expect(row.getByRole("button", { name: "Copy command" })).toBeVisible();
  await row.getByRole("button", { name: "Cancel restore" }).click();
  await restore.click();
  await dialog.getByRole("button", { name: "Allow reconnect" }).click();
  await expect(row).toContainText("Reconnect by");
  await panel.getByRole("button", { name: "Hide removed" }).click();
  await panel.getByRole("button", { name: "Show removed" }).click();
  await expect(row).toContainText("Reconnect by");
  const second = await join();
  expect((second.agent as { id: string }).id).toBe(id);
  await expect(panel.locator('[data-agent="night-reviewer"]')).toBeVisible();
  await expect(row).toHaveCount(0);
  await expect(page.locator(".board-event", { hasText: "alex restored @night-reviewer" })).toBeVisible();
  await expect(page.getByText("Original review", { exact: true }).first()).toBeVisible();
});

test("tasks connect the Work panel, task view and conversation", async ({ page }) => {
  const board = await newBoard("Task UI check");
  const task = await api(ownerKey(), "POST", `/v1/boards/${board.name}/tasks`, { title: "Review the quickstart", about: "Check the fresh-machine path." });
  await api(ownerKey(), "POST", `/v1/boards/${board.name}/messages`, { body: "The fresh setup needs a review.", to: ["all"], about: [task.ref] });
  await api(ownerKey(), "POST", `/v1/boards/${board.name}/messages`, { body: "An unrelated note.", to: ["all"] });
  await openLink(page, JSON.parse(aboard("open", "--board", board.name, "--json")).url);
  await expect(page.getByRole("button", { name: `Open task ${task.ref}`, exact: true }).first()).toBeVisible();
  await page.getByRole("tab", { name: /^Tasks/ }).click();
  await page.getByRole("button", { name: "By status", exact: true }).click();
  await expect(page.getByRole("region", { name: "Not picked up", exact: true })).toContainText("Review the quickstart");
  await page.getByRole("button", { name: `Open task ${task.ref}`, exact: true }).first().click();
  const detail = page.getByRole("region", { name: `Task ${task.ref}`, exact: true });
  await expect(detail).toContainText("Check the fresh-machine path.");
  await expect(detail).toContainText("Where it stands");
  await api(ownerKey(), "POST", `/v1/boards/${board.name}/tasks/${task.ref}/start`, {});
  await api(ownerKey(), "PATCH", `/v1/boards/${board.name}/tasks/${task.ref}`, { stands: "Checking the clean setup next.", stands_base: 0 });
  await expect(detail).toContainText("Checking the clean setup next.");
  if (process.env.TASK_UI_QA) {
    for (const theme of ["Light", "Dark"]) {
      await page.getByRole("button", { name: /^You are alex/ }).click();
      await page.getByRole("menuitemradio", { name: theme, exact: true }).click();
      for (const [device, size] of [["desktop", { width: 1440, height: 1000 }], ["mobile", { width: 390, height: 844 }]] as const) {
        await page.setViewportSize(size);
        await page.screenshot({ path: `${process.env.TASK_UI_QA}/tasks-${device}-${theme.toLowerCase()}.png`, fullPage: true, animations: "disabled" });
      }
    }
    await page.setViewportSize({ width: 1440, height: 1000 });
  }
  await detail.getByRole("button", { name: `Show only ${task.ref} in the conversation` }).click();
  await expect(page.getByText(`Narrowed to ${task.ref}`, { exact: false })).toBeVisible();
  await expect(page.getByText("The fresh setup needs a review.", { exact: true })).toBeVisible();
  await expect(page.getByText("An unrelated note.", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Show everything" }).click();
  await expect(page.getByText("An unrelated note.", { exact: true })).toBeVisible();
});


test("task cards and the task panel show who is on each task, and Tell the team sends a task message", async ({ page }) => {
  // Three agents: claude and codex with their harnesses, and writer with none. The
  // server limits joins per address and the whole spec shares one, so a join that is
  // turned away for that is tried again once the minute has passed.
  const { name: board } = await newBoard("Task board");
  const join = async (...args: string[]) => {
    const line = JSON.parse(aboard("invite", "--board", board, "--json")).join_line;
    await expect(() => aboard("join", line, ...args)).toPass({ timeout: 90_000, intervals: [5_000] });
  };
  await join("--name", "claude", "--harness", "claude-code");
  await join("--name", "codex", "--harness", "codex");
  await join("--name", "writer");
  const tasks = `/v1/boards/${board}/tasks`;
  const doing = await api(ownerKey(), "POST", tasks, { title: "Move payment intents to the v2 API", about: "The v1 endpoints close next month." });
  const waiting = await api(ownerKey(), "POST", tasks, { title: "Document the v2 webhooks" });
  const finished = await api(ownerKey(), "POST", tasks, { title: "Rotate the staging key" });
  await api(agentToken("claude"), "POST", `${tasks}/${doing.ref}/start`, {});
  await api(agentToken("codex"), "POST", `${tasks}/${doing.ref}/join`, {});
  await api(agentToken("claude"), "PATCH", `${tasks}/${doing.ref}`, { stands: "Intents move over; refunds are next.", stands_base: 0 });
  await api(agentToken("claude"), "POST", `/v1/boards/${board}/messages`, { body: "Refunds still call v1.", to: ["all"], about: [doing.ref] });
  await api(ownerKey(), "POST", `${tasks}/${finished.ref}/done`, { note: "Rotated and revoked." });

  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  await page.getByRole("tab", { name: /^Tasks/ }).click();
  await page.getByRole("button", { name: "By status", exact: true }).click();
  const progress = page.getByRole("region", { name: "In progress", exact: true });
  await expect(progress).toContainText("Move payment intents to the v2 API");
  const shots = process.env.TASK_UI_SHOTS;
  const capture = async (what: string, prep: () => Promise<void> = async () => {}) => {
    if (!shots) return;
    for (const theme of ["Light", "Dark"]) {
      await page.setViewportSize({ width: 1440, height: 1000 });
      await page.getByRole("button", { name: /^You are alex/ }).click();
      await page.getByRole("menuitemradio", { name: theme, exact: true }).click();
      await page.keyboard.press("Escape");
      for (const [device, size] of [["desktop", { width: 1440, height: 1000 }], ["mobile", { width: 390, height: 844 }]] as const) {
        await page.setViewportSize(size);
        await prep();
        await page.screenshot({ path: `${shots}/${what}-${device}-${theme.toLowerCase()}.png`, fullPage: true, animations: "disabled" });
      }
    }
    await page.setViewportSize({ width: 1280, height: 720 });
  };
  await capture("tasks");

  // The board panel lists agents as compact rows; a row opens the agent's details.
  const writerRow = page.locator('[data-agent="writer"]');
  const writerDetails = async () => {
    if ((await writerRow.locator(".agent-row").getAttribute("aria-expanded")) !== "true") await writerRow.locator(".agent-row").click();
    await writerRow.scrollIntoViewIfNeeded();
  };
  await writerDetails();
  await expect(page.getByRole("dialog", { name: "writer's details" })).toContainText("No messages on this board yet.");
  await capture("agent-details", writerDetails);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog", { name: "writer's details" })).toHaveCount(0);

  // A card shows everyone on the task with their harness mark, owner first, and counts
  // its conversation only when there is one.
  const card = page.locator(`[data-task="${doing.ref}"]`);
  await expect(card.locator('[data-on-task="claude"] [data-harness="claude-code"]')).toBeVisible();
  await expect(card.locator('[data-on-task="codex"] [data-harness="codex"]')).toBeVisible();
  await expect(card.locator('[data-on-task="claude"]')).toContainText("owner");
  await expect(card).toContainText("1 in conversation");
  const open = page.locator(`[data-task="${waiting.ref}"]`);
  await expect(open).toContainText("No owner · opened by alex");
  await expect(open).not.toContainText("in conversation");
  await expect(page.getByRole("tabpanel")).not.toContainText("0 messages");
  // writer is on no task, so it waits beside the work nobody has taken.
  const notPicked = page.getByRole("region", { name: "Not picked up", exact: true });
  await expect(notPicked.locator('[data-free-agent="writer"] [data-harness="other"]')).toBeVisible();
  // Needs you and Blocked appear only with a task an open ask blocks.
  await expect(page.getByRole("region", { name: "Needs you", exact: true })).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Blocked", exact: true })).toHaveCount(0);
  await expect(page.locator(`[data-task="${finished.ref}"]`)).toHaveCount(0);
  await page.getByRole("button", { name: "1 task done · show" }).click();
  await expect(page.locator(`[data-task="${finished.ref}"]`)).toContainText("Rotate the staging key");

  // The panel: About, Where it stands with its byline, the conversation and who is on it.
  await card.getByRole("button", { name: `Open task ${doing.ref}`, exact: true }).click();
  const detail = page.getByRole("region", { name: `Task ${doing.ref}`, exact: true });
  await expect(detail.getByRole("heading", { name: "About" })).toBeVisible();
  await expect(detail).toContainText("The v1 endpoints close next month.");
  await expect(detail.locator(".where-it-stands")).toContainText("Intents move over; refunds are next.");
  await expect(detail.locator(".where-it-stands")).toContainText(/Updated by claude · (just now|\d+ min ago) · 1 message since/);
  await expect(detail.getByRole("heading", { name: "Conversation · 1" })).toBeVisible();
  const onIt = detail.locator(".on-it");
  await expect(onIt.locator('[data-on-task="claude"] [data-harness="claude-code"]')).toBeVisible();
  await expect(onIt.locator('[data-on-task="claude"]')).toContainText("Claude Code");
  await expect(onIt.locator('[data-on-task="codex"]')).toContainText(/working|idle|session status unknown/);
  await capture("task-panel");

  // Hold fills in an ordinary message to the agents on the task, which can be edited;
  // Send posts it about the task.
  const tell = detail.locator(".tell");
  await tell.getByRole("button", { name: "Hold", exact: true }).click();
  await expect(tell.getByRole("textbox")).toHaveValue(`${doing.ref}: hold here. Finish what you're on, then wait until I say go.`);
  await expect(tell.locator(".tell-to")).toHaveText(`To claude, codex · about ${doing.ref}`);
  await tell.getByRole("textbox").fill(`${doing.ref}: hold here until the refunds review.`);
  await tell.getByRole("button", { name: "Send" }).click();
  await expect(detail.locator(".tell-sent")).toContainText("Sent to claude, codex.");
  const posted = (await api(ownerKey(), "GET", `/v1/boards/${board}/messages?newest=true&limit=1`)).messages as { body: string; to: string[]; about: { ref: string }[] }[];
  expect(posted[0].body).toBe(`${doing.ref}: hold here until the refunds review.`);
  expect(posted[0].to.sort()).toEqual(["@claude", "@codex"]);
  expect(posted[0].about.map((a) => a.ref)).toContain(doing.ref);
  await detail.getByRole("button", { name: "Show it in the conversation" }).click();
  await expect(page.getByText(`Narrowed to ${doing.ref}`, { exact: false })).toBeVisible();
  await expect(page.getByText(`${doing.ref}: hold here until the refunds review.`, { exact: true })).toBeVisible();

  // A task nobody is on offers no Hold or Split, and Reassign asks everyone.
  await page.getByRole("tab", { name: /^Tasks/ }).click();
  await open.getByRole("button", { name: `Open task ${waiting.ref}`, exact: true }).click();
  const other = page.getByRole("region", { name: `Task ${waiting.ref}`, exact: true }).locator(".tell");
  await expect(other.getByRole("button", { name: "Hold", exact: true })).toHaveCount(0);
  await expect(other.getByRole("button", { name: "Split", exact: true })).toHaveCount(0);
  await other.getByRole("button", { name: "Reassign", exact: true }).click();
  await expect(other.locator(".tell-to")).toHaveText(`To everyone · about ${waiting.ref}`);

  // A blocking ask from claude to codex puts the task under Blocked, with the question;
  // codex's answer moves it back.
  const messages = `/v1/boards/${board}/messages`;
  const toCodex = await api(agentToken("claude"), "POST", messages, { body: "Refunds: keep v1 or move to v2?", to: ["@codex"], ask: { options: ["Keep v1", "Move to v2"] } });
  const blocked = page.getByRole("region", { name: "Blocked", exact: true });
  await expect(blocked.locator(`[data-task="${doing.ref}"] .task-block`)).toHaveText("Blocked: claude asked codex: Refunds: keep v1 or move to v2?");
  await expect(progress.locator(`[data-task="${doing.ref}"]`)).toHaveCount(0);
  await capture("tasks-blocked");
  await api(agentToken("codex"), "POST", messages, { body: "Move to v2", reply_to: toCodex.id, answer: { option: 2 } });
  await expect(progress.locator(`[data-task="${doing.ref}"]`)).toBeVisible();
  await expect(page.getByRole("region", { name: "Blocked", exact: true })).toHaveCount(0);

  // One to alex puts it under Needs you; answering it in the task panel moves it back.
  await api(agentToken("claude"), "POST", messages, { body: "Ship the v2 refunds today?", to: ["@alex"], ask: { options: ["Ship", "Hold"] } });
  const needsYou = page.getByRole("region", { name: "Needs you", exact: true });
  const needsCard = needsYou.locator(`[data-task="${doing.ref}"]`);
  await expect(needsCard).toHaveAttribute("data-needs-you", "true");
  await expect(needsCard.locator(".task-block")).toHaveText("Waiting on you: claude asked you: Ship the v2 refunds today?");
  await capture("tasks-needs-you");
  await needsCard.getByRole("button", { name: `Open task ${doing.ref}`, exact: true }).click();
  const question = page.getByRole("region", { name: `Task ${doing.ref}`, exact: true }).getByRole("region", { name: "Open question" });
  await expect(question).toContainText("Waiting on you");
  await expect(question).toContainText("claude asks you");
  await capture("task-panel-needs-you");
  await question.getByRole("button", { name: "Answer with option 1: Ship", exact: true }).click();
  await expect(progress.locator(`[data-task="${doing.ref}"]`)).toBeVisible();
  await expect(page.getByRole("region", { name: "Needs you", exact: true })).toHaveCount(0);
  await expect(page.getByRole("region", { name: `Task ${doing.ref}`, exact: true }).getByRole("region", { name: "Open question" })).toHaveCount(0);
});

test("the Tasks tab lists tasks by recent activity, and By status groups them again", async ({ page }) => {
  const board = await newBoard("Recent tasks");
  const tasks = `/v1/boards/${board.name}/tasks`;
  const first = await api(ownerKey(), "POST", tasks, { title: "First task, picked up" });
  const second = await api(ownerKey(), "POST", tasks, { title: "Second task, finished" });
  const third = await api(ownerKey(), "POST", tasks, { title: "Third task, untouched" });
  await api(ownerKey(), "POST", `${tasks}/${first.ref}/start`, {});
  await api(ownerKey(), "POST", `${tasks}/${second.ref}/done`, { note: "Done." });
  await openLink(page, JSON.parse(aboard("open", "--board", board.name, "--json")).url);
  await page.getByRole("tab", { name: /^Tasks/ }).click();

  // The default is one list, newest activity first, whatever the state; each row says its state.
  const list = page.getByRole("list", { name: "Tasks, newest activity first" });
  const row = (ref: unknown) => list.locator(`[data-task="${ref}"]`);
  await expect(list.locator("[data-task]")).toHaveText([/Second task, finished/, /First task, picked up/, /Third task, untouched/]);
  await expect(page.getByRole("button", { name: "Recent", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(row(second.ref).locator(".task-state")).toHaveText("Done");
  await expect(row(first.ref).locator(".task-state")).toHaveText("In progress");
  await expect(row(first.ref)).toContainText("alex");
  await expect(row(third.ref).locator(".task-state")).toHaveText("Not picked up");
  await expect(row(third.ref)).toContainText("No owner");

  // A new update moves a task to the top.
  await api(ownerKey(), "PATCH", `${tasks}/${first.ref}`, { stands: "Moving along.", stands_base: 0 });
  await expect(list.locator("[data-task]").first()).toContainText("First task, picked up");

  // By status shows the grouped layout, and the choice survives a reload.
  await page.getByRole("button", { name: "By status", exact: true }).click();
  await expect(list).toHaveCount(0);
  await expect(page.getByRole("region", { name: "In progress", exact: true })).toContainText("First task, picked up");
  await expect(page.getByRole("region", { name: "Not picked up", exact: true })).toContainText("Third task, untouched");
  await page.reload();
  await page.getByRole("tab", { name: /^Tasks/ }).click();
  await expect(page.getByRole("button", { name: "By status", exact: true })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("region", { name: "In progress", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Recent", exact: true }).click();
  await expect(list.locator("[data-task]")).toHaveCount(3);
});

test("messages in a hidden conversation stay unread while the person looks at tasks", async ({ page }) => {
  const board = await newBoard("Hidden task conversation");
  const pat = await person("pat");
  await api(ownerKey(), "POST", `/v1/boards/${board.name}/people`, { handle: "pat" });
  const task = await api(ownerKey(), "POST", `/v1/boards/${board.name}/tasks`, { title: "Check the record" });
  await openLink(page, JSON.parse(aboard("open", "--board", board.name, "--json")).url);
  await page.getByRole("tab", { name: /^Tasks/ }).click();
  await api(pat, "POST", `/v1/boards/${board.name}/messages`, { body: "A new note while you look at tasks.", to: ["all"], about: [task.ref] });
  await expect(page.getByRole("tabpanel").getByText("1 in conversation", { exact: true })).toBeVisible();
  expect(unreadOn(board.name)).toBe(1);
  await expect(page.getByRole("log", { name: "Timeline" })).toBeHidden();
  await page.getByRole("tab", { name: "Conversation", exact: true }).click();
  await expect(page.getByText("A new note while you look at tasks.", { exact: true })).toBeVisible();
  await expect.poll(() => unreadOn(board.name)).toBe(0);
});

test.describe("team admin", () => {
  let previousEnv: typeof env;
  let adminHome: string;
  test.beforeAll(async () => {
    previousEnv = env;
    adminHome = mkdtempSync(join(tmpdir(), "aboard-web-admin-"));
    env = { ...env, HOME: adminHome, XDG_CONFIG_HOME: join(adminHome, ".config"), XDG_DATA_HOME: join(adminHome, ".local", "share"), XDG_STATE_HOME: join(adminHome, ".local", "state"), ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}` };
  });
  test.afterAll(() => {
    try { aboard("down"); } finally { env = previousEnv; rmSync(adminHome, { recursive: true, force: true }); }
  });

test("People shows shared boards and terminal-only server administration", async ({ page }) => {
  const b = await newBoard("People shared room");
  const key = await person("people-check");
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/people`, { handle: "people-check" });
  await api(key, "POST", "/v1/join", { board: b.name, role: "member" });
  const unshared = await api(key, "POST", "/v1/boards", { template: "general", title: "Not a shared room" });
  await api(key, "POST", "/v1/join", { board: unshared.name, role: "member" });
  const hidden = await api(key, "POST", "/v1/boards", { template: "general", title: "Private admin must not discover", visibility: "private" });
  const hiddenSeat = await api(key, "POST", "/v1/join", { board: hidden.name, role: "member" });
  const boardReads: string[] = [];
  page.on("request", (r) => { if (r.url().includes("/v1/boards/")) boardReads.push(r.url()); });
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  await page.getByRole("button", { name: /^You are alex/ }).click();
  await expect(page.getByRole("menuitem", { name: "People", exact: true })).toHaveCount(0);
  await page.getByRole("menuitem", { name: "Settings" }).click();
  await page.getByRole("tab", { name: "People" }).click();
  await expect(page).toHaveURL(/[?&]view=settings&tab=people\b/);
  await expect(page.getByRole("heading", { name: "People", exact: true })).toBeVisible();
  const row = page.getByRole("row").filter({ hasText: "@people-check" });
  await expect(row).toContainText("Member");
  await expect(row).toContainText("People shared room");
  await expect(row.getByRole("cell").nth(2)).toHaveText("Agents on shared boards: 1");
  await expect(row).not.toContainText("Not a shared room");
  await expect(page.locator("body")).not.toContainText(String(hidden.title));
  await expect(page.locator("body")).not.toContainText(String(hidden.name));
  await expect(page.locator("body")).not.toContainText((hiddenSeat.agent as { name: string }).name);
  expect(boardReads.some((url) => url.includes(`/v1/boards/${hidden.name}/`))).toBe(false);
  await expect(page.getByRole("columnheader", { name: "Agents on shared boards" })).toBeVisible();
  await expect(page.getByText("Last active", { exact: true })).toHaveCount(0);
  let writes = 0;
  page.on("request", (r) => { if (/\/v1\/(people|invites)/.test(r.url()) && r.method() !== "GET") writes++; });
  await row.getByRole("button", { name: "Role command" }).click();
  const dialog = page.getByRole("alertdialog");
  await expect(dialog).toContainText("Run this in your terminal");
  await expect(dialog).toContainText(`aboard people role @people-check admin --server ${base()}`);
  await dialog.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Invite command" }).click();
  await expect(page.getByRole("alertdialog")).toContainText(`aboard invite --server ${base()}`);
  await page.getByRole("button", { name: "Close", exact: true }).click();
  expect(writes).toBe(0);
  // Rename yourself, in Settings under Profile: a handle held by someone else is refused in
  // the server's words; a free one updates the page.
  await page.getByRole("tab", { name: "Profile" }).click();
  const profile = page.locator(".profile");
  await profile.getByRole("button", { name: "Rename yourself" }).click();
  await profile.getByLabel("New handle").fill("people-check");
  await profile.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(profile.getByRole("alert")).toContainText(/taken|already/i);
  await profile.getByLabel("New handle").fill("Bad Name");
  await profile.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(profile.getByRole("alert")).toContainText("lowercase letters, digits and hyphens");
  await profile.getByLabel("New handle").fill("alex-renamed");
  await profile.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(profile.locator(".handle")).toHaveText("alex-renamed");
  await expect(page.getByRole("button", { name: /^You are alex-renamed/ })).toBeVisible();
  await profile.getByRole("button", { name: "Rename yourself" }).click();
  await profile.getByLabel("New handle").fill("alex");
  await profile.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are alex$|^You are alex\./ })).toBeVisible();
  await page.getByRole("tab", { name: "People" }).click();
  await captureAdmin(page, "people");
  await page.route(`**/v1/boards/${b.name}/members`, (route) => route.fulfill({ status: 503, json: { error: { code: "server_unreachable", message: "Unavailable", hint: "Try again." } } }));
  await page.reload();
  await expect(page.getByRole("row").filter({ hasText: "@people-check" })).toContainText("Unavailable");
});

test("a server member sees People without admin commands or owner controls", async ({ page }) => {
  const b = await newBoard("Member visibility room");
  const key = await person("people-member");
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/people`, { handle: "people-member" });
  await page.goto(base());
  await page.getByLabel("Access key").fill(key);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are people-member/ })).toBeVisible();
  // People's old address opens Settings at People.
  await page.goto(`${base()}/?view=people`);
  await expect(page.getByRole("tab", { name: "People" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("heading", { name: "People", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: /Invite command|Role command|Remove command/ })).toHaveCount(0);
  await page.goto(`${base()}/?board=${b.name}`);
  await page.getByRole("button", { name: /Member visibility room.*board details/ }).click();
  await expect(page.getByText("Visibility: ", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Change visibility" })).toHaveCount(0);
});

test("board owners confirm visibility and cancel without changing access", async ({ page }) => {
  const b = await newBoard("Visibility control room");
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  await page.goto(`${base()}/?board=${b.name}`);
  await page.getByRole("button", { name: /Visibility control room.*board details/ }).click();
  await page.getByRole("button", { name: "Change visibility" }).click();
  const dialog = page.getByRole("alertdialog");
  await expect(dialog).toContainText("People already on the board keep their access");
  await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
  expect((await api(ownerKey(), "GET", `/v1/boards/${b.name}`)).visibility).toBe("open");
  await page.getByRole("button", { name: "Change visibility" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Make private", exact: true }).click();
  await expect(page.locator(".visibility[data-visibility=private]").first()).toBeVisible();
  expect((await api(ownerKey(), "GET", `/v1/boards/${b.name}`)).visibility).toBe("private");
  await page.getByRole("button", { name: "Change visibility" }).click();
  await expect(page.getByRole("alertdialog")).toContainText("whole history and files");
  await captureAdmin(page, "visibility");
  await page.getByRole("alertdialog").getByRole("button", { name: "Make open", exact: true }).click();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  expect((await api(ownerKey(), "GET", `/v1/boards/${b.name}`)).visibility).toBe("open");
});

async function captureAdmin(page: Page, surface: string) {
  const directory = process.env.ABOARD_ADMIN_SCREENSHOTS;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  for (const theme of ["light", "dark"]) {
    await page.evaluate((value) => { document.documentElement.dataset.theme = value; }, theme);
    for (const [device, width] of [["desktop", 1440], ["mobile", 390]] as const) {
      await page.setViewportSize({ width, height: 900 });
      // Settings redraws for a phone once the page sees the new width.
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
      await page.screenshot({ path: join(directory, `${surface}-${theme}-${device}.png`), fullPage: surface === "people", animations: "disabled" });
    }
  }
  await page.setViewportSize({ width: 1280, height: 720 });
}

test("visibility ignores a preview for the previous access state", async ({ page }) => {
  const b = await newBoard("Held visibility room");
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  await page.goto(`${base()}/?board=${b.name}`);
  await page.getByRole("button", { name: /Held visibility room.*board details/ }).click();
  let held!: Route;
  let entered!: () => void;
  const waiting = new Promise<void>((resolve) => { entered = resolve; });
  await page.route(`**/v1/boards/${b.name}/visibility`, async (route) => { held = route; entered(); });
  await page.getByRole("button", { name: "Change visibility" }).click();
  await waiting;
  await api(ownerKey(), "POST", `/v1/boards/${b.name}/visibility`, { visibility: "private" });
  await expect(page.locator(".visibility[data-visibility=private]").first()).toBeVisible();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  const oldPreview = held;
  const second = new Promise<void>((resolve) => { entered = resolve; });
  await page.getByRole("button", { name: "Change visibility" }).click();
  await second;
  const oldAnswer = page.waitForResponse((r) => r.url().endsWith(`/v1/boards/${b.name}/visibility`));
  await oldPreview.fulfill({ json: { board: b.name, before: "open", after: "private", changed: true, dry_run: true, reveals: null, join_codes_canceled: 5 } });
  await oldAnswer;
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  await expect(page.getByRole("button", { name: "Make open", exact: true })).toBeDisabled();
  await held.fulfill({ json: { board: b.name, before: "private", after: "open", changed: true, dry_run: true, reveals: { messages: 0, files: 0 }, join_codes_canceled: 0 } });
  await expect(page.getByRole("button", { name: "Make open", exact: true })).toBeEnabled();
});

test("My agents records an owner target and receipts for its current seats", async ({ page }) => {
  const b = await newBoard("Owner target room");
  const key = ownerKey();
  const one = await api(key, "POST", "/v1/join", { board: b.name, role: "member", name: "owner-one" });
  const two = await api(key, "POST", "/v1/join", { board: b.name, role: "member", name: "owner-two" });
  await openLink(page, JSON.parse(aboard("open", "--json")).url);
  await page.goto(`${base()}/?board=${b.name}`);
  await page.getByRole("button", { name: "Recipients: everyone. Change", exact: true }).click();
  await page.getByRole("menuitemcheckbox", { name: "My agents", exact: true }).click();
  await page.keyboard.press("Escape");
  await page.getByLabel("Message alex’s agents", { exact: true }).fill("To both my seats");
  const committed = page.waitForResponse((response) => response.request().method() === "POST" && new URL(response.url()).pathname === `/v1/boards/${b.name}/messages`);
  await page.getByRole("button", { name: "Post", exact: true }).click();
  expect((await committed).status()).toBe(201);
  await expect(page.locator("main")).toContainText("alex’s agents");
  const messages = await api(key, "GET", `/v1/boards/${b.name}/messages`);
  const posted = (messages.messages as { to: string[]; seq: number; body: string }[]).find((m) => m.body === "To both my seats");
  expect(posted?.to).toEqual(["owner:alex"]);
  const receipt = await api(key, "GET", `/v1/boards/${b.name}/messages/${posted?.seq}/receipts`);
  const recipients = receipt.recipients as { member: { name: string } }[];
  expect(recipients.map((r) => r.member.name).sort()).toEqual([(one.agent as {name: string}).name, (two.agent as {name: string}).name].sort());
});

});

test.describe("person rename", () => {
  let oldEnv: typeof env;
  let renameHome: string;
  test.beforeAll(async () => {
    oldEnv = env;
    renameHome = mkdtempSync(join(tmpdir(), "aboard-web-rename-"));
    env = { ...env, HOME: renameHome, XDG_CONFIG_HOME: join(renameHome, ".config"), XDG_DATA_HOME: join(renameHome, ".local", "share"), XDG_STATE_HOME: join(renameHome, ".local", "state"), ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}` };
  });
  test.afterAll(() => {
    try { aboard("down"); } finally { env = oldEnv; rmSync(renameHome, { recursive: true, force: true }); }
  });
  test("rename updates a loaded historical author and current account", async ({ page }) => {
    const b = await newBoard("Rename history");
    const key = ownerKey();
    const peer = await person("rename-peer");
    await api(key, "POST", `/v1/boards/${b.name}/people`, { handle: "rename-peer" });
    await api(peer, "POST", `/v1/boards/${b.name}/messages`, { body: "Original @rename-peer mention stays", to: ["all"] });
    await openLink(page, JSON.parse(aboard("open", "--board", b.name, "--json")).url);
    await expect(page.getByText("Original @rename-peer mention stays", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "You are alex. Account and settings" })).toBeVisible();
    await expect(page.locator(".timeline").getByText("rename-peer", { exact: true }).first()).toBeVisible();
    await api(peer, "POST", "/v1/people/rename-peer/rename", { handle: "rename-sam" });
    await expect(page.locator(".timeline").getByText("rename-sam", { exact: true }).first()).toBeVisible();
    await api(key, "POST", "/v1/people/alex/rename", { handle: "leo" });
    await expect(page.getByRole("button", { name: "You are leo. Account and settings" })).toBeVisible();
    await expect(page.getByText("Original @rename-peer mention stays", { exact: true })).toBeVisible();
    const timeline = page.locator(".timeline");
    await expect(timeline.getByText("rename-sam", { exact: true }).first()).toBeVisible();
  });
});

async function useOverlay(page: Page) {
  // Optionally exercise the exact localized overlay produced by pulsar/build-ui.sh.
  const locale = process.env.ABOARD_TEST_LOCALE;
  if (locale === "ru" || locale === "en") {
    const bundle = readFileSync(join(repo, "pulsar", "dist", `${locale}.js`));
    await page.route("**/_next/static/chunks/*.js", async (route) => {
      const response = await route.fetch();
      if ((await response.text()).includes("agent-new-name")) await route.fulfill({ response, body: bundle });
      else await route.fulfill({ response });
    });
    await page.context().addCookies([{ name: "aboard_lang", value: locale, url: page.url() }]);
    await page.reload();
  }
  return locale;
}

test("agent reconnect guidance stays with the owner and never changes the seat", async ({ page, context }) => {
  const { name: board } = await newBoard("Reconnect guidance");
  const owner = ownerKey();
  const peer = await person("reconnect-peer");
  await api(owner, "POST", `/v1/boards/${board}/people`, { handle: "reconnect-peer" });
  for (const [key, name, harness] of [
    [owner, "own-codex", "codex"],
    [owner, "own-dsh", "dsh"],
    [peer, "peer-codex", "codex"],
  ]) {
    const joined = await api(key, "POST", "/v1/join", { board, role: "member", name, harness });
    if (harness === "dsh") {
      await api(joined.token as string, "PUT", "/v1/me/location", { harness, session_id: "dsh:original", folder: "/synthetic/profile" });
    }
  }
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: base() });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const ru = await useOverlay(page) === "ru";
  const label = ru ? "Переподключить агента" : "Reconnect agent";
  const dialog = page.getByRole("alertdialog", { name: label });
  const panels = page.getByRole("complementary", { name: "Reconnect guidance" });
  const mutations: string[] = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/v1/") && request.method() !== "GET") {
      mutations.push(request.method() + " " + new URL(request.url()).pathname);
    }
  });
  const show = async (agent: string) => {
    const row = panels.locator(`[data-agent="${agent}"]`);
    await row.locator(".agent-row").click();
    await expect(row.locator(".agent-row")).toHaveAttribute("aria-expanded", "true");
    return row.getByRole("button", { name: label, exact: true });
  };

  await (await show("own-codex")).click();
  await expect(dialog).toContainText(ru ? "на том же устройстве" : "on the same device");
  await expect(dialog).toContainText(ru ? "локальную привязку" : "local binding");
  await expect(dialog).toContainText("aboard status");
  await expect(dialog).toContainText(ru ? "не повторяйте join" : "do not repeat join");
  const command = `aboard resume own-codex --server "${base()}" --board ${board}`;
  await expect(dialog.locator("code")).toHaveText(command);
  await dialog.getByRole("button", { name: ru ? "Скопировать команду" : "Copy command", exact: true }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(command);
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);

  const dsh = panels.locator('[data-agent="own-dsh"]');
  const dshReconnect = await show("own-dsh");
  await expect(dsh.locator(".loc-harness")).toHaveText("dsh");
  await expect(dsh.getByRole("button", { name: /^Pick it up/ })).toHaveCount(0);
  await dshReconnect.click();
  await expect(dialog).toContainText(ru ? "в той же панели DSH" : "in the original DSH panel");
  await expect(dialog.locator("code")).toHaveCount(0);
  await page.keyboard.press("Escape");

  await expect(await show("peer-codex")).toHaveCount(0);
  expect(mutations).toEqual([]);
});

test("an owner renames a live agent on one board and the session stays usable", async ({ page }) => {
  const pair = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Rename check", "--json"));
  aboard("join", pair.join.line);
  const b = pair.board;
  const roster = await api(ownerKey(), "GET", `/v1/boards/${b.name}/members`) as { members: { name: string; id: string }[] };
  const writer = roster.members.find((m) => m.name === "writer")!;
  const description = "Reviews <b>drafts</b> & suggests fixes";
  const publish = (name: string, author: string, memberId: string) => {
    const file = join(home, name + ".json");
    writeFileSync(file, JSON.stringify({ schema: "aboard.agent.v1", owner: "alex", agent: name, board: b.name, memberId, description }));
    aboard("file", "put", file, "--name", `agent-profiles/${name}.json`, "--board", b.name, "--as", author);
  };
  publish("writer", "writer", writer.id);
  publish("reviewer", "writer", roster.members.find((m) => m.name === "reviewer")!.id);
  const open = JSON.parse(aboard("open", "--board", b.name, "--json"));
  await openLink(page, open.url);
  const locale = await useOverlay(page);
  const rename = locale === "ru" ? "Переименовать агента" : "Rename agent";
  const save = locale === "ru" ? "Сохранить имя" : "Save name";
  const panel = page.getByRole("complementary", { name: "Rename check" });
  const row = panel.locator('[data-agent="writer"]');
  await row.locator(".agent-row").click();
  await expect(row.getByText(description, { exact: true })).toBeVisible();
  await row.getByRole("button", { name: rename }).click();
  const dialog = page.getByRole("alertdialog");
  const input = dialog.getByRole("textbox");
  await input.fill("bad--name");
  await expect(dialog.getByRole("button", { name: save })).toBeDisabled();
  await input.fill("blue");
  await dialog.getByRole("button", { name: save }).click();
  await expect(dialog).toHaveCount(0);
  await expect(panel.locator('[data-agent="blue"]')).toBeVisible();
  await expect(row).toHaveCount(0);
  await expect(page.locator(".board-event", { hasText: "@writer → @blue" })).toBeVisible();
  const blue = panel.locator('[data-agent="blue"]');
  if (!(await blue.getByRole("dialog").isVisible())) await blue.locator(".agent-row").click();
  await expect(blue.getByText(description, { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  const reviewer = panel.locator('[data-agent="reviewer"]');
  await reviewer.locator(".agent-row").click();
  await expect(reviewer.getByRole("dialog")).toBeVisible();
  await expect(reviewer.getByText(description, { exact: true })).toHaveCount(0);
  const status = JSON.parse(aboard("status", "--as", "writer", "--board", b.name, "--json"));
  expect(status.agent).toBe("blue");
  aboard("say", "--as", "blue", "--board", b.name, "My new name");
  await expect(page.getByText("My new name", { exact: true }).first()).toBeVisible();
});

test("web chat removes text in both tabs and preserves the message row", async ({ page }) => {
  const b = await newBoard("Message deletion");
  await openLink(page, JSON.parse(aboard("open", "--board", b.name, "--json")).url);
  const ru = await useOverlay(page) === "ru";
  const action = ru ? "Удалить сообщение" : "Delete message";
  const deleted = ru ? "Сообщение удалено" : "Message deleted";
  const msg = await api(ownerKey(), "POST", `/v1/boards/${b.name}/messages`, { body: "Wrong conversation" });
  const row = page.locator(".message", { hasText: "Wrong conversation" });
  await expect(row).toBeVisible();
  const second = await page.context().newPage();
  await second.goto(page.url());
  await useOverlay(second);
  await expect(second.getByText("Wrong conversation", { exact: true })).toBeVisible();
  await row.hover();
  await row.getByRole("button", { name: action }).click();
  const dialog = page.getByRole("alertdialog");
  await dialog.getByRole("button", { name: ru ? "Отмена" : "Cancel" }).click();
  await expect(row).toBeVisible();
  await row.hover();
  await row.getByRole("button", { name: action }).click();
  const written = page.waitForResponse((response) => response.request().method() === "DELETE" && response.url().endsWith("/messages/" + msg.id));
  await dialog.getByRole("button", { name: ru ? "Удалить" : "Delete", exact: true }).click();
  const response = await written;
  expect(response.status()).toBe(200);
  expect(await response.json()).toMatchObject({ id: msg.id, deleted: true });
  await expect(dialog).toHaveCount(0);
  for (const tab of [page, second]) {
    const marker = tab.locator(".message", { hasText: deleted });
    await expect(marker, tab === page ? "sender" : "other tab").toContainText(ru ? "Вы" : "You");
    await expect(marker.getByRole("button", { name: /Reply|React|Delete/ })).toHaveCount(0);
    await expect(tab.getByText("Wrong conversation", { exact: true })).toHaveCount(0);
  }
  await second.reload();
  await expect(second.getByText(deleted, { exact: true })).toBeVisible();
  expect((await api(ownerKey(), "GET", `/v1/boards/${b.name}/messages`)).messages).toMatchObject([{ id: msg.id, deleted: true }]);
});

test("web chat tab indicates unread and waiting for a reply without counting twice", async ({ page }) => {
  const b = await newBoard("Tab activity");
  const key = await person("tab-reader");
  const path = `/v1/boards/${b.name}`;
  await api(ownerKey(), "POST", path + "/people", { handle: "tab-reader" });
  await page.goto(base() + "/");
  await page.getByLabel("Access key").fill(key);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are tab-reader/ })).toBeVisible();
  await page.goto(base() + "/?inbox");
  const badge = page.locator("head link[rel=icon][data-attention]");
  const post = (body: string, expects_reply = false) => api(ownerKey(), "POST", path + "/messages", { to: ["@tab-reader"], body, expects_reply });
  const first = await post("One");
  await expect(page).toHaveTitle("(1) aboard");
  await expect(badge).toHaveAttribute("data-attention", "unread");
  await api(key, "POST", path + "/ack", { up_to: first.seq });
  await expect(page).toHaveTitle("aboard");
  await expect(badge).toHaveCount(0);
  const next = await post("Two", true);
  await expect(badge).toHaveAttribute("data-attention", "waiting");
  await expect(page).toHaveTitle("(1) aboard");
  await api(key, "POST", path + "/ack", { up_to: next.seq });
  await api(key, "POST", path + "/messages", { reply_to: next.id, body: "Done" });
  await expect(page).toHaveTitle("aboard");
  await expect(badge).toHaveCount(0);
});

test("withdrawing an ask clears exactly one pending action without a person posting", async ({ page }) => {
  // Start with no pending actions on other boards, so the global count is exact.
  const prior = env;
  const dir = mkdtempSync(join(tmpdir(), "aboard-web-withdraw-"));
  env = { ...env, HOME: dir, XDG_CONFIG_HOME: join(dir, ".config"), XDG_DATA_HOME: join(dir, ".local/share"), XDG_STATE_HOME: join(dir, ".local/state"), ABOARD_LOCAL_ADDR: `127.0.0.1:${await freePort()}` };
  try {
    const b = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--json")).board;
    aboard("pair", "general", "--board", "news", "--name", "editor", "--new");
    aboard("say", "--board", "news", "--as", "editor", "--to", "@alex", "One unrelated unread message");
    await openLink(page, JSON.parse(aboard("open", "--board", b.name, "--json")).url);
    const ru = await useOverlay(page) === "ru";
    const news = page.locator('a[href="/?board=news"]');
    const inbox = await page.context().newPage();
    await inbox.goto(base() + "/?inbox");
    await useOverlay(inbox);
    const ask = (...args: string[]) => JSON.parse(aboard("ask", "--board", b.name, "--as", "writer", "--json", ...args)).message;
    const first = ask("Which cover?", "Blue", "Green");
    const second = ask("Which title?");
    const row = page.locator(`.message[data-id="${first.id}"]`);
    const other = page.locator(`.message[data-id="${second.id}"]`);
    const waiting = page.locator('head link[data-attention="waiting"]');
    const counts = async (n: number) => {
      for (const badge of [page.locator(".inbox-count"), page.locator(".needs-reply-count [aria-hidden]")]) {
        if (n) await expect(badge).toHaveText(String(n));
        else await expect(badge).toHaveCount(0);
      }
      await expect(waiting).toHaveCount(n ? 1 : 0);
      await expect(inbox.locator("[data-ask]")).toHaveCount(n);
      await expect(inbox.locator('head link[data-attention="waiting"]')).toHaveCount(n ? 1 : 0);
      await expect(news.locator(".unread-count [aria-hidden]")).toHaveText("1");
      if (n) await expect(page).toHaveTitle(`(${n}) aboard`);
      else await expect(page.locator('head link[data-attention="unread"]')).toHaveCount(1);
    };
    await counts(2);
    await expect(row.locator("div.bg-attention")).toBeVisible();
    await row.locator("div.bg-attention button").click();
    const draft = page.locator(".composer textarea");
    await draft.fill("Unsent draft");
    const reason = "Decision received in the terminal";
    ask("--withdraw", String(first.seq), reason);
    const closed = async (target: Locator, id: string, why: string) => {
      await expect(target.getByText(ru ? "Отозвано" : "Withdrawn", { exact: true })).toBeVisible();
      await expect(target.locator("div.bg-attention, .answered, .reply-button, .ask-answers button")).toHaveCount(0);
      await expect(target).not.toContainText(ru ? "Ждёт ответа" : "Asks for a reply");
      const thread = page.locator(`[data-thread="${id}"]`);
      const toggle = thread.locator(".thread-toggle");
      await expect(toggle).toBeVisible();
      if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
      await expect(thread).toContainText(why);
      await expect(thread.locator(".thread-reply")).toHaveCount(0);
    };
    await counts(1);
    await closed(row, first.id, reason);
    await expect(other.locator("div.bg-attention")).toBeVisible();
    await expect(draft).toHaveValue("Unsent draft");
    await expect(page.locator(".composer button[type=submit]")).toBeDisabled();
    await page.reload();
    await closed(row, first.id, reason);
    await counts(1);
    ask("--withdraw", String(second.seq), "No longer needed");
    await counts(0);
    await expect(page.locator(".message div.bg-attention, .now button.bg-attention")).toHaveCount(0);
    await page.reload();
    await closed(row, first.id, reason);
    // The second withdrawal reason is an unread thread reply until opened.
    await closed(other, second.id, "No longer needed");
    // Open threads can exceed the remaining height of the timeline.
    // Present all four rows instead of relying on the initial scroll position.
    const messages = page.locator(".message[data-seq]");
    await expect(messages).toHaveCount(4);
    for (const message of await messages.all()) {
      await message.scrollIntoViewIfNeeded();
      await frames(page);
    }
    await counts(0);
    await expect(page.locator(".message div.bg-attention, .now button.bg-attention")).toHaveCount(0);
    await expect(page).toHaveTitle("(1) aboard");
    await news.click();
    await expect(page.getByText("One unrelated unread message", { exact: true })).toBeVisible();
    await expect(page).toHaveTitle("aboard");
    await expect(page.locator("head link[data-attention]")).toHaveCount(0);
  } finally {
    try { aboard("down"); } finally { env = prior; rmSync(dir, { recursive: true, force: true }); }
  }
});

test("a slow mobile connection shows the board mark before any JavaScript arrives", async ({ page }) => {
  aboard("up");
  await page.setViewportSize({ width: 390, height: 844 });
  let release!: () => void;
  const gate = new Promise<void>((ok) => { release = ok; });
  await page.route("**/_next/static/chunks/*.js", async (route) => {
    await gate;
    await route.continue();
  });
  const splash = page.locator("[data-startup]");
  try {
    await page.goto(base(), { waitUntil: "commit" });
    await expect(splash).toBeVisible();
    await expect(splash).toHaveText("aboard");
    await expect(splash.locator("svg")).toBeVisible();
  } finally {
    release();
  }
  await expect(splash).toHaveCount(0);
  await expect(page.locator("input[name=key]")).toBeVisible();
});

test("mobile shows a recipient and offers to clear only the current board across a reading gap", async ({ page }) => {
  const { board: { name: board } } = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Mobile receipts", "--json"));
  const other = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Other mobile board", "--json")).board.name;
  aboard("say", "--as", "writer", "--board", other, "On another board");
  const otherUnread = unreadOn(other);
  expect(otherUnread).toBeGreaterThan(0);
  for (let i = 1; i <= 39; i++) {
    aboard("say", "--as", "writer", "--board", board, "--to", "@alex", "Update " + i + " from the afternoon discussion.");
  }
  await page.setViewportSize({ width: 390, height: 844 });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const last = page.locator(".message", { hasText: "Update 39 " });
  await expect(last.locator(".receipt-mark")).toHaveText("@alex · Unread");
  const mark = page.getByRole("button", { name: "Mark all as read", exact: true });
  await expect(mark).toBeVisible();
  await expect(page.getByRole("button", { name: "First unread", exact: true })).toContainText("39");
  expect(unreadOn(board)).toBe(39);
  await mark.click();
  await expect(mark).toHaveCount(0);
  await expect(last.locator(".receipt-mark")).toHaveText("@alex · Read");
  await expect.poll(() => unreadOn(board)).toBe(0);
  expect(unreadOn(other)).toBe(otherUnread);
});

test("scrolling through 48 unread messages mixed with own posts crosses the newest page", async ({ page }) => {
  aboard("up");
  const board = (await newBoard("Long discussion")).name;
  const me = ownerKey();
  const pat = await person("pat");
  await api(me, "POST", `/v1/boards/${board}/people`, { handle: "pat" });
  for (let i = 1; i <= 48; i++) {
    await api(pat, "POST", `/v1/boards/${board}/messages`, { body: `Update ${i} in the long discussion`, to: ["all"] });
    if (i % 4 === 0) await api(me, "POST", `/v1/boards/${board}/messages`, { body: "My own post " + i, to: ["all"] });
  }
  expect(unreadOn(board)).toBe(48);
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const rows = page.locator(".message[data-seq]");
  await expect(page.getByText("My own post 48")).toBeInViewport();
  expect(unreadOn(board)).toBe(48);
  // A person who scrolls back should not have to guess that an earlier page is missing.
  await page.locator(".timeline").evaluate((el) => { el.scrollTop = 0; });
  await expect(rows).toHaveCount(60);
  for (let i = 0; i < 60; i++) await rows.nth(i).scrollIntoViewIfNeeded();
  await expect.poll(() => unreadOn(board)).toBe(0);
  await expect(page.locator("nav [aria-current=page] .unread-count")).toHaveCount(0);
});

test("first unread on a phone jumps across pages without reading the whole gap", async ({ page }) => {
  aboard("up");
  const { name: board } = await newBoard("Long mobile discussion");
  const me = ownerKey();
  const pat = await person("pat");
  const path = `/v1/boards/${board}`;
  await api(me, "POST", path + "/people", { handle: "pat" });
  for (let i = 1; i <= 40; i++) await api(me, "POST", path + "/messages", { body: "Old note " + i, to: ["all"] });
  aboard("read", "--mark-read", "--board", board);
  for (let i = 1; i <= 60; i++) {
    await api(pat, "POST", path + "/messages", { body: `Mobile update ${i} in a longer discussion`, to: ["@alex"] });
  }
  await page.setViewportSize({ width: 393, height: 806 });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const jump = page.getByRole("button", { name: "First unread", exact: true });
  await expect(jump).toContainText("60");
  await jump.click();
  await expect(page.getByText("Mobile update 1 in a longer discussion")).toBeInViewport();
  await expect.poll(() => unreadOn(board)).toBeLessThan(60);
  expect(unreadOn(board)).toBeGreaterThan(0);
});

test("first unread reveals the collapsed reply holding the count without acknowledging hidden replies", async ({ page }) => {
  // At this height the first reply is outside the viewport when pinned to the bottom.
  await page.setViewportSize({ width: 1280, height: 720 });
  const { board: { name: board } } = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Hidden replies", "--json"));
  const say = (...args: string[]) => JSON.parse(aboard("say", "--as", "writer", "--board", board, ...args, "--json")).message;
  const first = say("First thread");
  const second = say("Second thread");
  aboard("read", "--mark-read", "--board", board);
  say("--reply", first.id, "--to", "all", "Hidden reply one");
  say("--reply", second.id, "--to", "all", "Hidden reply two");
  say("Later update");
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  await expect(page.getByText("Later update")).toBeInViewport();
  expect(unreadOn(board)).toBe(3);
  const jump = page.getByRole("button", { name: "First unread", exact: true });
  await jump.click({ timeout: 5000 });
  await expect(page.getByText("Hidden reply one", { exact: true })).toBeInViewport();
  await expect(page.getByText("Hidden reply two", { exact: true })).toHaveCount(0);
  await expect.poll(() => unreadOn(board)).toBe(2);
  await jump.click();
  await expect(page.getByText("Hidden reply two", { exact: true })).toBeInViewport();
  await expect.poll(() => unreadOn(board)).toBe(0);
});

test("reading elsewhere unblocks later visible messages in an already open tab", async ({ page }) => {
  const { board: { name: board } } = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Two devices", "--json"));
  const say = (...args: string[]) => JSON.parse(aboard("say", "--as", "writer", "--board", board, ...args, "--json")).message;
  const root = say("Root visible on both devices");
  say("--reply", root.id, "--to", "all", "Read on another device");
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  await expect.poll(() => unreadOn(board)).toBe(1);
  aboard("read", "--mark-read", "--board", board);
  await expect(page.locator("nav [aria-current=page] .unread-count")).toHaveCount(0);
  say("A message visible here");
  await expect(page.getByText("A message visible here")).toBeInViewport();
  await expect.poll(() => unreadOn(board)).toBe(0);
});

test("push opens an older folded reply and reads only that row across tabs", async ({ page }) => {
  const { board: { name: board } } = JSON.parse(aboard("pair", "writer-reviewer", "--new", "--title", "Push target", "--json"));
  const say = (...args: string[]) => JSON.parse(aboard("say", "--as", "writer", "--board", board, ...args, "--json")).message;
  const root = say("Archived discussion");
  const reply = say("--reply", root.id, "--to", "@alex", "Exact push target");
  const token = agentToken("writer", board);
  for (let i = 0; i < 53; i++) await api(token, "POST", `/v1/boards/${board}/messages`, { body: "Another message " + i, to: ["all"] });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const badge = page.locator("nav [aria-current=page] .unread-count [aria-hidden]");
  await expect(badge).toHaveText("55");
  const app = await page.context().newPage();
  await app.setViewportSize({ width: 390, height: 844 });
  const href = `${base()}/?board=${board}&message=${reply.id}&seq=${reply.seq}`;
  await app.goto(href);
  await expect(app.getByText("Exact push target", { exact: true })).toBeVisible();
  expect(unreadOn(board)).toBe(55);
  await app.goto(href + "&from=push");
  const target = app.locator(`[data-id="${reply.id}"]`);
  await expect(target).toBeInViewport();
  await expect(badge).toHaveText("54");
  await expect(target.locator(".receipt-mark")).toHaveText("@alex · Read");
  await app.reload();
  await expect(target).toBeInViewport();
  expect(unreadOn(board)).toBe(54);
  await app.close();
});

test("dismiss my group question after a colleague answers without affecting other reminders", async ({ page }) => {
  const b = await newBoard("Question check");
  const path = "/v1/boards/" + b.name;
  const author = ownerKey();
  const me = await person("reader-one");
  const peer = await person("reader-two");
  for (const handle of ["reader-one", "reader-two"]) await api(author, "POST", path + "/people", { handle });
  const ask = (body: string) => api(author, "POST", path + "/messages", {
    body, expects_reply: true, to: ["@reader-one", "@reader-two"],
  });
  const first = await ask("Who has reviewed this?");
  await api(peer, "POST", path + "/messages", { body: "Already reviewed.", reply_to: first.id });
  const next = await ask("Can someone send the notes?");
  await api(me, "POST", path + "/ack", { up_to: next.seq });
  await page.goto(base() + "/");
  await page.getByLabel("Access key").fill(me);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are reader-one/ })).toBeVisible();
  await page.goto(base() + "/?board=" + b.name);
  const ru = await useOverlay(page) === "ru";
  const label = ru ? "Снять у меня" : "Dismiss for me";
  const row = page.locator(`.message[data-id="${first.id}"]`);
  const second = page.locator(`.message[data-id="${next.id}"]`);
  const count = async (n: number) => {
    await expect(page).toHaveTitle(n ? `(${n}) aboard` : "aboard");
    for (const icon of [page.locator(".inbox-count"), page.locator(".needs-reply-count [aria-hidden]")]) {
      if (n) await expect(icon).toHaveText(String(n));
      else await expect(icon).toHaveCount(0);
    }
  };
  await count(2);
  await expect(page.locator(".now")).toContainText(ru ? "2 вопроса без вашего ответа" : "2 questions waiting for your reply");
  await expect(row).toContainText(ru ? "reader-two · есть ответ" : "reader-two replied");
  await row.getByRole("button", { name: label }).click();
  await count(1);
  await expect(row.locator(".bg-attention")).toHaveCount(0);
  await expect(page.locator(".now")).toContainText(ru ? "alex ждёт вашего ответа" : "alex asked you a question");
  await page.setViewportSize({ width: 320, height: 720 });
  await expect(second.getByRole("button", { name: label })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  await second.getByRole("button", { name: label }).click();
  await expect(second.locator(".bg-attention")).toHaveCount(0);
  await expect(second).not.toContainText(ru ? "Ждёт ответа" : "Asks for a reply");
  await expect(second.locator(".reply-button")).toHaveCount(1);
  await expect(row.locator(".answered")).toContainText("reader-two");
  await expect(page).toHaveTitle("aboard");
  await page.setViewportSize({ width: 1280, height: 720 });
  await count(0);
  await expect(page.locator(".now")).not.toContainText(ru ? "ждёт вашего ответа" : "asked you a question");
  expect((await api(peer, "GET", path)).needs_reply).toBe(1);
});

test("dismissing an older request inside a folded thread refreshes a second tab", async ({ page, context }) => {
  const b = await newBoard("Older request");
  const path = "/v1/boards/" + b.name;
  const author = ownerKey();
  const me = await person("reader-old");
  await api(author, "POST", path + "/people", { handle: "reader-old" });
  const post = (body: string, extra = {}) => api(author, "POST", path + "/messages", { to: ["@reader-old"], body, ...extra });
  const root = await post("Original discussion");
  const question = await post("Have we covered this?", { reply_to: root.id, expects_reply: true });
  for (let i = 0; i < 51; i++) await post("Later note " + i);
  await page.goto(base() + "/");
  await page.getByLabel("Access key").fill(me);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: /^You are reader-old/ })).toBeVisible();
  const second = await context.newPage();
  const link = `${base()}/?board=${b.name}&message=${question.id}&seq=${question.seq}`;
  for (const p of [page, second]) {
    await p.goto(link);
    await expect(p.getByText("Have we covered this?", { exact: true })).toBeVisible();
    await expect(p.getByRole("button", { name: "Dismiss for me" })).toBeVisible();
  }
  const thread = page.locator(`[data-thread="${root.id}"]`);
  await thread.locator(".thread-toggle").click();
  await expect(thread).toContainText("is waiting for your reply in this thread");
  await thread.getByRole("button", { name: "Dismiss for me" }).click();
  for (const p of [page, second]) {
    await expect(p.getByRole("button", { name: "Dismiss for me" })).toHaveCount(0);
    await expect(p.locator(".now")).not.toContainText("asked you a question");
    await expect(p.locator(".needs-reply-count")).toHaveCount(0);
  }
});

test("channel publisher is selected by seat and the owner can disable the channel", async ({ page }) => {
  const { name: board } = await newBoard("Publisher selection");
  const owner = ownerKey();
  const path = `/v1/boards/${board}`;
  const joined = await api(owner, "POST", "/v1/join", { board, role: "member", name: "editor" });
  await openLink(page, JSON.parse(aboard("open", "--board", board, "--json")).url);
  const ru = await useOverlay(page) === "ru";
  const config = page.getByRole("button", { name: ru ? "Настройки канала" : "Channel settings", exact: true });
  const modal = page.getByRole("alertdialog");
  const save = modal.getByRole("button", { name: ru ? "Применить" : "Apply", exact: true });
  await config.click();
  await modal.getByRole("checkbox").check();
  await modal.getByRole("combobox").selectOption({ label: "@editor" });
  await modal.getByRole("button", { name: ru ? "Отмена" : "Cancel", exact: true }).click();
  expect((await api(owner, "GET", path)).channel).toBeUndefined();
  await config.click();
  await modal.getByRole("checkbox").check();
  await modal.getByRole("combobox").selectOption({ label: "@editor" });
  await save.click();
  await expect(page.getByTestId("channel-publisher")).toContainText("@editor");
  expect(joined.agent).toMatchObject({ id: expect.any(String) });
  expect((await api(owner, "GET", path)).channel).toEqual({ publisher_id: (joined.agent as { id: string }).id });
  await config.click();
  await modal.getByRole("combobox").selectOption("");
  await save.click();
  await expect(page.getByTestId("channel-publisher")).toContainText(ru ? "Агенты могут только читать." : "read-only");
  expect((await api(owner, "GET", path)).channel).toEqual({});
  await config.click();
  await modal.getByRole("checkbox").uncheck();
  await save.click();
  await expect(page.getByTestId("channel-publisher")).toHaveCount(0);
  expect((await api(owner, "GET", path)).channel).toBeUndefined();
});

test("an explicit mobile reply reads its parent without acknowledging the gap above", async ({ page }) => {
  const { name: room } = await newBoard("Reply after a gap");
  const owner = ownerKey();
  const pat = await person("pat");
  const path = `/v1/boards/${room}`;
  await api(owner, "POST", path + "/people", { handle: "pat" });
  const a = await api(pat, "POST", path + "/messages", { body: "Skipped first message", to: ["@alex"] });
  for (let i = 0; i < 16; ++i) {
    await api(owner, "POST", path + "/messages", { body: "My own update " + i, to: ["all"] });
  }
  const b = await api(pat, "POST", path + "/messages", { body: "Answer here", to: ["@alex"], expects_reply: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await openLink(page, JSON.parse(aboard("open", "--board", room, "--json")).url);
  const target = page.locator(`[data-id="${b.id}"]`);
  await expect(target).toBeInViewport();
  await expect(page.locator(`[data-id="${a.id}"]`)).not.toBeInViewport();
  await target.getByRole("button", { name: "Reply", exact: true }).click();
  await page.getByRole("combobox", { name: "Message pat" }).fill("Done");
  const posted = page.waitForRequest((req) => req.method() === "POST" && new URL(req.url()).pathname === path + "/messages");
  await page.getByRole("button", { name: "Post", exact: true }).click();
  expect((await posted).postDataJSON()).toMatchObject({ reply_to: b.id, read_reply_to: true });
  const receipt = async (seq: unknown) => {
    const result = await api(pat, "GET", path + "/messages/" + seq + "/receipts");
    return (result.recipients as { state: string }[])[0].state;
  };
  await expect.poll(() => receipt(b.seq)).toBe("read");
  await page.reload();
  await expect(page.getByRole("button", { name: "First unread", exact: true })).toContainText("1");
  expect(await receipt(a.seq)).toBe("pending");
  expect((await api(owner, "GET", path)).unread).toBe(1);
});
