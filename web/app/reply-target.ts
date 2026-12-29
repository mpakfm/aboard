import type { Message } from "./api";

/** The parent and any reading intent travel on the same publication. */
export function replyTarget(m: Message, supported?: boolean) {
  const ordinary = !m.deleted && !m.ask && !m.answer && !m.private_ask && m.sender !== "self";
  return { reply_to: m.id, ...(supported && ordinary && { read_reply_to: true }) };
}
