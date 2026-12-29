// The server writes times as JSON date-times whose fraction drops trailing zeros
// ("01.8Z", "01.823Z"), so comparing the strings misorders instants within a second.
/** newerFirst orders two date-time strings newest first by the instant they name. */
export function newerFirst(a: string, b: string): number {
  return Date.parse(b) - Date.parse(a);
}

/** Show a local wall clock on every row, adding the date outside today. */
export function messageTime(at: string, now: number): string {
  const d = new Date(at);
  const today = new Date(now);
  const clock = [d.getHours(), d.getMinutes()].map((v) => String(v).padStart(2, "0")).join(":");
  if (d.toDateString() === today.toDateString()) return clock;
  const date = d.toLocaleDateString(undefined, {
    day: "numeric", month: "short", year: d.getFullYear() === today.getFullYear() ? undefined : "numeric",
  });
  return `${date} ${clock}`;
}
