import { safeWebURL } from "../../../lib/format";

export function activeBlockerLink(raw: string): { url: string; label: string } | null {
  const safe = safeWebURL(raw, true);
  if (!safe) return null;
  const u = new URL(safe);
  const ghPr = /^\/([^/]+)\/([^/]+)\/pull\/(\d+)\/?$/.exec(u.pathname);
  if (ghPr) return { url: u.href, label: `${ghPr[1]}/${ghPr[2]}#${ghPr[3]}` };
  const ghIssue = /^\/([^/]+)\/([^/]+)\/issues\/(\d+)\/?$/.exec(u.pathname);
  if (ghIssue) return { url: u.href, label: `${ghIssue[1]}/${ghIssue[2]}#${ghIssue[3]}` };
  const glMr = /^\/(.+?)\/-\/merge_requests\/(\d+)\/?$/.exec(u.pathname);
  if (glMr) return { url: u.href, label: `${glMr[1]}!${glMr[2]}` };
  const path = u.pathname.replace(/\/$/, "");
  return { url: u.href, label: path ? `${u.host}${path}` : u.host };
}

const EXTERNAL_PR_PATH_RE = /^\/[^/]+\/.+\/(?:pull|merge_requests)\/[1-9]\d*\/?$/i;

export function validateExternalPRUrl(raw: string): string | null {
  const safe = safeWebURL(raw, true);
  if (!safe) return null;
  try {
    const u = new URL(safe);
    if (!EXTERNAL_PR_PATH_RE.test(u.pathname)) return null;
    return safe;
  } catch {
    return null;
  }
}

export const RAW_TODO_ID_RE = /^todo_[a-zA-Z0-9_-]+$/;
