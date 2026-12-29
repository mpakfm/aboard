import { test, expect } from "@playwright/test";
import { searchMessages } from "../app/api";

test("search is a cancellable, uncached read without the query in the URL or an idempotency key", async () => {
  const saved = globalThis.fetch;
  const controller = new AbortController();
  const body = { query: "№473", board: "docs", cursor: "page-two" };
  globalThis.fetch = async (target, request) => {
    expect(target).toBe("/v1/search/messages");
    expect(request?.method).toBe("POST");
    expect(request?.credentials).toBe("same-origin");
    expect(request?.cache).toBe("no-store");
    expect(request?.signal).toBe(controller.signal);
    expect(new Headers(request?.headers).get("Idempotency-Key")).toBeNull();
    expect(JSON.parse(String(request?.body))).toEqual(body);
    return Response.json({ items: [], next_cursor: null });
  };
  try {
    expect(await searchMessages(body, controller.signal)).toEqual({ items: [], next_cursor: null });
  } finally { globalThis.fetch = saved; }
});

test("pin receipts are JSON and a failed change does not replay the write", async () => {
  const { setPinned, listPins } = await import("../app/api");
  const saved = globalThis.fetch;
  const methods: string[] = [];
  globalThis.fetch = async (target, request) => {
    methods.push(request?.method ?? "GET");
    if (request?.method === "PUT" || request?.method === "DELETE") {
      expect(target).toBe("/v1/boards/docs/pins/msg_1");
      expect(new Headers(request.headers).has("Idempotency-Key")).toBe(true);
      if (request.method === "DELETE") throw new Error("response lost");
      return Response.json({ ok: true });
    }
    expect(target).toBe("/v1/boards/docs/pins?before=42");
    return Response.json({ items: [], next_before: null });
  };
  try {
    expect(await setPinned("docs", "msg_1", true)).toEqual({ ok: true });
    await expect(setPinned("docs", "msg_1", false)).rejects.toThrow("response lost");
    expect(await listPins("docs", 42, new AbortController().signal)).toEqual({ items: [], next_before: null });
    expect(methods).toEqual(["PUT", "DELETE", "GET"]);
  } finally { globalThis.fetch = saved; }
});
