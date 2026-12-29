import { type BoardEvent, type EventPage, get } from "./api";
import { type Problem, emptyChain, rememberHead, rememberedHead, verify } from "./record";

export type RecordCheck = { state: "checking" } | { state: "verified"; count: number } | { state: "failed"; problem: Problem };

export const EVENT_PAGE = 200;

/**
 * There is one verifier per open record. Only a whole, verified page moves
 * its cursor. A transport failure retries that page. A broken chain stays
 * broken, even when new messages arrive or the stream reconnects.
 */
export function boardAudit(id: string, path: string, report: (check: RecordCheck, events?: BoardEvent[]) => void, denied: (e: unknown) => boolean) {
  let chain = emptyChain;
  let target = 0;
  let broken = false;
  let active: AbortController | null = null;
  let retry: ReturnType<typeof setTimeout> | undefined;
  // Keep each observed checkpoint until its page verifies. Another tab
  // can advance storage while this reader awaits either HTTP or hashing.
  // Hold hashes from the current pass until its final checkpoint. Another
  // tab can finish inside an earlier page while the next page is in flight.
  const checkpoints = new Map<number, string>();
  function checkpoint() {
    const saved = rememberedHead(id);
    if (!saved) return null;
    const known = saved.seq === chain.lastSeq ? chain.lastHash : checkpoints.get(saved.seq);
    if (known && known !== saved.hash) fail({ seq: saved.seq, reason: "head_changed" });
    if (saved.seq > chain.lastSeq) {
      checkpoints.set(saved.seq, saved.hash);
      target = Math.max(target, saved.seq);
    }
    return saved;
  }

  function fail(problem: Problem) {
    broken = true;
    report({ state: "failed", problem });
  }

  async function check() {
    if (broken || active || retry) return;
    const controller = active = new AbortController();
    try {
      for (;;) {
        const latest = checkpoint();
        if (broken) return;
        if (chain.lastSeq >= target) {
          if (!latest || latest.seq < chain.lastSeq) rememberHead(id, chain.lastSeq, chain.lastHash);
          checkpoints.clear();
          report({ state: "verified", count: chain.checked });
          return;
        }
        const requested = target;
        const page = await get<EventPage>(`${path}/events`, { after: chain.lastSeq, limit: EVENT_PAGE }, controller.signal);
        if (controller.signal.aborted) return;
        const other = page.events.find((event) => event.board_id !== id);
        if (other) { fail({ seq: other.seq, reason: "head_changed" }); return; }
        if (!page.events.length) { fail({ seq: chain.lastSeq + 1, reason: "seq_gap" }); return; }
        const result = await verify(chain, page.events);
        if (controller.signal.aborted) return;
        if (result.problem) { fail(result.problem); return; }
        checkpoint();
        if (broken) return;
        for (const e of page.events) {
          if (checkpoints.has(e.seq) && checkpoints.get(e.seq) !== e.hash) {
            fail({ seq: e.seq, reason: "head_changed" });
            return;
          }
        }
        target = Math.max(target, page.head_seq);
        if (page.next_after === null && result.chain.lastSeq < Math.max(requested, page.head_seq)) {
          fail({ seq: result.chain.lastSeq + 1, reason: "seq_gap" });
          return;
        }
        chain = result.chain;
        for (const e of page.events) checkpoints.set(e.seq, e.hash);
        report({ state: "checking" }, page.events);
      }
    } catch (e) {
      if (controller.signal.aborted || denied(e)) return;
      retry = setTimeout(() => { retry = undefined; void check(); }, 1000);
    } finally {
      if (active === controller) active = null;
    }
  }

  return {
    through(seq: number) {
      if (broken) return;
      checkpoint();
      if (broken) return;
      target = Math.max(target, seq);
      if (target > chain.lastSeq) report({ state: "checking" });
      void check();
    },
    pause() {
      active?.abort();
      active = null;
      clearTimeout(retry);
      retry = undefined;
    },
  };
}
