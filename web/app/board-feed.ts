import {
  ApiError,
  type Board,
  type BoardEvent,
  type EventPage,
  type Me,
  type Member,
  type Message,
  type MessagePage,
  type PresenceEvent,
  type ReplyPage,
  type ReadPosition,
  markMessageRead,
  roomDenied,
  session,
  ackBoard,
  follow,
  get,
} from "./api";
import { boardIndex } from "./board-index";
import { ReadProgress, ReplyProgress } from "./read-progress";
import { type RecordCheck, boardAudit, EVENT_PAGE } from "./board-audit";

const PAGE = 50;

/** Filter narrows the timeline with the API's own filters, so paging stays correct. */
export type Filter = { from?: string; role?: string; toMe?: boolean; task?: string };

export function filterActive(f: Filter): boolean {
  return !!(f.from || f.role || f.toMe || f.task);
}

function filterQuery(f: Filter) {
  return { from: f.from, role: f.role, to_me: f.toMe, task: f.task };
}

export type BoardState = {
  /** accessEpoch also changes on reconnection, to discard pending navigation. */
  accessEpoch: number;
  pinRevision: number;
  /** A discovery request can establish loss of membership before the stream recovers. */
  accessError: (e: unknown, boardId: string) => void;
  /** membership changes only when the old view must be discarded. */
  membership: number;
  board: Board | null;
  boards: Board[] | null;
  members: Member[] | null;
  /** me is the person this browser acts as. */
  me: Me | null;
  /** messages is the newest stretch of the timeline, unfiltered, oldest first. */
  messages: Message[] | null;
  /** shown is what the timeline shows: messages, or the filter's matches. */
  shown: Message[] | null;
  /** earlierBefore bounds the loaded pages, excluding individual rows opened from links. */
  earlierBefore: number | null;
  events: BoardEvent[];
  record: RecordCheck;
  /**
   * known is every message loaded, oldest first: the timeline, the filter's matches, and
   * the threads read for replies whose first message is older than what is loaded.
   */
  known: Message[];
  /** rootless holds the thread roots this reader can't read, so their replies stand alone. */
  rootless: Set<string>;
  /** toMe holds the ids of loaded messages addressed to the person. */
  toMe: Set<string>;
  /** gone is true once the board, read again after a board_unavailable hint, is no longer open to the person. */
  gone: boolean;
  error: unknown;
  loadEarlier: () => void;
  loadMessage: (id: string, seq: number, boardId?: string) => Promise<void>;
  refresh: () => void;
  /** replace refreshes a loaded message after a reaction or deletion. */
  replace: (m: Message) => void;
  /** ack marks the board read up to seq for the person: call it only for what they saw. */
  ack: (seq: number) => void;
  /** ackOne acknowledges one displayed message without reading a gap above it. */
  ackOne: (id: string) => Promise<void>;
  /**
   * markAllRead moves the person's read position on b to its newest message as the page
   * knows it now, so whatever arrives after the click stays unread.
   */
  markAllRead: (b: Board) => Promise<void>;
  /** activity changes when the board moves or one of the person's agents reads it, so receipts can be read again. */
  activity: number;
  /** readFrom is the person's read position when the page opened, read before it could acknowledge anything. */
  readFrom: number | null;
  /** firstUnread is the first message after the opening cursor, including unloaded messages. */
  firstUnread: number | null;
};

/** updatesMessage events are reflected on their original row. */
function updatesMessage(e: BoardEvent): boolean {
  return e.type === "message.deleted" || e.type === "reaction.added" || e.type === "reaction.removed";
}

type Page = { messages: Message[]; prevBefore: number | null; newest: number };
type Actions = "accessError" | "loadEarlier" | "loadMessage" | "refresh" | "replace" | "ack" | "ackOne" | "markAllRead";
type State = Omit<BoardState, Actions>;

export function initialState(): State {
  return {
    board: null, boards: null, members: null, me: null, messages: null, shown: null, earlierBefore: null,
    events: [], record: { state: "checking" }, known: [], rootless: new Set(), toMe: new Set(), gone: false,
    error: null, activity: 0, readFrom: null, firstUnread: null, accessEpoch: 0, membership: 0, pinRevision: 0,
  };
}

/** withPresence is the member with the fields a presence event carries. */
function withPresence(m: Member, p: PresenceEvent): Member {
  return { ...m, presence: p.presence, presence_since: p.presence_since, ...(p.delivery !== undefined && { delivery: p.delivery }), ...(p.state !== undefined && { state: p.state }), ...(p.line !== undefined && { line: p.line }), delivery_warning: p.delivery_warning };
}

/** A single reader owns a cursor. Signals during a read request one further pass. */
function reader(signal: AbortSignal, read: () => Promise<void>, failed: (e: unknown) => void) {
  let running = false;
  let pending = false;
  async function run() {
    pending = true;
    if (running) return;
    running = true;
    try {
      while (pending && !signal.aborted) {
        pending = false;
        await read();
      }
    } catch (e) {
      if (!signal.aborted) failed(e);
    } finally { running = false; }
  }
  return () => { void run(); };
}

function merge(old: Message[], added: Message[]) {
  const rows = new Map(old.map((m) => [m.id, m]));
  for (const m of added) if (!rows.has(m.id)) rows.set(m.id, m);
  return [...rows.values()].sort((a, b) => a.seq - b.seq);
}

function pageOf(page: MessagePage): Page {
  return { messages: page.messages, prevBefore: page.prev_before, newest: page.messages.at(-1)?.seq ?? 0 };
}

/** One subscription belongs to a single browser session and board name. */
export function openBoard(name: string, publish: (state: State) => void) {
  const path = `/v1/boards/${encodeURIComponent(name)}`;
  const progress = new ReadProgress();
  const person = session()?.person.id;
  const heads = new Map<string, number>();
  let state = initialState();
  let active = new AbortController();
  let stopped = false;
  let ready = false;
  let openingIds: ReadonlySet<string> | undefined;
  let member: string | undefined;
  let target = 0;
  let projected = 0;
  // Advance before refreshing affected rows. A page already in flight
  // must not introduce another copy of a row those events changed.
  let rowVersion = 0;
  let acked = 0;
  let audit: ReturnType<typeof boardAudit> | undefined;
  let replies = new ReplyProgress();
  let olderDismissals = false;
  let personalRevision: number | undefined;
  let retry: ReturnType<typeof setTimeout> | undefined;
  let base: Page | null = null;
  let filtered: Page | null = null;
  let extra: Message[] = [];
  let filter: Filter | null = null;
  let dismissed = new Set<string>();
  const requested = new Set<string>();
  const refreshIds = new Set<string>();
  const paging = new Set<Page>();
  const presence = new Map<string, PresenceEvent>();
  const nothing = () => {};
  let deliver = nothing, changes = nothing, metadata = nothing, mine = nothing, matches = nothing;

  function set(patch: Partial<State>) {
    if (stopped) return;
    state = { ...state, ...patch };
    publish(state);
  }
  function activity() { set({ activity: state.activity + 1 }); }
  function display() {
    const view = filter ? filtered : base;
    const all = new Map<string, Message>();
    for (const m of [...extra, ...(filtered?.messages ?? []), ...(base?.messages ?? [])]) {
      if (m.reply_dismissed) dismissed.add(m.id);
      all.set(m.id, dismissed.has(m.id) ? { ...m, reply_dismissed: true } : m);
    }
    const known = [...all.values()].sort((a, b) => a.seq - b.seq);
    set({ messages: base?.messages ?? null, shown: view?.messages ?? null, earlierBefore: view?.prevBefore ?? null, known });
    for (const m of known) {
      if (m.thread_root && !all.has(m.thread_root) && !requested.has(m.thread_root)) {
        requested.add(m.thread_root);
        void readThread(m.thread_root, active.signal);
      }
    }
  }

  // An old thread, jump or history page cannot replace a row refreshed by
  // a newer event. Newly discovered rows need rereading if a change raced
  // their request. A deleted row stays deleted.
  function applyRows(changes: Map<string, Message | null>) {
    function swap(rows: Message[]) {
      return rows.flatMap((m) => {
        const updated = changes.get(m.id);
        if (updated === null) return [];
        return updated && updated.seq === m.seq && !m.deleted ? updated : m;
      });
    }
    if (base) base.messages = swap(base.messages);
    if (filtered) filtered.messages = swap(filtered.messages);
    extra = swap(extra);
    display();
  }
  // A dismissal changes no public event. Include its personal revision
  // whenever a page might add rows that readMine could not yet see.
  function watchPage() {
    const version = rowVersion;
    const revision = personalRevision;
    return () => version !== rowVersion || revision !== personalRevision;
  }
  function noteRevision(revision?: number, changed = false) {
    if (revision === undefined || (personalRevision !== undefined && revision <= personalRevision)) return;
    const advancing = changed || personalRevision !== undefined;
    personalRevision = revision;
    if (advancing) {
      olderDismissals = true;
      if (ready) mine();
    }
  }

  async function readThread(root: string, signal: AbortSignal) {
    try {
      const afterRows: Message[] = [];
      let after = 0;
      const stale = watchPage();
      do {
        const page = await get<ReplyPage>(`/v1/messages/${encodeURIComponent(root)}/replies`, { after, limit: 200 }, signal);
        if (signal.aborted) return;
        if (!after && page.root) afterRows.push(page.root);
        afterRows.push(...page.replies);
        after = page.next_after ?? 0;
      } while (after);
      if (stale()) { void readThread(root, signal); return; }
      extra = merge(extra, afterRows);
      if (!afterRows.some((m) => m.id === root)) set({ rootless: new Set([...state.rootless, root]) });
    } catch (e) {
      if (signal.aborted) return;
      if (e instanceof ApiError && e.status === 401) { failed(e); return; }
      set({ rootless: new Set([...state.rootless, root]) });
    }
    display();
  }

  function denied(e: unknown) {
    if (!(e instanceof ApiError) || ![401, 403, 404].includes(e.status)) return false;
    if (["member_not_found", "role_not_found", "task_not_found", "message_not_found"].includes(e.code)) return false;
    if (!active.signal.aborted) {
      const id = state.board?.id;
      discard(true);
      if (id) index.invalidate(id);
      if (e.status === 401) set({ error: e });
    }
    return true;
  }
  function failed(e: unknown) {
    if (stopped || denied(e)) return;
    set({ error: e });
    if (retry) return;
    retry = setTimeout(() => {
      retry = undefined;
      if (ready) { refresh(); changes(); }
      else start(false);
    }, 1000);
  }
  function pause() {
    ready = false;
    active.abort();
    audit?.pause();
    clearTimeout(retry);
    retry = undefined;
    paging.clear();
    requested.clear();
    presence.clear();
  }
  function discard(gone: boolean) {
    pause();
    const id = state.board?.id;
    if (id) { progress.forget(id); heads.delete(id); }
    openingIds = undefined;
    member = undefined;
    refreshIds.clear();
    base = filtered = null;
    extra = [];
    projected = target = acked = 0;
    audit = undefined;
    replies = new ReplyProgress();
    personalRevision = undefined;
    olderDismissals = false;
    dismissed = new Set();
    filter = null;
    set({
      ...initialState(), gone, boards: state.boards?.filter((b) => b.id !== id) ?? null,
      accessEpoch: state.accessEpoch + 1, membership: state.membership + 1, activity: state.activity + 1,
    });
  }
  function reset() {
    discard(false);
    start(false);
  }

  function through(seq: number) {
    target = Math.max(target, seq);
    if (!ready) return;
    audit?.through(target);
    deliver();
    matches();
    changes();
    mine();
  }
  function refresh() {
    if (stopped || !ready) return;
    metadata();
    deliver();
    matches();
    mine();
    index.refresh();
  }

  function checkBoard(board: Board) {
    if (!board.on_board || board.name !== name) { discard(true); return false; }
    if (state.board && state.board.id !== board.id) { reset(); return false; }
    return true;
  }
  function observe(board: Board, gen: number) {
    noteRevision(board.reply_revision);
    const stale = replies.stale(board.reply_revision);
    set({ board: replies.board(progress.board(board, gen)), error: null });
    index.apply();
    if (stale) {
      olderDismissals = true;
      if (ready) mine();
    }
  }

  // Check each response. Promise.all can reject on an unrelated failure
  // before the server tells us that we lost access to this room.
  function guard<T>(request: Promise<T>, signal: AbortSignal) {
    return request.catch((e) => {
      if (!signal.aborted) denied(e);
      throw e;
    });
  }

  /** Refresh rights and membership independently of both messages and the log. */
  async function details(signal: AbortSignal) {
    const gen = progress.next();
    presence.clear();
    const [board, who, m] = await Promise.all([
      guard(get<Board>(path, {}, signal), signal),
      guard(get<Me>("/v1/me", {}, signal), signal),
      guard(get<{ members: Member[] }>(`${path}/members`, {}, signal), signal),
    ]);
    if (signal.aborted || !checkBoard(board)) return;
    const self = m.members.find((x) => x.kind === "human" && x.name === who.name);
    if ((person && who.id !== person) || (state.me && who.id !== state.me.id)) { discard(true); return; }
    const identity = self && `${self.id}/${self.joined_at}`;
    if (member && identity !== member) { reset(); return; }
    member = identity;
    set({
      me: who,
      members: m.members.map((x) => {
        const p = presence.get(x.name);
        return p && (!p.member_id || p.member_id === x.id) ? withPresence(x, p) : x;
      }),
    });
    observe(board, gen);
    if (board.head_seq > target) through(board.head_seq);
  }

  async function readMine(signal: AbortSignal) {
    const refreshOlder = olderDismissals;
    const revision = personalRevision;
    const query = { to_me: true, newest: true, limit: PAGE };
    const page = await get<MessagePage>(`${path}/messages`, query, signal);
    if (signal.aborted) return;
    if (revision !== personalRevision) { mine(); return; }
    set({ toMe: new Set(page.messages.map((m) => m.id)) });
    noteDismissals(page.messages);
    if (!refreshOlder) return;
    let before = page.prev_before;
    for (const m of [...state.known].reverse()) {
      if (before === null) break;
      if (m.seq >= before || m.reply_dismissed !== false || dismissed.has(m.id)) continue;
      const older = await get<MessagePage>(`${path}/messages`, { ...query, before: m.seq + 1 }, signal);
      if (signal.aborted) return;
      if (revision !== personalRevision) { mine(); return; }
      noteDismissals(older.messages);
      before = older.prev_before;
    }
    olderDismissals = false;
  }
  function noteDismissals(rows: Message[]) {
    const size = dismissed.size;
    for (const row of rows) if (row.reply_dismissed) dismissed.add(row.id);
    if (dismissed.size !== size) display();
  }

  async function readAfter(page: Page, signal: AbortSignal, f: Filter | null) {
    for (;;) {
      const after = page.newest;
      const stale = watchPage();
      const result = await get<MessagePage>(`${path}/messages`, { ...(f && filterQuery(f)), after, limit: PAGE }, signal);
      if (signal.aborted || (f && f !== filter)) return;
      if (stale() && result.messages.length > 0) continue;
      const last = result.messages.at(-1);
      if (!last || last.seq <= after) return;
      page.newest = last.seq;
      page.messages = merge(page.messages, result.messages);
      display();
      if (result.next_after === null) return;
    }
  }

  async function readMatches(signal: AbortSignal) {
    const f = filter;
    if (!f) return;
    if (filtered) { await readAfter(filtered, signal, f); return; }
    const stale = watchPage();
    const page = await get<MessagePage>(`${path}/messages`, { ...filterQuery(f), newest: true, limit: PAGE }, signal);
    if (signal.aborted || filter !== f) return;
    if (stale()) { matches(); return; }
    filtered = pageOf(page);
    display();
  }

  async function loadEarlier() {
    const signal = active.signal;
    const f = filter;
    const page = f ? filtered : base;
    if (!page || page.prevBefore === null || paging.has(page) || !ready) return;
    paging.add(page);
    try {
      for (;;) {
        const stale = watchPage();
        const older = await get<MessagePage>(`${path}/messages`, {
          ...(f && filterQuery(f)), before: page.prevBefore, newest: true, limit: PAGE,
        }, signal);
        if (signal.aborted || f !== filter) return;
        if (stale()) continue;
        page.messages = merge(page.messages, older.messages);
        page.prevBefore = older.prev_before;
        display();
        return;
      }
    } catch (e) { if (!signal.aborted) failed(e); }
    finally { paging.delete(page); }
  }
  async function loadMessage(id: string, seq: number, boardId?: string) {
    const unavailable = () => new ApiError(404, "message_not_found", "This message is no longer available on the board.", "Open it from the Inbox again.");
    if (!ready || !id || !Number.isSafeInteger(seq) || seq < 1 || (boardId !== undefined && boardId !== state.board?.id)) throw unavailable();
    const signal = active.signal;
    for (;;) {
      const stale = watchPage();
      let page: MessagePage;
      try {
        page = await get<MessagePage>(`${path}/messages`, { after: seq - 1, before: seq + 1, limit: 1 }, signal);
      } catch (e) { if (!signal.aborted) denied(e); throw e; }
      signal.throwIfAborted();
      if (stale()) continue;
      const m = page.messages.find((x) => x.id === id && x.seq === seq);
      if (!m || !base || m.deleted || (m.board && m.board !== name)) throw unavailable();
      base.messages = merge(base.messages, [m]);
      display();
      return;
    }
  }

  // Only this reader projects changes to rows already on screen. The
  // historical verifier never replaces message content or permissions.
  async function project(signal: AbortSignal) {
    // A reply to a reaction write is the row as it was at commit. A newer
    // reply, rename or reaction can already have changed it. Read it again
    // in the same queue as updates from the log.
    if (refreshIds.size) {
      const ids = new Set(refreshIds);
      refreshIds.clear();
      rowVersion++;
      try {
        await refreshRows(state.known.filter((m) => ids.has(m.id)), signal);
      } catch (e) {
        if (!signal.aborted) for (const id of ids) refreshIds.add(id);
        throw e;
      }
      if (signal.aborted) return;
    }
    while (projected < target) {
      const page = await get<EventPage>(`${path}/events`, { after: projected, limit: EVENT_PAGE }, signal);
      if (signal.aborted) return;
      if (!page.events.length) return;
      const ids = new Set<string>();
      let pinsChanged = false;
      let rename = false;
      let hidden = false;
      let last = projected;
      for (const e of page.events) {
        if (e.board_id !== state.board?.id) { discard(true); return; }
        if (e.seq !== last + 1) return;
        last = e.seq;
        const data = e.data as {
          message_id?: string; reply_to?: string; answer?: { ask_id?: string }; person_id?: string;
        } | undefined;
        if (["person.left", "person.added", "person.removed"].includes(e.type) &&
            (!data?.person_id || data.person_id === state.me?.id)) {
          reset();
          return;
        }
        if (e.type === "person.renamed" || e.type === "agent.renamed") rename = true;
        if (e.data_withheld || !e.data) hidden = true;
        if (["message.pinned", "message.unpinned", "message.deleted"].includes(e.type)) pinsChanged = true;
        if (updatesMessage(e) && data?.message_id) ids.add(data.message_id);
        if (e.type === "message.posted") {
          if (data?.reply_to) ids.add(data.reply_to);
          if (data?.answer?.ask_id) ids.add(data.answer.ask_id);
        }
      }
      if (pinsChanged) set({ pinRevision: state.pinRevision + 1 });
      if (ids.size || rename || hidden) rowVersion++;
      const rows = state.known.filter((m) =>
        ids.has(m.id) || rename || (hidden && (m.private_ask || m.can_delete)) ||
        (m.private_ask && !m.thread_root && (!m.ask || m.ask.state === "open")));
      await refreshRows(rows, signal);
      if (signal.aborted) return;
      projected = last;
      if (page.next_after === null) return;
    }
  }

  async function refreshRows(rows: Message[], signal: AbortSignal) {
    // A rename can touch every loaded author. Read at most one page per
    // stretch, never the history between two isolated links.
    const at = rowVersion;
    for (let i = 0; i < rows.length; ) {
      const first = rows[i].seq;
      const start = i;
      while (i < rows.length && rows[i].seq < first + PAGE) i++;
      const page = await get<MessagePage>(`${path}/messages`, { after: first - 1, before: rows[i - 1].seq + 1, limit: PAGE }, signal);
      if (signal.aborted || at !== rowVersion) return;
      const batch = new Map<string, Message | null>();
      for (const m of rows.slice(start, i)) {
        const updated = page.messages.find((x) => x.id === m.id && x.seq === m.seq);
        batch.set(m.id, updated ?? null);
      }
      applyRows(batch);
    }
  }

  function start(reconnecting: boolean) {
    pause();
    active = new AbortController();
    const signal = active.signal;
    if (reconnecting) {
      olderDismissals = true;
      acked = 0;
      set({ accessEpoch: state.accessEpoch + 1 });
    }
    deliver = reader(signal, () => readAfter(base!, signal, null), failed);
    changes = reader(signal, () => project(signal), failed);
    matches = reader(signal, () => readMatches(signal), failed);
    metadata = reader(signal, () => details(signal), failed);
    mine = reader(signal, () => readMine(signal), failed);
    void open(signal).catch((e) => { if (!signal.aborted) failed(e); });
  }

  async function open(signal: AbortSignal) {
    // Choose the starting point before asking for the page. A deletion
    // between those two reads is covered by the changes after that point.
    if (!base) {
      const gen = progress.next();
      const first = await get<Board>(path, {}, signal);
      if (signal.aborted || !checkBoard(first)) return;
      noteRevision(first.reply_revision);
      projected = first.head_seq;
      const [page, who] = await Promise.all([
        guard(get<MessagePage>(`${path}/messages`, { newest: true, limit: PAGE }, signal), signal),
        guard(get<Me>("/v1/me", {}, signal), signal),
      ]);
      if (signal.aborted) return;
      if (person && who.id !== person) { discard(true); return; }
      // Checking coverage after the page prevents an empty first-unread
      // answer from hiding a concurrent post on that page.
      const unread = await get<MessagePage>(`${path}/messages`, { after: first.read_up_to ?? 0, limit: 1 }, signal);
      if (signal.aborted) return;
      // The list may still be unavailable. Reconcile this independent
      // request with the first stream before displaying any messages.
      if (openingIds && !openingIds.has(first.id)) { reset(); return; }
      openingIds = undefined;
      observe(first, gen);
      set({ me: who, readFrom: first.read_up_to ?? 0, firstUnread: unread.messages[0]?.seq ?? 0 });
      base = pageOf(page);
      display();
      metadata();
    } else {
      await details(signal);
      if (signal.aborted) return;
      display();
      // A private question can reach its deadline without a new event.
      for (const m of state.known) if (m.private_ask && !m.thread_root) refreshIds.add(m.id);
    }
    const board = state.board!;
    ready = true;
    audit ??= boardAudit(board.id, path, (record, events) => {
      const shown = events?.filter((e) => e.type !== "message.posted" && !e.type.startsWith("joincode.") && !updatesMessage(e));
      set({ record, ...(shown?.length && { events: [...state.events, ...shown] }) });
    }, denied);
    through(Math.max(board.head_seq, heads.get(board.id) ?? 0));
    activity();
  }

  const index = boardIndex({
    progress, rows: (boards) => set({ boards }),
    mismatch: reset,
    error: (e) => { if (e && !denied(e)) set({ error: e }); },
    snapshot: (boards) => {
      const here = boards.find((b) => b.name === name);
      if (state.board) {
        if (here) {
          if (checkBoard(here)) noteRevision(here.reply_revision);
        }
        else discard(true);
      }
    },
  });
  index.refresh();
  start(false);
  const stop = follow({
    initial: (ids) => {
      if (state.board) {
        if (!ids.has(state.board.id)) reset();
      } else openingIds = ids;
      index.initial(ids);
    },
    open: (reconnected) => {
      openingIds = undefined;
      if (!reconnected) return;
      heads.clear();
      index.invalidate();
      if (!state.gone) start(true);
    },
    head: (board, seq, id) => {
      if (id) heads.set(id, Math.max(heads.get(id) ?? 0, seq));
      index.head(board, seq, id);
      if (board !== name) return;
      if (state.gone || (state.board && id && state.board.id !== id)) { reset(); return; }
      if (!ready) {
        target = Math.max(target, seq);
        return;
      }
      if (id && seq <= target) return;
      through(seq);
      metadata();
      activity();
    },
    unread: (u) => {
      const apply = index.unread(u);
      if (u.board !== name || (u.board_id && state.board && u.board_id !== state.board.id)) return;
      const changed = replies.unread(u.reply_revision);
      noteRevision(u.reply_revision, changed);
      if (state.board) {
        const b = apply(state.board);
        set({ board: changed ? { ...b, needs_reply: undefined } : b });
      }
      if (changed && ready) metadata();
      activity();
    },
    read: (r) => { if (r.board === name) activity(); },
    presence: (p) => {
      if (p.board !== name || (p.board_id && state.board && p.board_id !== state.board.id)) return;
      presence.set(p.agent, p);
      set({ members: state.members?.map((m) => m.name === p.agent && (!p.member_id || m.id === p.member_id) ? withPresence(m, p) : m) ?? null });
    },
    unavailable: (id) => {
      if (!index.has(id) && state.board && state.board.id !== id) return;
      heads.delete(id);
      index.invalidate(id);
      if (!state.board || id === state.board.id) reset();
    },
    error: failed,
  });

  function applyPosition(id: string, gen: number, r: ReadPosition) {
    progress.note(id, gen, r.read_up_to, r.unread);
    index.apply();
    if (state.board?.id === id) set({ board: progress.apply(state.board) });
  }
  async function ackOne(message: string) {
    const signal = active.signal;
    const id = state.board?.id;
    if (!ready || !id) return;
    const gen = progress.next();
    const r = await markMessageRead(message).catch((e) => {
      if (!signal.aborted) denied(e);
      throw e;
    });
    if (signal.aborted || r.board !== name) return;
    applyPosition(id, gen, r);
    activity();
  }
  function ack(seq: number) {
    const signal = active.signal;
    const id = state.board?.id;
    if (!id || !ready || seq <= acked || (state.board?.read_up_to ?? 0) >= seq) return;
    acked = seq;
    const gen = progress.next();
    ackBoard(name, seq).then((r) => {
      if (!signal.aborted) applyPosition(id, gen, r);
    }, (e) => {
      if (signal.aborted) return;
      denied(e);
      acked = 0;
    });
  }
  async function markAllRead(b: Board) {
    const signal = active.signal;
    const here = b.id === state.board?.id;
    const upTo = Math.max(b.head_seq, heads.get(b.id) ?? 0, here ? base?.newest ?? 0 : 0);
    if (!ready || upTo <= (b.read_up_to ?? 0)) return;
    const gen = progress.next();
    const r = await ackBoard(b.name, upTo).catch((e) => {
      if (!signal.aborted && here) denied(e);
      throw e;
    });
    if (signal.aborted || (!here && index.find(b.name)?.id !== b.id)) return;
    applyPosition(b.id, gen, r);
    if (!here) return;
    acked = Math.max(acked, r.read_up_to);
    set({ readFrom: Math.max(state.readFrom ?? 0, r.read_up_to), firstUnread: 0 });
    activity();
  }
  return {
    ack, ackOne, markAllRead, loadMessage, loadEarlier, refresh,
    accessError: (e: unknown, boardId: string, epoch: number) => {
      if (stopped || state.accessEpoch !== epoch || state.board?.id !== boardId) return;
      if (roomDenied(e) || (e instanceof ApiError && e.status === 401)) denied(e);
    },
    replace: (m: Message, epoch: number) => {
      if (state.accessEpoch !== epoch || !ready) return;
      if (m.deleted) { applyRows(new Map([[m.id, m]])); return; }
      refreshIds.add(m.id);
      changes();
    },
    dismiss: (id: string) => { dismissed.add(id); display(); index.refresh(); },
    filter: (f: Filter) => {
      filter = filterActive(f) ? f : null;
      filtered = null;
      display();
      if (ready && filter) matches();
    },
    stop: () => { stopped = true; pause(); stop(); index.stop(); },
  };
}
