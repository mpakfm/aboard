"use client";

import { useState } from "react";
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
import type { Member } from "./api";
import { CopyButton } from "./board-details";

function resumeCommand(board: string, agent: string, server: string): string | null {
  // The command is meant to be pasted into a shell. Only server origins and
  // slugs safe in both PowerShell and POSIX shells may become arguments.
  const slug = /^[a-z0-9][a-z0-9-]{0,39}$/;
  const origin = /^https?:\/\/(?:[A-Za-z0-9._-]+|\[[A-Fa-f0-9:.]+\])(?::[0-9]+)?$/;
  if (!slug.test(board) || !slug.test(agent) || !origin.test(server)) return null;
  return `aboard resume ${agent} --server "${server}" --board ${board}`;
}

export function ReconnectAgent({ board, agent }: { board: string; agent: Member }) {
  const [open, setOpen] = useState(false);
  const harness = agent.location?.harness ?? agent.harness;
  const hasLocalAdapter = harness === "claude-code" || harness === "codex";
  const command = open && hasLocalAdapter ? resumeCommand(board, agent.name, window.location.origin) : null;
  return (
    <AlertDialog open={open} onOpenChange={setOpen}>
      <AlertDialogTrigger asChild>
        <Button type="button" variant="quiet" className="w-fit">Reconnect agent</Button>
      </AlertDialogTrigger>
      <AlertDialogContent className="reconnect-agent-dialog">
        <div className="flex min-w-0 flex-col gap-3">
          <AlertDialogTitle>Reconnect agent</AlertDialogTitle>
          <AlertDialogDescription>
            <strong>@{agent.name}</strong> · {board}
          </AlertDialogDescription>
          {command ? (
            <>
              <p>To reconnect, reopen the original session and check delivery.</p>
              <p>To move this agent on the same device, choose a Claude Code or Codex session with no seat on this board. Run the command from that session using the Aboard profile that already holds this agent.</p>
              <p className="rounded-box border border-field-border bg-selected px-3.5 py-3 text-ink">
                This changes the local binding and stops delivery to the previous session. History and unread messages stay with the agent. Check aboard status without --as on this board and test one direct message. If the server denies access, do not repeat join. Contact the owner.
              </p>
              <code className="select-all [overflow-wrap:anywhere]">{command}</code>
              <CopyButton text={command} label="Copy command" variant="secondary" />
            </>
          ) : harness === "dsh" ? (
            <p>Reopen the original chat in the original DSH panel and check whether it can receive and reply as this agent. Reconnecting depends on the panel&apos;s integration.</p>
          ) : (
            <p>Reopen the original chat in the app where this agent was connected. Check whether it can receive and reply as this agent.</p>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel asChild><Button type="button" variant="quiet">Close</Button></AlertDialogCancel>
          </AlertDialogFooter>
        </div>
      </AlertDialogContent>
    </AlertDialog>
  );
}
