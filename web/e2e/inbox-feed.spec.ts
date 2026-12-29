import { expect, test } from "@playwright/test";
import { watchInbox } from "../app/inbox-feed";

const flush = () => new Promise<void>((done) => setImmediate(done));
const room = { id: "board", name: "private", on_board: true, head_seq: 10 };
const ask = { board: room.name, id: "a", ask: { state: "open" }, body: "private question" };
const reply = { board: room.name, id: "r", body: "private request" };

function fixture() {
  const original = globalThis.fetch;
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  let streams = 0;
  let rooms = [room];
  let hold = false;
  const held: ((status: number) => void)[] = [];
  const visible = { asks: [] as string[], replies: [] as string[], sent: "", boards: [] as string[] };
  globalThis.fetch = async (input) => {
    const path = new URL(String(input), "https://example.test").pathname;
    switch (path) {
      case "/v1/stream":
        streams++;
        return new Response(new ReadableStream<Uint8Array>({ start(controller) { stream = controller; } }));
      case "/v1/me": return Response.json({ name: "alex" });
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
