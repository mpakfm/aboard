"use client";

import { useState } from "react";
import { type Message, dismissReply, repliesChanged } from "./api";
import { canDismissReply } from "./asks";

// The server offers this action only on ordinary requests to the signed-in
// person. An older server or a structured ask never offers it.
export function DismissReply({ message, disabled, onDismiss }: {
  message: Message;
  disabled?: boolean;
  onDismiss?: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  if (!canDismissReply(message)) return null;

  async function dismiss() {
    setBusy(true);
    setFailed(false);
    try {
      await dismissReply(message.id);
      window.dispatchEvent(new CustomEvent(repliesChanged, { detail: message.id }));
      onDismiss?.();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return <>
    <button type="button" className="min-h-11 rounded-control px-2 text-meta underline underline-offset-4 disabled:opacity-60"
      disabled={disabled || busy} onClick={dismiss} title="Only remove your reminder. No reply is sent.">
      Dismiss for me
    </button>
    {failed && <span className="basis-full text-meta" role="alert">Could not dismiss this reminder. Try again.</span>}
  </>;
}
