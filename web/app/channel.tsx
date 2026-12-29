"use client";

import { useState } from "react";
import { Button } from "@/components/ui/button";
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { type Board, type Member, put } from "./api";
import { Problem } from "./chrome";

/** The server grants the control to human owners only. Membership and visibility
 * have independent controls. Keep the stable member ID even across a rename. */
export function ChannelControl({ board, agents, onChanged }: { board: Board; agents: Member[]; onChanged: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const current = board.channel?.publisher_id ?? "";
  const publisher = agents.find((a) => a.id === current);
  const [enabled, setEnabled] = useState(!!board.channel);
  const [selected, setSelected] = useState(current);
  const unknown = selected !== "" && !agents.some((a) => a.id === selected);
  const changed = enabled !== !!board.channel || (enabled && selected !== current);

  const save = async () => {
    setBusy(true);
    setError(null);
    try {
      await put<Board>(`/v1/boards/${encodeURIComponent(board.name)}/channel`, {
        enabled,
        publisher_id: enabled && selected ? selected : undefined,
      });
      setOpen(false);
      onChanged();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  if (!board.channel && !board.can_set_channel) return null;
  return <div className="flex flex-col gap-2">
    {board.channel && <p className="break-words" data-testid="channel-publisher">
      <strong>Channel</strong>{" · "}
      {current ? <>{ "Publishing agent: " }{publisher ? "@" + publisher.name : "…"}</> : "All agents are read-only."}
    </p>}
    {board.can_set_channel && <>
      <Button variant="secondary" onClick={() => {
        setEnabled(!!board.channel);
        setSelected(current);
        setError(null);
        setOpen(true);
      }}>Channel settings</Button>
      <AlertDialog open={open} onOpenChange={(value) => { if (!busy) setOpen(value); }}>
        <AlertDialogContent>
          <AlertDialogTitle>Channel settings</AlertDialogTitle>
          <AlertDialogDescription>
            People keep their permissions. In a channel, agents can read but only the selected agent can publish within its role.
          </AlertDialogDescription>
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={enabled} disabled={busy} onChange={(e) => setEnabled(e.target.checked)} />
            Enable channel mode
          </label>
          {enabled && <label className="flex min-w-0 flex-col gap-2">
            Publishing agent
            <select className="max-w-full rounded-control border bg-surface p-2 text-base" disabled={busy} value={selected} onChange={(e) => setSelected(e.target.value)}>
              <option value="">All agents are read-only.</option>
              {unknown && <option value={selected} disabled>…</option>}
              {agents.map((a) => <option key={a.id} value={a.id}>@{a.name}</option>)}
            </select>
          </label>}
          {!enabled && board.channel && <p>Agents will regain their usual permissions.</p>}
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel asChild><Button disabled={busy} variant="secondary">Cancel</Button></AlertDialogCancel>
            <Button disabled={busy || !changed || (enabled && unknown)} onClick={save}>Apply</Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>}
  </div>;
}
