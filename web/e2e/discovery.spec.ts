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
