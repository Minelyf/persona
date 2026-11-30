import { parseDayKey } from "../../lib/todo-calendar";

/** "YYYY-MM-DD", "HH:MM" and "YYYY-MM-DDTHH:MM" of a moment in local time, as date / time inputs take them. */
export function localParts(ms: number): { day: string; time: string } {
  const d = new Date(ms);
  if (!Number.isFinite(d.getTime())) return { day: "", time: "" };
  const y = d.getFullYear();
  if (y < 0 || y > 9999) return { day: "", time: "" };
  const p = (n: number) => String(n).padStart(2, "0");
  return { day: `${String(y).padStart(4, "0")}-${p(d.getMonth() + 1)}-${p(d.getDate())}`, time: `${p(d.getHours())}:${p(d.getMinutes())}` };
}

const LOCAL_DATETIME_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?$/;

/** Validates a 4-digit calendar YYYY-MM-DD string, rejecting rollover dates (e.g. 2026-02-30) and out-of-range years. */
export function validDay(day: string): boolean {
  const ms = parseDayKey(day);
  if (ms === undefined) return false;
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  if (!m) return false;
  const d = new Date(ms);
  return d.getFullYear() === Number(m[1]) && d.getMonth() + 1 === Number(m[2]) && d.getDate() === Number(m[3]);
}

export function safeISO(raw: string): string | undefined {
  const s = raw.trim();
  const m = LOCAL_DATETIME_RE.exec(s);
  if (!m) return undefined;
  const y = Number(m[1]), mo = Number(m[2]), da = Number(m[3]), hh = Number(m[4]), mi = Number(m[5]), ss = Number(m[6] ?? "0");
  if (hh > 23 || mi > 59 || ss > 59) return undefined;
  const d = new Date(s);
  if (!Number.isFinite(d.getTime()) || d.getFullYear() !== y || d.getMonth() + 1 !== mo || d.getDate() !== da) return undefined;
  return d.toISOString();
}
