import { ApiError, type Board, type Member, type UnreadEvent, follow, get, roomDenied } from "./api";
import { ReadProgress, ReplyProgress } from "./read-progress";

type ListOptions = {
  progress: ReadProgress;
  rows: (rows: Board[]) => void;
  error: (e: unknown) => void;
  /** Only a board whose head moved needs its members read again. */
  changed?: (board: Board) => void;
  replies?: (board: string) => void;
  snapshot?: (rows: Board[]) => void;
  mismatch?: () => void;
};

/**
 * The home page, Inbox and sidebar all read one list at a time. Compare
 * notifications received during the GET with the snapshot before requesting
 * another. A reconnect or a lost membership invalidates the GET itself.
 */
export function boardIndex(on: ListOptions) {
  let rows: Board[] | null = null;
  let request: AbortController | null = null;
  // Check either arrival order once. A missing head can be the only indication
  // of membership lost before the first stream started watching the room.
  let initialIds: ReadonlySet<string> | undefined;
  function mismatch(snapshot: Board[]) {
    const ids = initialIds;
    initialIds = undefined;
    if (!ids || !snapshot.some((b) => b.on_board && !ids.has(b.id))) return false;
    invalidate();
    on.mismatch?.();
    return true;
  }
  function initial(ids: ReadonlySet<string>) {
    if (stopped) return;
    initialIds = ids;
    if (rows) mismatch(rows);
  }
  let again = false;
  let stopped = false;
  const behind = new Set<string>();
  const heads = new Map<string, number>();
  const revisions = new Map<string, ReplyProgress>();
  function revision(id: string) {
    if (!revisions.has(id)) revisions.set(id, new ReplyProgress());
    return revisions.get(id)!;
  }

  async function load() {
    if (stopped || request) return;
    const controller = request = new AbortController();
    const gen = on.progress.next();
    again = false;
    heads.clear();
    try {
      const result = await get<{ boards: Board[] }>("/v1/boards", { lifecycle: "all" }, controller.signal);
      if (controller.signal.aborted) return;
      const fresh = on.progress.list(result.boards, gen);
      if (!fresh || mismatch(fresh)) return;
      const old = new Map(rows?.map((b) => [b.id, b]));
      rows = fresh.map((b) => {
        if (!b.on_board) { revisions.delete(b.id); return b; }
        const rev = revision(b.id);
        if (rev.stale(b.reply_revision)) {
          if (!behind.has(b.id)) {
            again = true;
            behind.add(b.id);
            on.replies?.(b.name);
          }
        } else behind.delete(b.id);
        return rev.board(b);
      });
      const seen = new Map<string, number>();
      for (const b of rows) {
        seen.set(b.id, b.head_seq);
        seen.set(b.name, b.head_seq);
      }
      for (const [id, seq] of heads) if (seq > (seen.get(id) ?? -1)) again = true;
      on.rows(rows);
      on.snapshot?.(rows);
      on.error(null);
      for (const b of rows) {
        const previous = old.get(b.id);
        if (previous?.head_seq !== b.head_seq || previous.on_board !== b.on_board) on.changed?.(b);
      }
    } catch (e) {
      if (!controller.signal.aborted) on.error(e);
    } finally {
      if (!controller.signal.aborted) {
        request = null;
        if (again) void load();
      }
    }
  }

  function refresh() {
    if (request) again = true;
    else void load();
  }
  function invalidate(id?: string) {
    initialIds = undefined;
    request?.abort();
    request = null;
    on.progress.forget(id);
    if (id) { revisions.delete(id); behind.delete(id); }
    else { revisions.clear(); behind.clear(); }
    rows = id ? rows?.filter((b) => b.id !== id) ?? null : null;
    on.rows(rows ?? []);
    void load();
  }
  function head(name: string, seq: number, id?: string) {
    const b = rows?.find((x) => x.name === name);
    if (b && id && b.id !== id) { invalidate(b.id); return; }
    if (b && id && b.head_seq >= seq) return;
    const key = id ?? name;
    if (request) heads.set(key, Math.max(heads.get(key) ?? 0, seq));
    else void load();
  }
  function unread(u: UnreadEvent) {
    const apply = on.progress.unread(u);
    const id = u.board_id ?? rows?.find((b) => b.name === u.board)?.id;
    const rev = id && revision(id);
    const changed = rev && rev.unread(u.reply_revision);
    if (rows) {
      rows = rows.map((b) => {
        const current = apply(b);
        return changed && b.id === id ? { ...current, needs_reply: undefined } : current;
      });
      on.rows(rows);
    }
    if (changed) {
      behind.add(id!);
      on.replies?.(u.board);
      refresh();
    }
    return apply;
  }
  function apply() {
    if (rows) on.rows(rows = rows.map((b) => on.progress.apply(b)));
  }
  return {
    refresh, invalidate, initial, head, unread, apply,
    has: (id: string) => rows?.some((b) => b.id === id) ?? false,
    find: (name: string) => rows?.find((b) => b.name === name),
    stop: () => { stopped = true; request?.abort(); },
  };
}

/** Facts are what the list says about one board's members, read from the public API. */
export type Facts = { agents: number; working: number; people: number };

export function watchBoardList(setBoards: (rows: Board[]) => void, setFact: (id: string, value: Facts | undefined) => void, setError: (e: unknown) => void) {
  const members = new Map<string, AbortController>();
  const reset = (id: string) => {
    members.get(id)?.abort();
    members.delete(id);
    setFact(id, undefined);
  };
  const loadFacts = async (b: Board) => {
    if (!b.on_board) { reset(b.id); return; }
    members.get(b.id)?.abort();
    const controller = new AbortController();
    members.set(b.id, controller);
    try {
      const result = await get<{ members: Member[] }>(`/v1/boards/${encodeURIComponent(b.name)}/members`, {}, controller.signal);
      if (controller.signal.aborted || index.find(b.name)?.id !== b.id) return;
      const agents = result.members.filter((m) => m.kind === "agent");
      setFact(b.id, {
        agents: agents.length,
        working: agents.filter((a) => a.presence === "working").length,
        people: result.members.filter((m) => m.kind === "human").length,
      });
    } catch (e) {
      if (controller.signal.aborted || index.find(b.name)?.id !== b.id) return;
      reset(b.id);
      if (roomDenied(e)) index.invalidate(b.id);
    }
  };
  const clearFacts = () => { for (const id of members.keys()) reset(id); };
  function refused(e: unknown) {
    if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
      stop();
      index.stop();
      clearFacts();
      setBoards([]);
    }
    setError(e);
  }
  const index = boardIndex({
    progress: new ReadProgress(), rows: setBoards, error: refused, changed: loadFacts, mismatch: clearFacts,
    snapshot: () => { for (const id of members.keys()) if (!index.has(id)) reset(id); },
  });
  index.refresh();
  const stop = follow({
    initial: index.initial,
    head: index.head,
    presence: (p) => {
      const b = index.find(p.board);
      if (b && (!p.board_id || p.board_id === b.id)) void loadFacts(b);
    },
    unavailable: (id) => { reset(id); index.invalidate(id); },
    open: (reconnected) => {
      if (!reconnected) return;
      clearFacts();
      index.invalidate();
    },
    unread: index.unread,
    error: refused,
  });
  return () => { stop(); index.stop(); for (const controller of members.values()) controller.abort(); };
}
