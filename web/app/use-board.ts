"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { type Message, repliesChanged } from "./api";
import { type Filter, type BoardState, initialState, openBoard } from "./board-feed";

export type { RecordCheck } from "./board-audit";
export { type BoardState, type Filter, filterActive } from "./board-feed";

/** The board reader is scoped to this page's signed-in session and route. */
export function useBoard(name: string, filter: Filter): BoardState {
  const [state, set] = useState(initialState);
  const reader = useRef<ReturnType<typeof openBoard> | null>(null);
  useEffect(() => {
    const board = reader.current = openBoard(name, set);
    const dismissed = (event: Event) => {
      const id = (event as CustomEvent<string>).detail;
      if (id) board.dismiss(id);
    };
    window.addEventListener(repliesChanged, dismissed);
    return () => {
      reader.current = null;
      board.stop();
      window.removeEventListener(repliesChanged, dismissed);
    };
  }, [name]);
  const key = JSON.stringify(filter);
  useEffect(() => reader.current?.filter(JSON.parse(key)), [name, key]);
  const refresh = useCallback(() => reader.current?.refresh(), []);
  const accessError = useCallback((e: unknown, id: string) => reader.current?.accessError(e, id, state.accessEpoch), [state.accessEpoch]);
  const replace = useCallback((m: Message) => reader.current?.replace(m, state.accessEpoch), [state.accessEpoch]);
  const ack = useCallback((seq: number) => reader.current?.ack(seq), []);
  const ackOne = useCallback(async (id: string) => reader.current?.ackOne(id), []);
  const markAllRead = useCallback(async (b: Parameters<BoardState["markAllRead"]>[0]) => reader.current?.markAllRead(b), []);
  const loadEarlier = useCallback(() => { void reader.current?.loadEarlier(); }, []);
  const loadMessage = useCallback(async (id: string, seq: number, boardId?: string) => reader.current?.loadMessage(id, seq, boardId), []);
  return { ...state, refresh, accessError, replace, ack, ackOne, markAllRead, loadEarlier, loadMessage };
}
