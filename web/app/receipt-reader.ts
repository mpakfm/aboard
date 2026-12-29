import { ApiError, get, type Receipts } from "./api";

/** Hover, focus and board activity refresh the same visible receipt. */
export function receiptReader(board: string, seq: number, publish: (result: Receipts | null) => void) {
  const path = `/v1/boards/${encodeURIComponent(board)}/messages/${seq}/receipts`;
  let visible = false;
  let stopped = false;
  let current: AbortController | undefined;

  async function load() {
    if (!visible || stopped) return;
    current?.abort();
    current = new AbortController();
    const { signal } = current;
    try {
      const result = await get<Receipts>(path, {}, signal);
      // A newer read can start while a completed response is being parsed.
      if (!signal.aborted) publish(result);
    } catch (e) {
      // Keep the last reading across temporary errors only.
      if (!signal.aborted && e instanceof ApiError && [401, 403, 404].includes(e.status)) publish(null);
    }
  }

  return {
    load,
    visibility(next: boolean) {
      if (stopped || visible === next) return;
      visible = next;
      if (visible) void load();
      else current?.abort();
    },
    stop() {
      stopped = true;
      current?.abort();
    },
  };
}
