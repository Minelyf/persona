import { Component, type ComponentType, type ErrorInfo, type ReactNode } from "react";
import { t } from "../i18n";
import { isChunkError, reloadForStaleChunk, reloadIfStaleBuild, staleBuild } from "../lib/chunk-recovery";
import { reportBoundary } from "../lib/error-hook";
import { lazyPage } from "../lib/lazy-page";
import { toast } from "../ui/atoms";

export const RETRY_MS = 15_000;
// One report a page: a long spell offline fails every part, and every retry, in the same way.
let reported = false;

interface PartProps {
  children: ReactNode;
  fallback?: ReactNode;
  afterPaint?: boolean;
  requested?: boolean;
  onUnavailable?: () => void;
}

/** Keep a failed import inside its own slot. Its caller still owns the pending Suspense fallback. */
export class PartBoundary extends Component<PartProps, { error: unknown }> {
  state: { error: unknown } = { error: null };
  private stop: (() => void) | null = null;
  private failures = 0;
  private gone = false;

  static getDerivedStateFromError(error: unknown) {
    return { error };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    if (!isChunkError(error)) return;
    const { afterPaint, requested, onUnavailable } = this.props;
    if (!reported) reportBoundary(error, afterPaint ? "after_paint_boundary" : "chat_part", true, info.componentStack);
    reported = true;
    if (requested && !this.failures) toast(t("app.part_unavailable"), "info");
    // A deploy may follow a long spell offline. Retry the shared, rate-limited probe until the hub answers.
    this.failures++;
    if (!afterPaint) reloadIfStaleBuild(error);
    else if (this.failures === 2) {
      void staleBuild(error).then((stale) => {
        if (stale && !this.gone) reloadForStaleChunk(error);
      });
    }
    // An action that requires a fresh gesture (microphone access) must not be replayed on reconnect.
    if (onUnavailable) return onUnavailable();
    const retry = () => {
      this.stop?.();
      this.setState({ error: null });
    };
    const timer = setTimeout(retry, RETRY_MS);
    window.addEventListener("online", retry);
    this.stop = () => {
      clearTimeout(timer);
      window.removeEventListener("online", retry);
      this.stop = null;
    };
  }

  componentWillUnmount() {
    this.gone = true;
    this.stop?.();
  }

  render() {
    const { error } = this.state;
    const { children, fallback = null } = this.props;
    if (error === null) return children;
    if (isChunkError(error)) return fallback;
    throw error;
  }
}

/** A fragment of a mounted chat. Only an explicit request gets a notice, once while the part stays open. */
export function lazyPart<P extends object>(load: () => Promise<ComponentType<P>>, requested: boolean | ((props: P) => boolean) = false, listed = true) {
  const Part = lazyPage(load, { listed });
  function LazyPart(props: P) {
    const notify = typeof requested === "function" ? requested(props) : requested;
    return <PartBoundary requested={notify}><Part {...props} /></PartBoundary>;
  }
  return Object.assign(LazyPart, { preload: Part.preload, ready: Part.ready });
}

// React.lazy caches a rejection forever. Keep the lazy import visible to the UI placement checks and
// outside the loadPages() registry, with a fresh attempt when the boundary remounts the part.
export function lazy<P extends object>(load: () => Promise<ComponentType<P>>, requested = false) {
  return lazyPart(load, requested, false);
}
