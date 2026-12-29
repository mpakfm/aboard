"use client";

import { Pin, PinOff } from "lucide-react";
import { createContext, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { type Board, type Message, type PinnedMessage, listPins, setPinned, ApiError } from "./api";
import { DiscoveryDialog, DiscoveryError, ResultLink } from "./discovery";

type Actions = { open: () => void; pin?: (id: string) => void; busy: boolean };
const Pins = createContext<Actions | null>(null);

export function PinsButton() {
  const pins = useContext(Pins);
  if (!pins) return null;
  return <button type="button" className="inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-control text-link hover:bg-hover"
    aria-label="Pinned messages" title="Pinned messages" aria-haspopup="dialog" onClick={pins.open}>
    <Pin className="size-[18px]" strokeWidth={1.75} aria-hidden />
  </button>;
}

export function PinButton({ message }: { message: Message }) {
  const pins = useContext(Pins);
  if (!pins?.pin || message.deleted || message.private_ask || message.ask || message.answer) return null;
  return <button type="button" className="tap inline-flex size-7 shrink-0 items-center justify-center rounded-control text-muted opacity-0 hover:bg-hover hover:text-ink group-focus-within:opacity-100 group-hover:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
    aria-label="Pin message" title="Pin message" disabled={pins.busy} onClick={() => pins.pin?.(message.id)}>
    <Pin className="size-4" aria-hidden />
  </button>;
}

type AccessError = (e: unknown, boardId: string) => void;

// Load only an open list. The board stream invalidates cached snippets on a
// pin change, deletion or membership change. A timed-out PUT/DELETE is never repeated implicitly.
export function BoardPins({ children, board, epoch, revision: pinsChanged, accessError }: {
  children: ReactNode; board: Board | null; epoch: number; revision: number; accessError: AccessError;
}) {
  const [open, setOpen] = useState(false);
  const [writing, setWriting] = useState(false);
  const [revision, setRevision] = useState(0);
  const [writeError, setWriteError] = useState<unknown>(null);
  const [uncertain, setUncertain] = useState(false);
  const busy = useRef(false);
  const available = !!(board?.supports_pins && board.on_board);
  const owner = available && board?.can_manage_pins;
  function show() {
    setOpen(true);
    setWriteError(null);
    setUncertain(false);
  }
  async function change(id: string, pinned: boolean) {
    if (!board || !owner || busy.current) return;
    busy.current = true;
    show();
    setWriting(true);
    try {
      const receipt = await setPinned(board.name, id, pinned);
      if (receipt.ok !== true) setUncertain(true);
    } catch (e) {
      accessError(e, board.id);
      if (e instanceof ApiError && e.status < 500) setWriteError(e);
      else setUncertain(true);
    } finally {
      busy.current = false;
      setRevision((n) => n + 1);
      setWriting(false);
    }
  }
  return <Pins.Provider value={available ? { open: show, busy: writing, pin: owner ? (id) => void change(id, true) : undefined } : null}>
    {children}
    {open && available && <DiscoveryDialog title="Pinned messages" close={() => setOpen(false)}>
      {writeError != null && <DiscoveryError error={writeError} />}
      {uncertain && <p role="alert">No confirmation. Check the current pins before trying again.</p>}
      {writing ? <p role="status">Saving…</p> : <PinList key={[board.id, epoch, revision, pinsChanged].join("/")} board={board} accessError={accessError}
        unpin={owner ? (id) => void change(id, false) : undefined} />}
    </DiscoveryDialog>}
  </Pins.Provider>;
}

function PinList({ board, unpin, accessError }: { board: Board; accessError: AccessError; unpin?: (id: string) => void }) {
  const [pins, setPins] = useState<PinnedMessage[]>([]);
  const [before, setBefore] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(true);
  const current = useRef<AbortController | null>(null);
  async function load(older?: number) {
    current.current?.abort();
    const request = current.current = new AbortController();
    setBusy(true);
    setError(null);
    try {
      const page = await listPins(board.name, older, request.signal);
      if (request.signal.aborted) return;
      setPins((prior) => older ? prior.concat(page.items) : page.items);
      setBefore(page.next_before);
    } catch (e) {
      if (!request.signal.aborted) { accessError(e, board.id); setPins([]); setBefore(null); setError(e); }
    } finally {
      if (!request.signal.aborted) setBusy(false);
    }
  }
  useEffect(() => {
    void load();
    return () => current.current?.abort();
  }, [board.name]);
  return <div className="min-h-0 overflow-y-auto overscroll-contain border-t border-rule" aria-live="polite" aria-busy={busy}>
    {error != null && <DiscoveryError error={error} />}
    {!busy && !error && !pins.length && <p className="pt-3 text-muted">No pinned messages yet.</p>}
    <ul className="divide-y divide-rule">
      {pins.map((pin) => <li key={pin.message_id} className="flex items-center gap-1">
        <ResultLink hit={{ ...pin, board: board.name, board_id: board.id, board_title: board.title ?? "" }} />
        {unpin && <button type="button" title="Unpin message" aria-label="Unpin message"
          className="inline-flex size-11 shrink-0 items-center justify-center rounded-control text-muted hover:bg-hover hover:text-ink"
          onClick={() => unpin(pin.message_id)}><PinOff className="size-4" aria-hidden /></button>}
      </li>)}
    </ul>
    {busy ? <p role="status" className="pt-3 text-muted">Loading pins…</p> : before !== null &&
      <button type="button" className="min-h-11 w-full text-link" onClick={() => void load(before)}>Earlier pins</button>}
  </div>;
}
