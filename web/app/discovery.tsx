"use client";

import { ArrowRight, Search, X } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { type Board, type SearchHit, type EventPage, ApiError, get, messageLink, searchMessages } from "./api";
import { Problem } from "./chrome";

export function DiscoveryDialog({ title, children, close }: { title: string; children: ReactNode; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const node = ref.current!;
    node.showModal();
    node.querySelector("input")?.focus();
    return () => node.close();
  }, []);
  return (
    <dialog ref={ref} aria-label={title} onCancel={close}
      onClick={(event) => { if (event.target === event.currentTarget) close(); }}
      className="m-auto max-h-[85dvh] w-[min(580px,calc(100vw-1.5rem))] overflow-hidden rounded-box border border-rule bg-surface p-0 text-ink shadow-float backdrop:bg-black/50">
      <section className="flex max-h-[85dvh] min-w-0 flex-col px-4 pb-4 sm:px-5">
        <div className="flex shrink-0 items-center justify-between gap-2 py-2">
          <h2 className="text-headline font-bold">{title}</h2>
          <button type="button" aria-label="Close" onClick={close} className="-mr-2 inline-flex size-11 shrink-0 items-center justify-center rounded-control hover:bg-hover"><X className="size-5" aria-hidden /></button>
        </div>
        {children}
      </section>
    </dialog>
  );
}

export function ResultLink({ hit }: { hit: SearchHit }) {
  return (
    <a className="block min-w-0 flex-1 rounded-control px-2 py-3 text-ink no-underline hover:bg-hover focus-visible:bg-hover" href={messageLink(hit)}>
      <span className="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-meta tabular-nums">
        <strong className="min-w-0 [overflow-wrap:anywhere]">{hit.board_title || hit.board}</strong>
        {hit.board_title && <span className="text-muted [overflow-wrap:anywhere]">{hit.board}</span>}
        <span className="font-bold text-link">#{hit.seq}</span>
        <time dateTime={hit.at} className="text-muted">{new Date(hit.at).toLocaleString(undefined, { dateStyle: "short", timeStyle: "short" })}</time>
      </span>
      <span className="mt-1 block whitespace-pre-wrap [overflow-wrap:anywhere]">{hit.snippet}</span>
    </a>
  );
}

export function DiscoveryError({ error }: { error: unknown }) {
  return error instanceof ApiError && (error.status === 501 || (error.status === 404 && error.code === "not_found"))
    ? <p role="alert">This server does not support this feature yet.</p>
    : <Problem error={error} />;
}

type AccessError = (e: unknown, id: string) => void;
type SearchProps = { board?: Board; boards: Board[] | null; accessError?: AccessError };

export function MessageSearch({ board, boards, accessError }: SearchProps) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" aria-label="Search messages" title="Search messages" aria-haspopup="dialog"
        className="inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center gap-2 rounded-control px-2 text-link hover:bg-hover"
        onClick={() => setOpen(true)}>
        <Search className="size-[18px]" strokeWidth={1.75} aria-hidden />
        {!board && <span>Search messages</span>}
      </button>
      {open && <DiscoveryDialog title="Search messages" close={() => setOpen(false)}>
        <SearchForm board={board} boards={boards} accessError={accessError} />
      </DiscoveryDialog>}
    </>
  );
}

function SearchForm({ board, boards, accessError }: SearchProps) {
  const [input, setInput] = useState("");
  const [query, setQuery] = useState("");
  const [local, setLocal] = useState(!!board);
  const scope = local ? board?.name : undefined;
  const [refresh, setRefresh] = useState(0);
  return (
    <>
      <form className="shrink-0" onSubmit={(event) => { event.preventDefault(); setQuery(input.trim()); setRefresh((n) => n + 1); }}>
        <div className="flex items-center gap-2">
          <input type="search" autoComplete="off" aria-label="Text or message number" placeholder="Text or #473" value={input}
            className="min-h-11 min-w-0 flex-1 rounded-control border border-rule bg-surface px-3 text-ink"
            onChange={(event) => { setInput(event.target.value); setQuery(""); }} />
          <button type="submit" className="inline-flex min-h-11 min-w-11 items-center justify-center rounded-control bg-accent px-3 font-bold text-on-accent disabled:opacity-50"
            aria-label="Run search" disabled={!input.trim()}><ArrowRight className="size-5" aria-hidden /></button>
        </div>
        {board && <div className="mt-2 flex flex-wrap gap-1">
          <button className="min-h-10 rounded-control px-2 aria-pressed:bg-selected aria-pressed:font-bold" type="button" aria-pressed={local} onClick={() => setLocal(true)}>This board</button>
          <button className="min-h-10 rounded-control px-2 aria-pressed:bg-selected aria-pressed:font-bold" type="button" aria-pressed={!local} onClick={() => setLocal(false)}>All my boards</button>
        </div>}
      </form>
      {query ? <SearchResults key={JSON.stringify([query, scope, refresh])} query={query} scope={scope} boards={boards} board={board} accessError={accessError} />
        : <p className="pt-3 text-meta text-muted">Search messages and replies. Use #473 or №473 for an exact number.</p>}
    </>
  );
}

function SearchResults({ query, scope, boards, board, accessError }: SearchProps & { query: string; scope?: string }) {
  const [hits, setHits] = useState<SearchHit[]>([]);
  const [cursor, setCursor] = useState<string | null>(null);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const current = useRef<AbortController | null>(null);
  // A membership loss invalidates even a page already in flight. Heads of other
  // boards and unread count changes never restart a board-scoped search.
  const readable = boards?.filter((b) => b.on_board && (!scope || b.name === scope));
  const membership = readable?.map((b) => b.id).sort().join(",");
  const heads = readable?.map((b) => b.id + ":" + b.head_seq).sort().join(",");
  const memberIds = new Set(readable?.map((b) => b.id));

  async function load(next?: string) {
    current.current?.abort();
    const request = current.current = new AbortController();
    setBusy(true);
    setError(null);
    if (!next) { setHits([]); setCursor(null); }
    try {
      const page = await searchMessages({ query, board: scope, cursor: next }, request.signal);
      if (request.signal.aborted) return;
      setHits((prior) => next ? [...prior, ...page.items] : page.items);
      setCursor(page.next_cursor);
    } catch (e) {
      if (!request.signal.aborted) {
        if (board && (scope || (e instanceof ApiError && e.status === 401))) accessError?.(e, board.id);
        setError(e); setHits([]); setCursor(null);
      }
    } finally {
      if (!request.signal.aborted) setBusy(false);
    }
  }

  useEffect(() => {
    if (membership !== undefined) void load();
    return () => current.current?.abort();
  }, [membership]);

  // Ordinary new posts must not move an existing page boundary. Only inspect
  // a bounded delta on boards represented in the results while the dialog is open.
  // Refresh on an unknown delta, a removal, or a change to the reader's rights.
  const checked = useRef(new Map(readable?.map((b) => [b.id, b.head_seq])));
  useEffect(() => {
    if (busy || !hits.length || !readable) return;
    const controller = new AbortController();
    const visible = new Set(hits.map((hit) => hit.board_id));
    const changed = readable.filter((b) => visible.has(b.id) && checked.current.get(b.id) !== b.head_seq);
    let checking: Board | undefined;
    async function check() {
      for (const b of changed) {
        checking = b;
        const after = checked.current.get(b.id);
        let fresh = false;
        if (after !== undefined && after < b.head_seq && b.head_seq - after <= 20) {
          const page = await get<EventPage>("/v1/boards/" + encodeURIComponent(b.name) + "/events", { after, limit: 20 }, controller.signal);
          if (controller.signal.aborted) return;
          fresh = page.events.at(-1)?.seq === b.head_seq && page.events.every((e, i) =>
            e.board_id === b.id && e.seq === after + i + 1 && ["message.posted", "reaction.added", "reaction.removed", "message.pinned", "message.unpinned"].includes(e.type));
        }
        checked.current.set(b.id, b.head_seq);
        if (!fresh) { void load(); return; }
      }
    }
    void check().catch((e) => {
      if (!controller.signal.aborted) {
        if (checking) accessError?.(e, checking.id);
        setHits([]); setCursor(null); setError(e);
      }
    });
    return () => controller.abort();
  }, [heads, hits, busy]);

  return (
    <div className="mt-3 min-h-0 overflow-y-auto overscroll-contain border-t border-rule" aria-live="polite" aria-busy={busy}>
      {error !== null && <DiscoveryError error={error} />}
      {!busy && !error && !hits.length && <p className="pt-3 text-muted">No matching messages.</p>}
      <ul className="divide-y divide-rule">
        {hits.filter((hit) => memberIds.has(hit.board_id)).map((hit) => <li key={hit.message_id}><ResultLink hit={hit} /></li>)}
      </ul>
      {busy ? <p className="pt-3 text-muted" role="status">Searching…</p> : cursor && <button className="min-h-11 w-full rounded-control text-link hover:bg-hover" type="button" onClick={() => void load(cursor)}>More results</button>}
    </div>
  );
}
