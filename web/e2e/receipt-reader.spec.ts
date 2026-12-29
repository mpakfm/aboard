import { expect, test } from "@playwright/test";
import type { Receipts } from "../app/api";
import { receiptReader } from "../app/receipt-reader";

const pending = { recipients: [{ state: "pending", reply_seq: 42 }] };
const read = { recipients: [{ state: "read" }] };

function fixture() {
  const original = globalThis.fetch;
  const calls: { signal?: AbortSignal | null; resolve: (response: Response) => void }[] = [];
  // Resolve even aborted reads to exercise replies already queued for delivery.
  globalThis.fetch = (_, init) => new Promise<Response>((resolve) => {
    calls.push({ signal: init?.signal, resolve });
  });
  const updates: (Receipts | null)[] = [];
  const reader = receiptReader("board", 15, (value) => updates.push(value));
  return {
    calls, updates, reader,
    async answer(index: number, data: unknown, status = 200) {
      calls[index].resolve(Response.json(data, { status }));
      await new Promise<void>((done) => setImmediate(done));
    },
    close() {
      reader.stop();
      globalThis.fetch = original;
    },
  };
}

test("a late receipt cannot restore a deleted reply or override a newer read", async () => {
  const f = fixture();
  try {
    f.reader.visibility(true);
    f.reader.load(); // hover
    f.reader.load(); // board activity
    await f.answer(2, read);
    await f.answer(1, pending);
    await f.answer(0, {}, 404);
    expect(f.updates).toEqual([read]);
    expect(f.calls[0].signal?.aborted).toBe(true);
    expect(f.calls[1].signal?.aborted).toBe(true);
  } finally { f.close(); }
});

test("receipt details disappear on lost access and survive a temporary failure", async () => {
  const f = fixture();
  try {
    f.reader.visibility(true);
    for (const status of [401, 403, 404]) {
      await f.answer(f.calls.length - 1, read);
      f.reader.load();
      await f.answer(f.calls.length - 1, {}, 500);
      expect(f.updates.at(-1)).toEqual(read);
      f.reader.load();
      await f.answer(f.calls.length - 1, {}, status);
      expect(f.updates.at(-1)).toBeNull();
      f.reader.load();
    }
  } finally { f.close(); }
});

test("offscreen receipts pause, reload on return and stop on unmount", async () => {
  const f = fixture();
  try {
    f.reader.load();
    f.reader.visibility(true);
    f.reader.visibility(false);
    f.reader.load();
    expect(f.calls).toHaveLength(1);
    expect(f.calls[0].signal?.aborted).toBe(true);
    f.reader.visibility(true);
    f.reader.visibility(true);
    await f.answer(1, read);
    f.reader.load();
    f.reader.stop();
    f.reader.visibility(true);
    expect(f.calls).toHaveLength(3);
    expect(f.calls[2].signal?.aborted).toBe(true);
    await f.answer(0, pending);
    await f.answer(2, pending);
    expect(f.updates).toEqual([read]);
  } finally { f.close(); }
});
