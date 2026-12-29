import { expect, test } from "@playwright/test";
import type { Message } from "../app/api";
import { asksForReply, canDismissReply } from "../app/asks";

test("decisions and private follow-ups never prompt for an ordinary reply", () => {
  const request = { expects_reply: true, reply_dismissed: false } as Message;
  const decision = { ask_id: "q", ask_seq: 1, option: 1, withdrawn: false };
  expect(asksForReply(request)).toBe(true);
  expect(canDismissReply(request)).toBe(true);
  expect(canDismissReply({ ...request, reply_dismissed: undefined })).toBe(false);
  for (const change of [
    { reply_dismissed: true }, { deleted: true }, { private_ask: true },
    { answer: decision }, { answer: { ...decision, option: null, withdrawn: true } },
  ]) {
    expect(asksForReply({ ...request, ...change })).toBe(false);
    expect(canDismissReply({ ...request, ...change })).toBe(false);
  }
  const ask = { ...request, private_ask: true, ask: { state: "open" } } as Message;
  expect(asksForReply(ask)).toBe(true);
  expect(canDismissReply(ask)).toBe(false);
  expect(asksForReply({ ...ask, ask: { ...ask.ask!, state: "answered" } })).toBe(false);
});
