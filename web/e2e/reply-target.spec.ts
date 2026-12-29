import { expect, test } from "@playwright/test";
import { type Message } from "../app/api";
import { replyTarget } from "../app/reply-target";

test("only an ordinary reply to someone else asks a supporting server to record reading", () => {
  const parent = { id: "m", sender: "other_agent" } as Message;
  expect(replyTarget(parent, true)).toEqual({ reply_to: "m", read_reply_to: true });
  expect(replyTarget({ ...parent, thread_root: "root" }, true)).toEqual({ reply_to: "m", read_reply_to: true });
  for (const change of [
    { sender: "self" }, { ask: {} }, { answer: {} }, { private_ask: true }, { deleted: true },
  ]) expect(replyTarget({ ...parent, ...change } as Message, true)).toEqual({ reply_to: "m" });
  expect(replyTarget(parent, false)).toEqual({ reply_to: "m" });
  expect(replyTarget(parent)).toEqual({ reply_to: "m" });
});
