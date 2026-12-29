import { type AskList, type Board, type Me, type Member, type Message, type RepliesWaiting, type TaskList, follow, get, repliesWaiting, roomDenied, session } from "./api";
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
  let personId = session()?.person.id;
  let verified = false;
  let listed = false;
  let firstBoards: ReadonlyMap<string, string> | undefined;
  const earlyQuestions = new Map<string, string>();
  let pendingBoards: Board[] | undefined;
  let pendingAsks: AskList | undefined;
  let pendingReplies: RepliesWaiting | undefined;
  let pendingOnboarding = false;
  let access = new AbortController();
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
    if (!live || !verified || !listed) return;
    for (const name of detailsPending) {
      if (detailsRunning.size >= 3) break;
      if (detailsRunning.has(name)) continue;
      detailsPending.delete(name);
      const board = currentBoards.get(name);
      if (!board?.on_board || board.lifecycle === "archived") continue;
      detailsRunning.add(name);
      const epoch = generation;
      const path = `/v1/boards/${encodeURIComponent(name)}`;
      // Each request can prove membership was lost even after its sibling
      // already rejected the combined read with a transient error.
      const refused = (e: unknown): never => {
        if (live && generation === epoch && currentBoards.get(name)?.id === board.id && roomDenied(e)) reset(board.id);
        throw e;
      };
      void Promise.all([
        get<{ members: Member[] }>(`${path}/members`, {}, access.signal).catch(refused),
        get<TaskList>(`${path}/tasks`, { state: "all", limit: 200 }, access.signal).catch(refused),
      ]).then(([members, tasks]) => {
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
        if (!live || generation !== epoch) return;
        detailsRunning.delete(name);
        setUnavailable(detailsFailed.size);
        readDetails();
      });
    }
  };
  const refreshDetails = (name: string) => { detailsPending.add(name); readDetails(); };
  // A list can be empty, or still in flight. Only the former rules out
  // every row. Aggregate reads may describe membership before a revocation.
  const allowed = (m: Message) => !!m.board && currentBoards.has(m.board);
  const publish = () => {
    if (!verified) return;
    if (!listed) {
      // The completed opening stream is also an authorized membership
      // snapshot. An incomplete stream or a missing room cannot release asks.
      const first = firstBoards;
      if (first && pendingAsks) {
        for (const m of pendingAsks.asks) {
          const id = m.board && first.get(m.board);
          if (!id || !m.board) return;
          earlyQuestions.set(m.board, id);
        }
        setAsks(orderedAsks(pendingAsks.asks));
        setMore(pendingAsks.more);
        pendingAsks = undefined;
      }
      return;
    }
    if (pendingBoards) {
      setBoards(pendingBoards);
      pendingBoards = undefined;
      setFacts((previous) => previous.filter((f) => currentBoards.get(f.board.name)?.id === f.board.id));
      for (const name of detailsFailed) if (!currentBoards.has(name)) detailsFailed.delete(name);
      setUnavailable(detailsFailed.size);
      for (const [name, board] of currentBoards) if (detailsLoaded.get(name) !== board.id) detailsPending.add(name);
      readDetails();
    }
    if (pendingAsks) {
      const questions = pendingAsks.asks.filter(allowed);
      setAsks(orderedAsks(questions));
      setMore(questions.length === pendingAsks.asks.length && pendingAsks.more);
      pendingAsks = undefined;
    }
    if (pendingReplies) {
      const messages = pendingReplies.messages.filter(allowed);
      setReplies(messages.length === pendingReplies.messages.length ? pendingReplies : { messages, count: messages.length, more: false });
      setReplied([]); setRepliesFailed(false);
      pendingReplies = undefined;
    }
    if (pendingOnboarding) { pendingOnboarding = false; refreshOnboarding(); }
  };
  const loadAsks = coalesce(async (current) => {
    try {
      const questions = await get<AskList>("/v1/asks", { to_me: true, state: "open", limit: 200 });
      if (!current()) return;
      pendingAsks = questions;
      publish();
      problem("asks");
    } catch (e) { if (current()) problem("asks", e); }
  });
  const loadReplies = coalesce(async (current) => {
    try {
      const waitingReplies = await repliesWaiting(50);
      if (!current()) return;
      pendingReplies = waitingReplies;
      publish();
    } catch { if (current()) setRepliesFailed(true); }
  });
  const loadPerson = coalesce(async (current) => {
    try {
      const person = await get<Me>("/v1/me");
      if (!current()) return;
      if (!person.id || (personId && person.id !== personId)) {
        clearAccess();
        setMe("");
        live = false;
        index.stop();
        stop();
        window.location.reload();
        return;
      }
      personId = person.id;
      verified = true;
      setMe(person.name);
      publish();
      problem("person");
    } catch (e) { if (current()) problem("person", e); }
  });
  // Reconnecting may be the only indication that a private board vanished.
  // Discard the previous bodies before any of the new reads can fail or stall.
  const clearAccess = () => {
    generation++;
    firstBoards = undefined;
    earlyQuestions.clear();
    access.abort();
    access = new AbortController();
    verified = listed = false;
    pendingAsks = pendingReplies = pendingBoards = undefined;
    pendingOnboarding = false;
    detailsRunning.clear();
    detailsLoaded.clear();
    detailsFailed.clear();
    detailsPending.clear();
    currentBoards.clear();
    setBoards([]);
    setFacts([]);
    setUnavailable(0);
    clearMessages();
  };
  const reread = () => { pendingOnboarding = true; loadAsks(); loadReplies(); loadPerson(); };
  const index = boardIndex({
    progress: new ReadProgress(),
    mismatch: () => { clearAccess(); reread(); },
    rows: (rows) => {
      if (verified && listed) setBoards(rows);
      else if (pendingBoards) pendingBoards = rows;
    },
    error: (e) => problem("boards", e ?? undefined),
    replies: loadReplies,
    snapshot: (rows) => {
      const next = new Map(rows.filter((b) => b.on_board && b.lifecycle !== "archived").map((b) => [b.name, b]));
      firstBoards = undefined;
      const lost = [...earlyQuestions].some(([name, id]) => next.get(name)?.id !== id);
      earlyQuestions.clear();
      if (lost || [...currentBoards].some(([name, board]) => next.get(name)?.id !== board.id)) {
        clearAccess();
        reread();
      }
      currentBoards = next;
      listed = true;
      pendingBoards = rows;
      publish();
    },
  });
  const load = () => {
    if (!live) return;
    verified = listed = false;
    loadAsks(); loadReplies(); index.refresh(); loadPerson();
  };
  const reset = (id?: string) => {
    clearAccess();
    index.invalidate(id);
    reread();
  };
  load();
  const stop = follow({
    initial: (ids, names) => {
      if (!listed) firstBoards = names;
      index.initial(ids);
      publish();
    },
    unread: index.unread,
    open: (reconnected) => { problem("stream"); if (reconnected) reset(); },
    head: (name, seq, id) => {
      const board = index.find(name);
      if (board && id && board.id !== id) { reset(board.id); return; }
      index.head(name, seq, id);
      if (board && id && board.head_seq >= seq) return;
      loadAsks(); loadReplies(); refreshDetails(name);
      pendingOnboarding = true; publish();
    },
    presence: (p) => refreshDetails(p.board),
    unavailable: reset,
    error: (e) => { clearAccess(); index.stop(); problem("stream", e); },
  });
  return {
    refresh: load,
    stop() { live = false; access.abort(); stop(); index.stop(); },
  };
}
