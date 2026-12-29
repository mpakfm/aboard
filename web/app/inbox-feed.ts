import { type AskList, type Board, type Me, type Member, type Message, type RepliesWaiting, follow, get, listTasks, repliesWaiting } from "./api";
import { type BoardFacts, orderedAsks } from "./asks";
import { boardIndex } from "./board-index";
import { ReadProgress } from "./read-progress";

type InboxObserver = {
  setBoards: (boards: Board[]) => void;
  setAsks: (asks: Message[]) => void;
  setMore: (more: boolean) => void;
  setReplies: (replies: RepliesWaiting) => void;
  setReplied: (ids: string[]) => void;
  setRepliesFailed: (failed: boolean) => void;
  setFacts: (next: BoardFacts[] | ((previous: BoardFacts[]) => BoardFacts[])) => void;
  setUnavailable: (count: number) => void;
  setMe: (name: string) => void;
  setError: (error: unknown) => void;
  clearMessages: () => void;
  refreshOnboarding: () => void;
};

/** Keep one subscription for every section of the Inbox. */
export function watchInbox({
  setBoards, setAsks, setMore, setReplies, setReplied, setRepliesFailed,
  setFacts, setUnavailable, setMe, setError, clearMessages, refreshOnboarding,
}: InboxObserver) {
  let live = true;
  let generation = 0;
  const failures = new Map<string, unknown>();
  const problem = (section: string, e?: unknown) => {
    if (!live) return;
    if (e === undefined) failures.delete(section); else failures.set(section, e);
    setError(failures.values().next().value ?? null);
  };
  // Coalesce bursts within one period of access. A held request from an
  // earlier connection must neither delay nor overwrite the new snapshot.
  const coalesce = (read: (current: () => boolean) => Promise<void>) => {
    let running: number | undefined;
    let pending = false;
    return () => {
      if (!live) return;
      pending = true;
      const epoch = generation;
      if (running === epoch) return;
      running = epoch;
      void (async () => {
        try {
          while (live && generation === epoch && pending) {
            pending = false;
            await read(() => live && generation === epoch && !pending);
          }
        } finally { if (running === epoch) running = undefined; }
      })();
    };
  };
  let currentBoards = new Map<string, Board>();
  const detailsPending = new Set<string>();
  const detailsRunning = new Set<string>();
  const detailsFailed = new Set<string>();
  const detailsLoaded = new Map<string, string>();
  const readDetails = () => {
    if (!live) return;
    for (const name of detailsPending) {
      if (detailsRunning.size >= 3) break;
      if (detailsRunning.has(name)) continue;
      detailsPending.delete(name);
      const board = currentBoards.get(name);
      if (!board?.on_board || board.lifecycle === "archived") continue;
      detailsRunning.add(name);
      const epoch = generation;
      void Promise.all([get<{ members: Member[] }>(`/v1/boards/${encodeURIComponent(name)}/members`), listTasks(name)]).then(([members, tasks]) => {
        if (!live || generation !== epoch || currentBoards.get(name)?.id !== board.id) return;
        detailsFailed.delete(name);
        detailsLoaded.set(name, board.id);
        setFacts((previous) => {
          const facts = new Map(previous.map((f) => [f.board.id, f]));
          facts.set(board.id, { board, members: members.members, tasks: tasks.tasks });
          return [...currentBoards.values()].flatMap((b) => facts.get(b.id) ?? []);
        });
      }, () => {
        if (!live || generation !== epoch || currentBoards.get(name)?.id !== board.id) return;
        detailsFailed.add(name);
        setFacts((previous) => previous.filter((f) => f.board.id !== board.id));
      }).finally(() => {
        detailsRunning.delete(name);
        if (!live) return;
        setUnavailable(detailsFailed.size);
        readDetails();
      });
    }
  };
  const refreshDetails = (name: string) => { detailsPending.add(name); readDetails(); };
  const loadAsks = coalesce(async (current) => {
    try {
      const questions = await get<AskList>("/v1/asks", { to_me: true, state: "open", limit: 200 });
      if (!current()) return;
      setAsks(orderedAsks(questions.asks));
      setMore(questions.more);
      problem("asks");
    } catch (e) { if (current()) problem("asks", e); }
  });
  const loadReplies = coalesce(async (current) => {
    try {
      const waitingReplies = await repliesWaiting(50);
      if (!current()) return;
      setReplies(waitingReplies); setReplied([]); setRepliesFailed(false);
    } catch { if (current()) setRepliesFailed(true); }
  });
  const loadPerson = coalesce(async (current) => {
    try {
      const person = await get<Me>("/v1/me");
      if (!current()) return;
      setMe(person.name);
      problem("person");
    } catch (e) { if (current()) problem("person", e); }
  });
  // Reconnecting may be the only indication that a private board vanished.
  // Discard the previous bodies before any of the new reads can fail or stall.
  const clearAccess = () => {
    generation++;
    detailsLoaded.clear();
    detailsFailed.clear();
    detailsPending.clear();
    currentBoards.clear();
    setFacts([]);
    setUnavailable(0);
    clearMessages();
  };
  const reread = () => { loadAsks(); loadReplies(); loadPerson(); refreshOnboarding(); };
  const index = boardIndex({
    progress: new ReadProgress(),
    rows: setBoards,
    mismatch: () => { clearAccess(); reread(); },
    error: (e) => problem("boards", e ?? undefined),
    replies: loadReplies,
    snapshot: (rows) => {
      const next = new Map(rows.filter((b) => b.on_board && b.lifecycle !== "archived").map((b) => [b.name, b]));
      if ([...currentBoards].some(([name, board]) => next.get(name)?.id !== board.id)) {
        clearAccess();
        reread();
      }
      currentBoards = next;
      setFacts((previous) => previous.filter((f) => currentBoards.get(f.board.name)?.id === f.board.id));
      for (const name of detailsFailed) if (!currentBoards.has(name)) detailsFailed.delete(name);
      setUnavailable(detailsFailed.size);
      for (const [name, board] of currentBoards) if (detailsLoaded.get(name) !== board.id) detailsPending.add(name);
      readDetails();
    },
  });
  const load = () => { loadAsks(); loadReplies(); index.refresh(); loadPerson(); };
  const reset = (id?: string) => {
    clearAccess();
    index.invalidate(id);
    reread();
  };
  load();
  const stop = follow({
    initial: index.initial,
    unread: index.unread,
    open: (reconnected) => { problem("stream"); if (reconnected) reset(); },
    head: (name, seq, id) => {
      const board = index.find(name);
      if (board && id && board.id !== id) { reset(board.id); return; }
      index.head(name, seq, id);
      if (board && id && board.head_seq >= seq) return;
      loadAsks(); loadReplies(); refreshDetails(name); refreshOnboarding();
    },
    presence: (p) => refreshDetails(p.board),
    unavailable: reset,
    error: (e) => { clearAccess(); setBoards([]); index.stop(); problem("stream", e); },
  });
  return {
    refresh: load,
    stop() { live = false; stop(); index.stop(); },
  };
}
