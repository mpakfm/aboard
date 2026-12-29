import { expect, test } from "@playwright/test";
import { type Board } from "../app/api";
import { watchBoardList } from "../app/board-index";

function boards() {
  return Array.from({ length: 13 }, (_, i) => ({
    name: "room" + i, id: "board" + i, on_board: true, head_seq: 10, read_up_to: 2, unread: 2, reply_revision: 3, needs_reply: 1,
  }));
}

// Control only the wire. A stream chunk and all the GET responses may settle
// in either order. Flush promises at the end of the current event-loop turn.
const flush = () => new Promise<void>((done) => setImmediate(done));
async function exercise(run: (wire: ReturnType<typeof setup>) => Promise<void>) {
  const original = globalThis.fetch;
  const wire = setup();
  try { await run(wire); } finally { wire.stop(); globalThis.fetch = original; }
}
function setup(denyMembers = false) {
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  const events = new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } });
  const lists: ((rows: ReturnType<typeof boards>) => void)[] = [];
  const members: string[] = [];
  const errors: unknown[] = [];
  const rows: Board[][] = [];
  globalThis.fetch = async (input) => {
    const path = new URL(String(input), "https://example.test").pathname;
    if (path === "/v1/stream") return new Response(events);
    if (path === "/v1/boards") return new Promise<Response>((done) => lists.push((bs) => done(Response.json({ boards: bs }))));
    members.push(path);
    if (denyMembers && path.endsWith("/room0/members")) return Response.json({ error: { code: "not_on_board" } }, { status: 403 });
    return Response.json({ members: [] });
  };
  const stop = watchBoardList((bs) => rows.push(bs), () => {}, (e) => { if (e) errors.push(e); });
  function send(event: string, data: unknown) {
    stream.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  }
  function head(b: ReturnType<typeof boards>[number]) { send("head", { board: b.name, board_id: b.id, seq: b.head_seq }); }
  function unread(revision: number) {
    send("unread", { board: "room0", board_id: "board0", read_up_to: 9, unread: 0, reply_revision: revision });
  }
  return { lists, members, rows, errors, send, head, unread, stop: () => { stop(); stream.close(); } };
}

test("13 unchanged heads cost one snapshot and 13 member lists", () => exercise(async (wire) => {
  const rows = boards();
  for (const b of rows) wire.head(b);
  wire.unread(3);
  await flush();
  for (const resolve of wire.lists) resolve(rows);
  await flush();
  expect(wire.errors).toEqual([]);
  expect([wire.lists.length, wire.members.length]).toEqual([1, 13]);
  expect(wire.rows.at(-1)?.[0].unread).toBe(0);
  wire.head({ ...rows[2], head_seq: 11 });
  await flush();
  rows[2].head_seq++;
  wire.lists[1](rows);
  await flush();
  expect(wire.members.slice(13)).toEqual(["/v1/boards/room2/members"]);
}));

test("heads during a snapshot collapse to one refresh up to the highest seq", () => exercise(async (wire) => {
  const rows = boards();
  for (const head_seq of [11, 13, 12]) wire.head({ ...rows[0], head_seq });
  await flush();
  expect(wire.lists).toHaveLength(1);
  wire.lists[0](rows);
  await flush();
  expect(wire.lists).toHaveLength(2);
  rows[0].head_seq = 13;
  wire.lists[1](rows);
  await flush();
  expect(wire.lists).toHaveLength(2);
  expect(wire.rows.at(-1)?.[0].head_seq).toBe(13);
}));

for (const eventFirst of [true, false]) {
  test(`the first personal revision refreshes a stale snapshot (event first: ${eventFirst})`, () => exercise(async (wire) => {
    const rows = boards();
    if (eventFirst) { wire.unread(4); await flush(); }
    wire.lists[0](rows);
    await flush();
    if (!eventFirst) { wire.unread(4); await flush(); }
    expect(wire.lists).toHaveLength(2);
    expect(wire.rows.at(-1)?.[0]?.needs_reply).not.toBe(1);
    wire.lists[1]([{ ...rows[0], needs_reply: 0, reply_revision: 4, read_up_to: 9, unread: 0 }, ...rows.slice(1)]);
    await flush();
    wire.unread(4);
    await flush();
    expect(wire.lists).toHaveLength(2);
    expect(wire.rows.at(-1)?.[0]).toMatchObject({ read_up_to: 9, unread: 0, needs_reply: 0 });
  }));
}

test("a late list and the old unread event cannot undo a leave and rejoin with the same id", () => exercise(async (wire) => {
  const rows = boards();
  wire.lists[0](rows);
  await flush();
  wire.head({ ...rows[0], head_seq: 12 });
  wire.unread(4);
  await flush();
  wire.send("board_unavailable", { board_id: "board0" });
  await flush();
  expect(wire.rows.at(-1)?.some((b) => b.id === "board0")).toBe(false);
  wire.lists[2]([{ ...rows[0], head_seq: 14, read_up_to: 1, reply_revision: 0 }, ...rows.slice(1)]);
  wire.lists[1](rows);
  await flush();
  expect(wire.rows.at(-1)?.[0]).toMatchObject({ head_seq: 14, read_up_to: 1, reply_revision: 0 });
  expect(wire.lists).toHaveLength(3);
}));

test("a denied stream discards rooms, member counts and an outstanding snapshot", async () => {
  const original = globalThis.fetch;
  let deny!: () => void;
  let release!: () => void;
  const facts = new Set<string>();
  let rows: Board[] = [];
  let failed = false;
  globalThis.fetch = async (input) => {
    const path = new URL(String(input), "https://example.test").pathname;
    if (path === "/v1/stream") return new Promise<Response>((resolve) => {
      deny = () => resolve(Response.json({ error: { code: "forbidden", message: "Denied" } }, { status: 403 }));
    });
    if (path === "/v1/boards") return new Promise<Response>((resolve) => {
      release = () => resolve(Response.json({ boards: boards() }));
    });
    return Response.json({ members: [] });
  };
  try {
    for (const pending of [false, true]) {
      failed = false;
      const stop = watchBoardList((b) => { rows = b; }, (id, value) => {
        if (value) facts.add(id);
        else facts.delete(id);
      }, (e) => { failed = !!e; });
      try {
        if (!pending) {
          release();
          await flush();
          expect(facts.size).toBe(13);
        }
        deny();
        await flush();
        if (pending) release();
        await flush();
        expect(failed).toBe(true);
        expect(rows).toEqual([]);
        expect(facts.size).toBe(0);
      } finally { stop(); }
    }
  } finally { globalThis.fetch = original; }
});

for (const first of ["delayed", "unavailable"]) {
  test("a first stream that is " + first + " cannot miss membership loss during startup", async () => {
    const original = globalThis.fetch;
    let attempts = 0;
    let release!: () => void;
    let snapshot = boards();
    let rows: Board[] = [];
    let stream!: ReadableStreamDefaultController<Uint8Array>;
    globalThis.fetch = async (input) => {
      const path = new URL(String(input), "https://example.test").pathname;
      if (path === "/v1/stream") {
        attempts++;
        if (first === "unavailable" && attempts === 1) return new Response(null, { status: 503 });
        if (first === "delayed") await new Promise<void>((resolve) => { release = resolve; });
        const headers = first === "delayed" ? { "X-Aboard-Initial-Heads": "0" } : undefined;
        return new Response(new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } }), { headers });
      }
      if (path === "/v1/boards") return Response.json({ boards: snapshot });
      return Response.json({ members: [] });
    };
    const stop = watchBoardList((b) => { rows = b; }, () => {}, () => {});
    try {
      await flush();
      expect(rows).toHaveLength(13);
      snapshot = [];
      release?.();
      await expect.poll(() => rows.length, { timeout: 3500 }).toBe(0);
    } finally { stop(); stream?.close(); globalThis.fetch = original; }
  });
}

test("the list drops a denied room before a fresh list or stream arrives", async () => {
  const original = globalThis.fetch;
  const wire = setup(true);
  try {
    wire.lists[0](boards());
    await flush();
    expect(wire.rows.at(-1)?.map((b) => b.name)).not.toContain("room0");
    expect(wire.rows.at(-1)).toHaveLength(12);
    expect(wire.lists).toHaveLength(2);
  } finally { wire.stop(); globalThis.fetch = original; }
});
