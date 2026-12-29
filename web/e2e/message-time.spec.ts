import { expect, test } from "@playwright/test";
import { messageTime } from "../app/time";

test("each row keeps its own 24-hour time after two hours and across local dates", () => {
  const at = (year: number, day: number) => new Date(year, 0, day, 0, 7).toISOString();
  const now = new Date(2026, 0, 2, 22, 7).getTime();
  expect(messageTime(at(2026, 2), now)).toBe("00:07");
  expect(messageTime(at(2026, 1), now)).toMatch(/.+ 00:07$/);
  expect(messageTime(at(2026, 1), now)).not.toContain("2026");
  expect(messageTime(at(2025, 1), now)).toMatch(/2025.* 00:07$/);
});
