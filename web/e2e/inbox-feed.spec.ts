import { expect, test } from "@playwright/test";
import { signOut, start } from "../app/api";
import { watchInbox } from "../app/inbox-feed";

const flush = () => new Promise<void>((done) => setImmediate(done));
const room = { id: "board", name: "private", on_board: true, head_seq: 10 };
const ask = { board: room.name, id: "a", ask: { state: "open" }, body: "private question" };
const reply = { board: room.name, id: "r", body: "private request" };

function fixture(denied?: "members" | "tasks", earlierFailure = false) {
  const original = globalThis.fetch;
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  let streams = 0;
  let rooms = [room];
  let hold = false;
  const held: ((status: number) => void)[] = [];
  const visible = { asks: [] as string[], replies: [] as string[], sent: "", boards: [] as string[] };
  globalThis.fetch = async (input) => {
    const path = new URL(String(input), "https://example.test").pathname;
    if (denied && earlierFailure && path.startsWith("/v1/boards/private/")) {
      if (!path.endsWith(denied)) return Response.json({}, { status: 503 });
      await flush();
    }
    if (denied && path === "/v1/boards/private/" + denied) {
      rooms = [];
      return Response.json({ error: { code: "board_not_found" } }, { status: 404 });
    }
    switch (path) {
      case "/v1/stream":
        streams++;
        return new Response(new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } }));
      case "/v1/me": return Response.json({ id: "p1", name: "alex" });
      case "/v1/boards": return Response.json({ boards: rooms });
      case "/v1/boards/private/members": return Response.json({ members: [] });
      case "/v1/boards/private/tasks": return Response.json({ tasks: [] });
      case "/v1/asks":
      case "/v1/me/replies-waiting": {
        const data = path === "/v1/asks" ? { asks: [ask] } : { messages: [reply] };
        if (!hold) return Response.json(data);
        return new Promise<Response>((resolve) => held.push((status) => resolve(Response.json(data, { status }))));
      }
      default: throw new Error(path);
    }
  };
  const nothing = () => {};
  const inbox = watchInbox({
    setBoards: (rows) => { visible.boards = rows.filter((b) => b.on_board).map((b) => b.name); },
    setAsks: (rows) => { visible.asks = rows.map((m) => m.body); },
    setReplies: (rows) => { visible.replies = rows.messages.map((m) => m.body); },
    clearMessages() { visible.asks = []; visible.replies = []; visible.sent = ""; },
    setMore: nothing, setReplied: nothing, setRepliesFailed: nothing, setFacts: nothing,
    setUnavailable: nothing, setMe: nothing, setError: nothing, refreshOnboarding: nothing,
  });
  return {
    visible, held,
    async revoke(reconnect: boolean) {
      await flush();
      visible.sent = "private answer";
      expect(visible).toEqual({ asks: [ask.body], replies: [reply.body], sent: "private answer", boards: ["private"] });
      hold = true;
      inbox.refresh();
      await flush();
      // Both aggregate reads captured before the revocation are still outstanding.
      expect(held).toHaveLength(2);
      rooms = [];
      if (reconnect) {
        stream.close();
        await expect.poll(() => streams).toBe(2);
      } else inbox.refresh();
      await flush();
    },
    close() { inbox.stop(); stream.close(); globalThis.fetch = original; },
  };
}

for (const reconnect of [true, false]) {
  test(`Inbox drops revoked private content on ${reconnect ? "reconnect" : "a changed board list"} before held reads finish`, async () => {
    const f = fixture();
    try {
      await f.revoke(reconnect);
      const cleared = { asks: [], replies: [], sent: "", boards: [] };
      expect(f.visible).toEqual(cleared);
      expect(f.held).toHaveLength(4);
      for (const resolve of f.held.slice(0, 2)) resolve(200);
      await flush();
      expect(f.visible).toEqual(cleared);
      expect(f.held).toHaveLength(4);
      for (const resolve of f.held.slice(2)) resolve(503);
      await flush();
      expect(f.visible).toEqual(cleared);
    } finally { f.close(); }
  });
}

// Hold individual reads and record every publication, including transient ones.
function accessFixture(initialCount?: number) {
  let cleared = 0;
  const fetch = globalThis.fetch;
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  let reloads = 0;
  Object.defineProperty(globalThis, "window", {
    configurable: true, value: { location: { hash: "", search: "", reload: () => { reloads++; } } },
  });
  const held = new Map<string, ((data: unknown) => void)[]>();
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  const names: string[] = [];
  const published: string[] = [];
  const details: (AbortSignal | null | undefined)[] = [];
  let reader: ReturnType<typeof watchInbox>;
  globalThis.fetch = async (input, init) => {
    const path = new URL(String(input), "https://example.test").pathname;
    if (path === "/v1/me/browser-session") return Response.json({ person: { id: "p1" } });
    if (path === "/v1/stream") return new Response(new ReadableStream<Uint8Array>({ start(controller) { streams.push(controller); } }), {
      headers: initialCount === undefined ? undefined : { "X-Aboard-Initial-Heads": String(initialCount) },
    });
    if (path.endsWith("/members") || path.endsWith("/tasks")) details.push(init?.signal);
    if (!held.has(path)) held.set(path, []);
    return new Promise<Response>((resolve) => held.get(path)!.push((data) => resolve(Response.json(data))));
  };
  const nothing = () => {};
  const answer = (path: string, value: unknown) => held.get(path)!.shift()!(value);
  return {
    get cleared() { return cleared; },
    send(event: string, value: unknown) {
      streams.at(-1)!.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(value)}\n\n`));
    },
    published, names, details, get reloads() { return reloads; },
    async open() {
      await start();
      reader = watchInbox({
        setBoards: (rows) => { published.push(...rows.map((b) => b.name)); },
        setAsks: (rows) => { published.push(...rows.map((m) => m.body)); },
        setReplies: (rows) => { published.push(...rows.messages.map((m) => m.body)); },
        setMe: (name) => { names.push(name); },
        setMore: nothing, setReplied: nothing, setRepliesFailed: nothing,
        setFacts: nothing, setUnavailable: nothing, setError: nothing,
        clearMessages: () => { cleared++; }, refreshOnboarding: nothing,
      });
      await flush();
    },
    me(id = "p1") { answer("/v1/me", { id, name: "alex" }); },
    boards(boards: (typeof room)[]) { answer("/v1/boards", { boards }); },
    messages() {
      answer("/v1/asks", { asks: [ask], more: false });
      answer("/v1/me/replies-waiting", { messages: [reply], count: 1, more: false });
    },
    async reconnect() {
      streams[0].close();
      await expect.poll(() => streams.length).toBe(2);
      await flush();
    },
    refresh() { reader.refresh(); },
    async close() {
      reader?.stop();
      streams.at(-1)?.close();
      await signOut();
      globalThis.fetch = fetch;
      if (previous) Object.defineProperty(globalThis, "window", previous);
      else Reflect.deleteProperty(globalThis, "window");
    },
  };
}

for (const listFirst of [true, false]) {
  test(`first empty membership list excludes revoked Inbox rows when ${listFirst ? "the list arrives" : "messages arrive"} first`, async () => {
    const f = accessFixture();
    try {
      await f.open();
      f.me();
      if (listFirst) f.boards([]); else f.messages();
      await flush();
      expect(f.published).toEqual([]);
      if (listFirst) f.messages(); else f.boards([]);
      await flush();
      expect(f.published).toEqual([]);
      f.refresh();
      f.me(); f.messages(); f.boards([room]);
      await flush();
      expect(f.published).toEqual(expect.arrayContaining([room.name, ask.body, reply.body]));
    } finally { await f.close(); }
  });
}

test("initial Inbox reads also require the same person as the page session", async () => {
  const f = accessFixture();
  try {
    await f.open();
    f.boards([room]); f.messages();
    await flush();
    f.me("p2");
    await flush();
    expect(f.published).toEqual([]);
    expect(f.names).toEqual([""]);
    expect(f.reloads).toBe(1);
  } finally { await f.close(); }
});

test("reconnecting checks the permanent account id before publishing any Inbox section", async () => {
  const f = accessFixture();
  try {
    await f.open();
    f.me(); f.boards([room]); f.messages();
    await flush();
    expect(f.published).toContain(ask.body);
    f.published.length = 0;
    await f.reconnect();
    f.boards([room]); f.messages();
    await flush();
    expect(f.published).toEqual([]);
    f.me("p2");
    await flush();
    expect(f.published).toEqual([]);
    expect(f.names.at(-1)).toBe("");
    expect(f.reloads).toBe(1);
  } finally { await f.close(); }
});

test("reconnecting releases all three Inbox detail slots while former reads hang", async () => {
  const f = accessFixture();
  try {
    const rooms = [room, { ...room, id: "2", name: "b" }, { ...room, id: "3", name: "c" }];
    await f.open();
    f.me(); f.boards(rooms); f.messages();
    await flush();
    expect(f.details).toHaveLength(6);
    await f.reconnect();
    f.me(); f.boards(rooms); f.messages();
    await flush();
    expect(f.details).toHaveLength(12);
    expect(f.details.slice(0, 6).every((signal) => signal?.aborted)).toBe(true);
    expect(f.details.slice(6).every((signal) => signal && !signal.aborted)).toBe(true);
    expect(f.reloads).toBe(0);
  } finally { await f.close(); }
});

for (const detail of ["members", "tasks"] as const) {
  test("Inbox drops private bodies when access is denied by " + detail, async () => {
    const wire = fixture(detail);
    try {
      await flush();
      expect(wire.visible).toEqual({ asks: [], replies: [], sent: "", boards: [] });
    } finally { wire.close(); }
  });
}

for (const detail of ["members", "tasks"] as const) {
  test("a 503 on the other endpoint cannot mask a later denial from " + detail, async () => {
    const wire = fixture(detail, true);
    try {
      await flush();
      await flush();
      expect(wire.visible).toEqual({ asks: [], replies: [], sent: "", boards: [] });
    } finally { wire.close(); }
  });
}

for (const removedBy of ["list", "stream", "archive"]) {
  test("a verified first stream releases asks before the list and revocation by " + removedBy + " clears them", async () => {
    const f = accessFixture(2);
    try {
      await f.open();
      f.messages();
      await flush();
      expect(f.published).toEqual([]);
      f.send("head", { board: room.name, board_id: room.id, seq: 10 });
      await flush();
      expect(f.published).toEqual([]);
      f.send("head", { board: "other", board_id: "second", seq: 5 });
      await flush();
      expect(f.published).toEqual([]);
      f.me();
      await flush();
      expect(f.published).toEqual([ask.body]);
      if (removedBy === "list") f.boards([]);
      else if (removedBy === "archive") {
        const archived = { ...room, lifecycle: "archived" };
        f.boards([archived, { ...room, id: "second", name: "other" }]);
      } else f.send("board_unavailable", { board_id: room.id });
      await flush();
      expect(f.cleared).toBeGreaterThan(0);
      f.messages();
      await flush();
      expect(f.published).toEqual([ask.body]);
    } finally { await f.close(); }
  });
}

test("a first stream without the room never authorizes a pending question", async () => {
  const f = accessFixture(1);
  try {
    await f.open();
    f.me();
    f.messages();
    await flush();
    f.send("head", { board: "other", board_id: "second", seq: 5 });
    await flush();
    expect(f.published).toEqual([]);
  } finally { await f.close(); }
});
