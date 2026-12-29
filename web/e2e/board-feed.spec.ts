import { createHash } from "node:crypto";
import { expect, test } from "@playwright/test";
import { ApiError, type BoardEvent, type Message } from "../app/api";
import { initialState, openBoard } from "../app/board-feed";
import { canonical, genesisHash } from "../app/record";

const flush = () => new Promise<void>((done) => setImmediate(done));
const hash = (value: unknown) => "sha256:" + createHash("sha256").update(canonical(value)).digest("hex");

// Keep the browser's real subscription, event parser, cursors and verifier.
// Control network ordering and corrupt just one response at the wire.
function fixture(delayAfter = 0, delayedStream = false) {
  let releaseStream!: () => void;
  const events: BoardEvent[] = [];
  const rows: Message[] = [];
  const board = { id: "board", name: "room", head_seq: 0, on_board: true, reply_revision: 0, read_up_to: 0, unread: 2 };
  const requests: string[] = [];
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  let streams = 0;
  let state = initialState();
  let releaseList!: () => void;
  let releaseAudit!: (bad?: boolean) => void;
  let delay = true;
  let hold = true;
  const original = globalThis.fetch;
  globalThis.fetch = async (input) => {
    const url = new URL(String(input), "https://example.test");
    requests.push(String(input));
    const query = url.searchParams;
    await Promise.resolve();
    const after = Number(query.get("after"));
    const limit = Number(query.get("limit"));
    switch (url.pathname) {
      case "/v1/stream":
        streams++;
        if (delayedStream) {
          await new Promise<void>((resolve) => { releaseStream = resolve; });
          return new Response(new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } }),
            { headers: { "X-Aboard-Initial-Heads": "0" } });
        }
        return new Response(new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } }));
      case "/v1/me": return Response.json({ id: "human", name: "alex", kind: "human" });
      case "/v1/boards": {
        const response = Response.json({ boards: [board] });
        if (!hold) return response;
        hold = false;
        return new Promise<Response>((resolve) => { releaseList = () => resolve(response); });
      }
      case "/v1/boards/room": return delayedStream && !board.on_board
        ? Response.json({ error: { code: "board_not_found" } }, { status: 404 }) : Response.json(board);
      case "/v1/boards/room/members":
        return Response.json({ members: [{ id: "member", joined_at: "t", name: "alex", kind: "human" }] });
      case "/v1/boards/room/messages": {
        const all = rows.filter((m) => m.seq > after && (!query.has("before") || m.seq < Number(query.get("before"))));
        const messages = query.has("newest") ? all.slice(-limit) : all.slice(0, limit);
        return Response.json({
          messages, prev_before: all[0] !== messages[0] ? messages[0].seq : null,
          next_after: all.at(-1) !== messages.at(-1) ? messages.at(-1)?.seq : null,
        });
      }
      case "/v1/boards/room/events": {
        const page = { events: events.slice(after, after + limit), next_after: events.length > after + limit ? after + limit : null, head_seq: events.length };
        if (after !== delayAfter || !delay) return Response.json(page);
        delay = false;
        return new Promise<Response>((resolve) => {
          releaseAudit = (bad) => {
            if (bad) page.events[0] = { ...page.events[0], data: { changed: true } };
            resolve(Response.json(page));
          };
        });
      }
      default: throw new Error(`Unexpected request for ${url.pathname}`);
    }
  };
  function append(type: string, data?: Record<string, unknown>) {
    const seq = ++board.head_seq;
    const header = {
      seq, board_id: board.id, type, id: "event" + seq, at: "2026-10-10T12:00:00Z",
      actor: { kind: "human" as const, member_id: "member", name: "alex", owner: null },
      prev_hash: events.at(-1)?.hash ?? genesisHash, data_hash: hash(data ?? null),
    };
    events.push({ ...header, data, data_withheld: !data, hash: hash(header) });
    return seq;
  }
  function post() {
    const id = "m" + rows.length;
    const seq = append("message.posted", { message_id: id });
    rows.push({ id, seq, body: "row " + seq, thread_root: null, from: { kind: "human", name: "alex" } } as Message);
  }
  function send(event: string, data: unknown) {
    stream.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  }
  function head() { send("head", { board: board.name, board_id: board.id, seq: board.head_seq }); }
  const reader = openBoard(board.name, (s) => { state = s; });
  return {
    reader, board, rows, events, requests, append, post, send, head, get state() { return state; },
    releaseStream: () => releaseStream(), releaseList: () => releaseList(), releaseAudit: (bad = false) => releaseAudit(bad),
    disconnect: () => stream.close(), get streams() { return streams; },
    stop: () => { reader.stop(); stream.close(); globalThis.fetch = original; },
  };
}

test("a held audit and list leave delivery and changes live, including withheld events", async () => {
  const wire = fixture();
  try {
    wire.post();
    wire.post();
    wire.rows[0].can_delete = true;
    wire.rows[1].private_ask = true;
    await flush();
    expect(wire.state.board?.id).toBe("board");
    expect(wire.state.boards).toBeNull();
    wire.post();
    wire.head();
    wire.post();
    wire.head();
    await flush();
    expect(wire.state.messages?.map((m) => m.seq)).toEqual([1, 2, 3, 4]);
    wire.rows[0].can_delete = false;
    wire.rows[0].reactions = [{ name: "eyes", emoji: "👀", count: 1, by: ["alex"], mine: true }];
    wire.append("reaction.added", { message_id: "m0" });
    wire.rows.splice(1, 1);
    wire.append("message.posted");
    wire.head();
    await flush();
    expect(wire.state.known.map((m) => m.seq)).toEqual([1, 3, 4]);
    expect(wire.state.known[0]).toMatchObject({ can_delete: false, reactions: [{ name: "eyes" }] });
    wire.rows[0].body = "";
    wire.rows[0].deleted = true;
    wire.append("message.deleted", { message_id: "m0" });
    wire.rows[1].from.name = "renamed";
    wire.append("person.renamed", { before: "alex" });
    wire.head();
    await flush();
    expect(wire.state.record.state).toBe("checking");
    expect(wire.state.known[0]).toMatchObject({ deleted: true, body: "" });
    expect(wire.state.known[1].from.name).toBe("renamed");
    wire.releaseList();
    wire.releaseAudit();
    await expect.poll(() => wire.state.record).toEqual({ state: "verified", count: 8 });
    expect(wire.state.known[0].body).toBe("");
  } finally { wire.stop(); }
});

test("a broken historical page stays failed on later heads", async () => {
  const wire = fixture();
  try {
    wire.post();
    await flush();
    wire.releaseAudit(true);
    await expect.poll(() => wire.state.record.state).toBe("failed");
    wire.post();
    wire.head();
    await flush();
    expect(wire.state.known).toHaveLength(2);
    expect(wire.state.record).toEqual({ state: "failed", problem: { reason: "data_hash_mismatch", seq: 1 } });
  } finally { wire.stop(); }
});

test("a lost membership clears messages and ignores an earlier response even when its id returns", async () => {
  const wire = fixture();
  try {
    wire.post();
    await flush();
    wire.board.on_board = false;
    wire.send("board_unavailable", { board_id: wire.board.id });
    await flush();
    expect(wire.state.gone).toBe(true);
    expect(wire.state.messages).toBeNull();
    wire.board.on_board = true;
    wire.rows.length = 0;
    wire.post();
    wire.head();
    await flush();
    wire.releaseList();
    wire.releaseAudit(true);
    await flush();
    expect(wire.state.known.map((m) => m.seq)).toEqual([2]);
    expect(wire.state.record.state).not.toBe("failed");
  } finally { wire.stop(); }
});

test("a link to a single older row does not move paging or delivery, and must match its board", async () => {
  const wire = fixture();
  try {
    for (let i = 0; i < 53; ++i) wire.post();
    await flush();
    expect(wire.state.earlierBefore).toBe(4);
    await expect(wire.reader.loadMessage("m0", 1, "other")).rejects.toMatchObject({ status: 404 });
    wire.rows[1].deleted = true;
    await expect(wire.reader.loadMessage("m1", 2)).rejects.toMatchObject({ status: 404 });
    await wire.reader.loadMessage("m0", 1, "board");
    expect(wire.state.earlierBefore).toBe(4);
    wire.post();
    wire.head();
    await flush();
    expect(wire.state.known.at(-1)?.seq).toBe(54);
    expect(wire.state.known.filter((m) => m.seq === 1)).toHaveLength(1);
    await wire.reader.loadEarlier();
    expect(wire.state.known).toHaveLength(54);
    expect(wire.state.earlierBefore).toBeNull();
  } finally { wire.stop(); }
});

test("reconnect rechecks access with the same head and retries the interrupted audit", async () => {
  const wire = fixture();
  try {
    wire.post();
    await flush();
    const before = wire.requests.filter((p) => p.endsWith("/members")).length;
    const opened = wire.state.readFrom;
    wire.disconnect();
    await expect.poll(() => wire.streams).toBe(2);
    await expect.poll(() => wire.state.record).toEqual({ state: "verified", count: 1 });
    wire.releaseAudit(true);
    await flush();
    expect(wire.state.membership).toBe(0);
    expect(wire.state.accessEpoch).toBe(1);
    expect(wire.state.readFrom).toBe(opened);
    expect(wire.state.known).toHaveLength(1);
    expect(wire.requests.filter((p) => p.endsWith("/members")).length).toBeGreaterThan(before);
    expect(wire.state.record.state).toBe("verified");
  } finally { wire.stop(); }
});

test("a second page of new messages and a later head during audit are not skipped", async () => {
  const wire = fixture();
  try {
    for (let i = 0; i < 201; i++) wire.post();
    await flush();
    for (let i = 0; i < 52; i++) wire.post();
    wire.head();
    await flush();
    expect(wire.state.known).toHaveLength(102);
    wire.releaseAudit();
    await expect.poll(() => wire.state.record).toEqual({ state: "verified", count: 253 });
    expect(wire.state.known.at(-1)?.seq).toBe(253);
    expect(wire.state.known.map((m) => m.seq)).toEqual(Array.from({ length: 102 }, (_, i) => 152 + i));
  } finally { wire.stop(); }
});

test("the historical reader retries only the interrupted page and checks the remembered head", async () => {
  const wire = fixture();
  const original = globalThis.fetch;
  let attempts = 0;
  let remembered = JSON.stringify({ seq: 201, hash: "different from the server" });
  const storage = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    getItem: () => remembered, setItem: (_key: string, value: string) => { remembered = value; },
  } });
  globalThis.fetch = async (input, init) => {
    if (String(input).includes("/events?after=200&") && ++attempts === 1) throw new TypeError("disconnected");
    return original(input, init);
  };
  try {
    for (let i = 0; i < 201; ++i) wire.post();
    await flush();
    wire.releaseAudit();
    await expect.poll(() => wire.state.record.state).toBe("failed");
    expect(attempts).toBe(2);
    expect(wire.requests.filter((p) => p.includes("/events?after=0&"))).toHaveLength(1);
    expect(wire.state.record).toEqual({ state: "failed", problem: { reason: "head_changed", seq: 201 } });
    expect(JSON.parse(remembered).hash).toBe("different from the server");
  } finally {
    wire.stop();
    if (storage) Object.defineProperty(globalThis, "localStorage", storage);
    else Reflect.deleteProperty(globalThis, "localStorage");
  }
});

test("a stale jump cannot reveal a row deleted while another projected row is loading", async () => {
  const wire = fixture();
  try {
    for (let i = 0; i < 55; i++) wire.post();
    await flush();
    const original = globalThis.fetch;
    let resumeJump!: () => void;
    let resumeRefresh!: () => void;
    globalThis.fetch = async (input, init) => {
      const current = await original(input, init);
      if (String(input).includes("/messages?after=0&before=2&") && !resumeJump) {
        return new Promise((resolve) => { resumeJump = () => resolve(current); });
      }
      if (String(input).includes("/messages?after=54&before=56&")) {
        return new Promise((resolve) => { resumeRefresh = () => resolve(current); });
      }
      return current;
    };
    const jump = wire.reader.loadMessage("m0", 1);
    await flush();
    wire.rows[0].deleted = true;
    wire.rows[0].body = "";
    wire.append("message.deleted", { message_id: "m0" });
    wire.append("reaction.added", { message_id: "m54" });
    wire.head();
    await flush();
    resumeJump();
    await expect(jump).rejects.toMatchObject({ status: 404 });
    resumeRefresh();
    await flush();
    expect(wire.state.known.some((m) => m.id === "m0")).toBe(false);
  } finally { wire.stop(); }
});

for (const held of [140, 160, 300]) {
  test(`an audit held at ${held} checks the checkpoint another tab recorded at 150`, async () => {
    const wire = fixture(held === 300 ? 200 : 0);
    const storage = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
    let remembered = "";
    Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
      getItem: () => remembered, setItem: (_key: string, value: string) => { remembered = value; },
    } });
    try {
      for (let i = 0; i < held; i++) wire.post();
      remembered = JSON.stringify({ seq: 100, hash: wire.events[99].hash });
      await flush();
      if (held === 300) await expect.poll(() => wire.requests.some((url) => url.includes("/events?after=200&"))).toBe(true);
      while (wire.events.length < 150) wire.post();
      const checkpoint = remembered = JSON.stringify({ seq: 150, hash: held < 150 ? wire.events[149].hash : "other branch" });
      wire.releaseAudit();
      await expect.poll(() => wire.state.record.state).not.toBe("checking");
      if (held < 150) {
        expect(wire.state.record).toEqual({ state: "verified", count: 150 });
        expect(wire.requests.some((url) => url.includes("/events?after=140&"))).toBe(true);
      } else {
        expect(wire.state.record).toEqual({ state: "failed", problem: { reason: "head_changed", seq: 150 } });
      }
      expect(remembered).toBe(checkpoint);
    } finally {
      wire.stop();
      if (storage) Object.defineProperty(globalThis, "localStorage", storage);
      else Reflect.deleteProperty(globalThis, "localStorage");
    }
  });
}

test("a dismissal during an older page, thread or jump invalidates the response", async () => {
  for (const kind of ["earlier", "thread", "jump", "snapshot"] as const) {
    const wire = fixture();
    try {
      for (let i = 0; i < 55; i++) wire.post();
      wire.rows[0].reply_dismissed = false;
      if (kind === "thread") wire.rows[54].thread_root = "m0";
      const original = globalThis.fetch;
      let release!: () => void;
      let reads = 0;
      globalThis.fetch = async (input, init) => {
        const path = String(input);
        const selected = kind === "thread" ? path.includes("/m0/replies") :
          kind === "earlier" ? path.includes("/messages?before=6&") : path.includes("/messages?after=0&before=2&");
        if (!selected) return original(input, init);
        const response = kind === "thread" ? Response.json({ root: wire.rows[0], replies: [], next_after: null }) :
          await original(input, init);
        if (++reads !== 1) return response;
        return new Promise((resolve) => { release = () => resolve(response); });
      };
      await flush();
      const request = kind === "thread" ? undefined : kind === "earlier" ? wire.reader.loadEarlier() : wire.reader.loadMessage("m0", 1);
      await flush();
      expect(reads, kind).toBe(1);
      wire.rows[0].reply_dismissed = true;
      wire.board.reply_revision = 1;
      if (kind === "snapshot") wire.reader.refresh();
      else wire.send("unread", { board: "room", board_id: "board", read_up_to: 0, unread: 2, reply_revision: 1 });
      await flush();
      release();
      await request;
      await flush();
      expect.soft(wire.state.known.find((m) => m.id === "m0")?.reply_dismissed, kind).toBe(true);
      expect.soft(reads, kind).toBe(2);
    } finally { wire.stop(); }
  }
});

test("after a failed dismissal refresh the next pass still checks older reminders", async () => {
  const wire = fixture();
  try {
    for (let i = 0; i < 55; i++) wire.post();
    wire.rows[0].reply_dismissed = false;
    await flush();
    await wire.reader.loadEarlier();
    const original = globalThis.fetch;
    let attempts = 0;
    globalThis.fetch = async (input, init) => {
      const url = new URL(String(input), "https://example.test");
      if (url.searchParams.has("to_me") && url.searchParams.has("before") && ++attempts === 1) throw new TypeError("disconnected");
      return original(input, init);
    };
    wire.rows[0].reply_dismissed = true;
    wire.board.reply_revision = 1;
    wire.send("unread", { board: "room", board_id: "board", read_up_to: 0, unread: 2, reply_revision: 1 });
    await flush();
    wire.reader.refresh();
    await flush();
    expect(attempts).toBe(2);
    expect(wire.state.known[0].reply_dismissed).toBe(true);
  } finally { wire.stop(); }
});

test("late reaction results cannot restore old authors, reactions or delete permission", async () => {
  const wire = fixture();
  try {
    wire.post();
    wire.rows[0].can_delete = true;
    await flush();
    const epoch = wire.state.accessEpoch;
    const reaction = { name: "eyes" as const, emoji: "👀", count: 1, by: ["alex"], mine: true };
    const delayed = { ...wire.state.known[0], reactions: [reaction] };
    wire.rows[0].can_delete = false;
    wire.rows[0].from.name = "renamed";
    wire.rows[0].reactions = [];
    wire.append("message.posted", { reply_to: "m0" });
    wire.append("person.renamed", { before: "alex" });
    wire.append("reaction.removed", { message_id: "m0" });
    wire.head();
    await flush();
    const expected = { from: { name: "renamed" }, reactions: [], can_delete: false };
    expect(wire.state.known[0]).toMatchObject(expected);
    wire.reader.replace(delayed, epoch);
    await flush();
    expect(wire.state.known[0]).toMatchObject(expected);

    // Keep an ordinary reaction working when the stream is behind.
    wire.rows[0].reactions = [reaction];
    wire.reader.replace(wire.rows[0], epoch);
    await flush();
    expect(wire.state.known[0].reactions).toEqual([reaction]);
  } finally { wire.stop(); }
});

for (const [status, code] of [[403, "not_on_board"], [404, "board_not_found"]] as const) {
  test("a current discovery failure clears the room without a stream hint: " + code, async () => {
    const wire = fixture();
    try {
      wire.post();
      await flush();
      const epoch = wire.state.accessEpoch;
      const failure = new ApiError(status, code, "Unavailable", "");
      wire.reader.accessError(failure, "other", epoch);
      wire.reader.accessError(failure, "board", epoch - 1);
      wire.reader.accessError(new ApiError(403, "forbidden", "Owner required", ""), "board", epoch);
      expect(wire.state.known).toHaveLength(1);
      wire.reader.accessError(failure, "board", epoch);
      expect(wire.state.gone).toBe(true);
      expect(wire.state.board).toBeNull();
      expect(wire.state.known).toEqual([]);
      expect(wire.state.shown).toBeNull();
    } finally { wire.stop(); }
  });
}

test("ordinary posts preserve the pin page and a removal invalidates it", async () => {
  const wire = fixture();
  try {
    wire.post();
    await flush();
    const before = wire.state.pinRevision;
    wire.post();
    wire.head();
    await flush();
    expect(wire.state.pinRevision).toEqual(before);
    wire.append("message.unpinned", { message_id: "m0" });
    wire.head();
    await flush();
    expect(wire.state.pinRevision).not.toEqual(before);
    const next = wire.state.pinRevision;
    wire.append("message.deleted", { message_id: "m0" });
    wire.head();
    await flush();
    expect(wire.state.pinRevision).not.toEqual(next);
  } finally { wire.stop(); }
});

test("a late empty stream clears the open room even with the first list stalled", async () => {
  const wire = fixture(0, true);
  try {
    wire.post();
    await flush();
    expect(wire.state.boards).toBeNull();
    expect(wire.state.known).toHaveLength(1);
    wire.board.on_board = false;
    wire.releaseStream();
    await flush();
    expect(wire.state.known).toEqual([]);
    expect(wire.state.gone).toBe(true);
  } finally { wire.stop(); }
});

test("a 503 on metadata cannot mask a later membership refusal", async () => {
  const wire = fixture();
  try {
    wire.post();
    await flush();
    expect(wire.state.known).toHaveLength(1);
    const original = globalThis.fetch;
    globalThis.fetch = async (input, init) => {
      const path = new URL(String(input), "https://example.test").pathname;
      if (path === "/v1/boards/room") return Response.json({}, { status: 503 });
      if (path === "/v1/boards/room/members") {
        await flush();
        return Response.json({ error: { code: "not_on_board" } }, { status: 403 });
      }
      return original(input, init);
    };
    wire.reader.refresh();
    await flush();
    await flush();
    expect(wire.state.known).toEqual([]);
    expect(wire.state.gone).toBe(true);
  } finally { wire.stop(); }
});
