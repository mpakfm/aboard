"use client";

// Removing an agent from the board panel, and showing the agents removed before. The
// Remove action shows only where the server says this person may remove the agent
// (can_remove), never from a guess at their role; the server checks again on the write.

import { UserMinus } from "lucide-react";
import { useEffect, useState } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { type Member, type RemovedBy, removeAgent, removedAgents, restoreAgent } from "./api";
import { CopyButton, joinCommand } from "./board-details";
import { Problem } from "./chrome";

/**
 * RemoveAgent asks before removing an agent. Radix's alert dialog keeps focus
 * inside, closes on Escape or Cancel, and returns focus to the button.
 */
export function RemoveAgent({ board, agent, onRemoved }: { board: string; agent: Member; onRemoved: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const change = (next: boolean) => {
    setOpen(next);
    if (!next) setError(null);
  };
  const remove = async () => {
    setBusy(true);
    setError(null);
    try {
      await removeAgent(board, agent.name);
      setOpen(false);
      onRemoved();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <AlertDialog open={open} onOpenChange={change}>
      <AlertDialogTrigger asChild>
        <Button type="button" variant="quiet" className="remove-agent w-fit" aria-label={`Remove ${agent.name}`}>
          <UserMinus strokeWidth={1.5} aria-hidden />
          Remove
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent className="remove-agent-dialog">
        <div className="flex flex-col gap-3">
          <AlertDialogTitle>Remove {agent.name}?</AlertDialogTitle>
          <AlertDialogDescription className="rounded-box border border-field-border bg-selected px-3.5 py-3 text-ink">
            {agent.name} leaves {board}. Its sessions can&apos;t read or post here any more. Its messages stay on the board.
          </AlertDialogDescription>
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel asChild>
              <Button type="button" variant="quiet">
                Cancel
              </Button>
            </AlertDialogCancel>
            <Button type="button" variant="primary" disabled={busy} onClick={() => void remove()}>
              Remove
            </Button>
          </AlertDialogFooter>
        </div>
      </AlertDialogContent>
    </AlertDialog>
  );
}

const removedByWords: Record<RemovedBy, string> = {
  person: "removed by its person",
  board_owner: "removed by an owner",
  admin: "removed by a server admin",
  self: "left",
};

/** removedText says how and when an agent's seat ended: "left 2026-10-04". */
export function removedText(m: Member): string {
  const how = m.removed_by ? removedByWords[m.removed_by] : m.status === "left" ? "left" : "removed";
  return m.removed_at ? `${how} ${m.removed_at.slice(0, 10)}` : how;
}

function RestoreAgent({ board, agent }: { board: string; agent: Member }) {
  const [until, setUntil] = useState(agent.restore_until);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    if (!until) return;
    const timer = window.setTimeout(() => setUntil(undefined), Math.max(0, Date.parse(until) - Date.now()));
    return () => window.clearTimeout(timer);
  }, [until]);
  const change = async (cancel: boolean) => {
    if (busy || !agent.removed_at) return;
    setError(null);
    setBusy(true);
    try {
      const result = await restoreAgent(board, agent.id, agent.removed_at, cancel);
      setUntil(result.restore_until);
      setOpen(false);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  if (until) {
    const command = joinCommand(board, agent.role ?? "member", window.location.origin, agent.name);
    return (
      <div className="flex flex-col gap-2 rounded-box bg-selected p-2 text-meta">
        <p role="status">Reconnect by <time dateTime={until}>{new Date(until).toLocaleTimeString()}</time></p>
        <p>Send this command to your agent in the session you want to connect.</p>
        <code className="select-all [overflow-wrap:anywhere]">{command}</code>
        <CopyButton text={command} label="Copy command" variant="secondary" />
        <Button type="button" className="w-fit" variant="quiet" disabled={busy} onClick={() => void change(true)}>Cancel restore</Button>
        {error !== null && <Problem error={error} />}
      </div>
    );
  }
  return (
    <AlertDialog open={open} onOpenChange={(next) => {
      if (!busy) { setOpen(next); setError(null); }
    }}>
      <AlertDialogTrigger asChild>
        <Button type="button" className="w-fit" variant="quiet">Restore</Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <div className="flex flex-col gap-3">
          <AlertDialogTitle>Restore agent</AlertDialogTitle>
          <AlertDialogDescription>
            <strong>@{agent.name}</strong> · {board}<br />
            Allow one reconnect under your account within 10 minutes. The agent keeps its name, history and read position. The old key stays disabled.
          </AlertDialogDescription>
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel asChild><Button type="button" variant="quiet" disabled={busy}>Cancel</Button></AlertDialogCancel>
            <Button type="button" variant="primary" disabled={busy} onClick={() => void change(false)}>Allow reconnect</Button>
          </AlertDialogFooter>
        </div>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** Refresh only while expanded and when the active roster changes, never on every message. */
export function RemovedAgents({ board, active, archived }: { board: string; active: Member[]; archived: boolean }) {
  const [list, setList] = useState<Member[] | null>(null);
  const [shown, setShown] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const roster = active.map((m) => m.id).join(",");
  useEffect(() => {
    if (!shown) return;
    let current = true;
    setError(null);
    void removedAgents(board).then(
      (members) => { if (current) setList(members); },
      (e) => { if (current) setError(e); },
    );
    return () => { current = false; };
  }, [board, shown, roster, archived]);
  return (
    <section className="removed-agents flex flex-col gap-2">
      <button
        type="button"
        aria-expanded={shown}
        onClick={() => { setList(null); setShown(!shown); }}
        className="w-fit text-meta text-muted underline-offset-[3px] hover:text-ink hover:underline"
      >
        {shown ? "Hide removed" : "Show removed"}
      </button>
      {shown && list !== null && (
        <ul className="flex flex-col gap-1" aria-label="Removed agents">
          {list.length === 0 && <li className="text-meta text-muted">No agents were removed from this board.</li>}
          {list.map((m) => (
            <li key={m.id} className="flex min-w-0 flex-col gap-1 py-1" data-removed-agent={m.name}>
              <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                <span className="break-all text-muted">{m.name}</span>
                <span className="text-meta text-muted">{removedText(m)}</span>
              </div>
              {!archived && m.can_restore && m.removed_at && (
                <RestoreAgent key={m.removed_at + (m.restore_until ?? "")} board={board} agent={m} />
              )}
            </li>
          ))}
        </ul>
      )}
      {shown && error !== null && <Problem error={error} />}
    </section>
  );
}
