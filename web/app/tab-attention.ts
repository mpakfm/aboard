"use client";

import { useEffect } from "react";
import { type Board, isArchived } from "./api";
import { useRepliesWaitingCount } from "./inbox-replies";
import { useOnboardingCount } from "./onboarding-data";

// Use the same counts as the Inbox, including when a narrow screen hides the sidebar.
export function useChatAttention(boards: Board[] | null): number {
  const onboarding = useOnboardingCount();
  const replies = useRepliesWaitingCount(boards);
  return useTabAttention(boards, onboarding + replies);
}

export function useTabAttention(boards: Board[] | null, otherWaiting: number): number {
  const active = boards?.filter((b) => b.on_board && !isArchived(b)) ?? [];
  const waiting = active.reduce((n, b) => n + (b.asks_to_me?.blocking ?? 0), otherWaiting);
  // A request can itself be unread. Show one count at a time.
  const count = waiting || active.reduce((n, b) => n + (b.unread ?? 0), 0);
  const state = waiting ? "waiting" : "unread";

  useEffect(() => {
    if (!count) return;
    const original = document.title;
    document.title = `(${count}) ${original}`;
    return () => { document.title = original; };
  }, [count]);

  const marked = count > 0;
  useEffect(() => {
    if (!marked) return;
    // Keep the installed app and touch icons intact. Removing our temporary link
    // restores the page icons even after switching accounts.
    const link = document.createElement("link");
    link.rel = "icon";
    link.type = "image/svg+xml";
    link.sizes = "any";
    link.dataset.attention = state;
    const color = state === "waiting" ? "#ff7038" : "#2dd4bf";
    const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32">
      <rect width="32" height="32" rx="8" fill="#0c0d0a"/>
      <rect x="4.5" y="4.5" width="23" height="23" rx="5" fill="none" stroke="#edeee7" stroke-width="3"/>
      <path d="M9 12h9m-4 8h9" stroke="#edeee7" stroke-width="4"/>
      <circle cx="24" cy="8" r="7" fill="${color}" stroke="#0c0d0a" stroke-width="2"/>
    </svg>`;
    link.href = `data:image/svg+xml,${encodeURIComponent(svg)}`;
    document.head.append(link);
    return () => link.remove();
  }, [marked, state]);
  return waiting;
}
