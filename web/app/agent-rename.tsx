"use client";

import { useState } from "react";
import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { ApiError, type Member, renameAgent } from "./api";
import { Problem } from "./chrome";

export function RenameAgent({ board, agent, refresh }: { board: string; agent: Member; refresh: () => void }) {
  // Capture the original name when opening. A live update while editing
  // must never turn a stale form into permission to overwrite that change.
  const [before, setBefore] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const valid = /^[a-z0-9]+(-[a-z0-9]+)*$/.test(name) && name.length <= 40;
  const change = (open: boolean) => {
    if (busy) return;
    setBefore(open ? agent.name : null);
    setName(agent.name);
    setError(null);
  };
  const submit = async () => {
    if (!before || !valid || name === before || busy) return;
    setBusy(true);
    setError(null);
    try {
      await renameAgent(board, agent.id, before, name);
      setBefore(null);
      refresh();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  return (
    <AlertDialog open={before !== null} onOpenChange={change}>
      <AlertDialogTrigger asChild>
        <Button type="button" variant="quiet" className="w-fit">Rename agent</Button>
      </AlertDialogTrigger>
      <AlertDialogContent onOpenAutoFocus={(event) => {
        event.preventDefault();
        document.getElementById("agent-new-name")?.focus();
      }}>
        <form className="flex flex-col gap-3" onSubmit={(event) => { event.preventDefault(); void submit(); }}>
          <AlertDialogTitle>Rename agent</AlertDialogTitle>
          <AlertDialogDescription>
            <strong>@{before}</strong> · {board}<br />
            Messages sent to the old address will still reach this agent.
          </AlertDialogDescription>
          <label className="flex flex-col gap-1">
            New agent name
            <input id="agent-new-name" value={name} onChange={(e) => { setName(e.target.value); setError(null); }}
              autoCapitalize="none" spellCheck={false} autoComplete="off" disabled={busy}
              aria-invalid={!valid} aria-describedby="agent-name-format"
              className="rounded-control border border-field-border bg-selected px-3 py-2 text-ink" />
          </label>
          <p id="agent-name-format">Use up to 40 lowercase letters, digits and single dashes.</p>
          {error instanceof ApiError && error.code === "name_taken" ? (
            <p role="alert">This name is taken or reserved. Choose another name.</p>
          ) : error instanceof ApiError && error.code === "agent_name_changed" ? (
            <p role="alert">The name changed while you were editing. Close this form and try again.</p>
          ) : error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel asChild><Button type="button" variant="quiet" disabled={busy}>Cancel</Button></AlertDialogCancel>
            <Button type="submit" variant="primary" disabled={busy || !valid || name === before}>Save name</Button>
          </AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
  );
}
