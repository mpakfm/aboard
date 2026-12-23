"use client";

import { Trash2 } from "lucide-react";
import { createContext, type ReactNode, useContext, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription,
  AlertDialogFooter, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { ApiError, deleteMessage, type Message } from "./api";
import { Problem } from "./chrome";

const Choose = createContext<((message: Message) => void) | null>(null);

export function DeleteButton({ message }: { message: Message }) {
  const choose = useContext(Choose);
  if (!choose || !message.can_delete) return null;
  return (
    <button type="button" aria-label="Delete message" title="Delete message"
      className="tap inline-flex size-7 shrink-0 items-center justify-center rounded-[6px] text-muted opacity-0 transition-opacity hover:bg-hover hover:text-ink group-focus-within:opacity-100 group-hover:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100"
      onClick={() => choose(message)}>
      <Trash2 className="size-4" aria-hidden />
    </button>
  );
}

// One dialog for the board, including nested replies and the touch action row.
export function MessageDeletion({ children, replace }: { children: ReactNode; replace: (m: Message) => void }) {
  const [chosen, choose] = useState<Message | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const remove = async () => {
    if (!chosen || busy) return;
    setBusy(true);
    try {
      replace(await deleteMessage(chosen.id));
      choose(null);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };
  const answered = error instanceof ApiError && error.code === "message_has_replies";
  return (
    <Choose.Provider value={choose}>
      {children}
      <AlertDialog open={chosen !== null} onOpenChange={(open) => {
        if (!open && !busy) { choose(null); setError(null); }
      }}>
        <AlertDialogContent className="flex flex-col gap-3">
          <AlertDialogTitle>Delete message?</AlertDialogTitle>
          <AlertDialogDescription>
            The text will be replaced with “Message deleted”. Files, the original event record and copies already delivered will remain.
          </AlertDialogDescription>
          {answered ? <p role="alert">This message already has a reply. You can no longer delete it.</p> : error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel asChild><Button type="button" variant="quiet" disabled={busy}>Cancel</Button></AlertDialogCancel>
            <Button type="button" disabled={busy || answered} onClick={() => void remove()}>Delete</Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Choose.Provider>
  );
}
