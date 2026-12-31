import { Component, createElement, lazy as reactLazy, type ComponentType, type ErrorInfo, type ReactNode } from "react";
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
  resetLoader?: () => void;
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
    this.props.resetLoader?.();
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
export function lazyPart<P extends object>(load: () => Promise<ComponentType<P>>, requested: boolean | ((props: P) => boolean) = false) {
  const Part = lazyPage(load);
  function LazyPart(props: P) {
    const notify = typeof requested === "function" ? requested(props) : requested;
    return <PartBoundary requested={notify}><Part {...props} /></PartBoundary>;
  }
  return Object.assign(LazyPart, { preload: Part.preload, ready: Part.ready });
}

// Keep React.lazy's first-render suspension and shared success cache. It also caches rejections, so replace a
// failed loader once the boundary catches it. A retry or a later opening then sees a fresh loader.
export function lazy<P extends object>(load: () => Promise<ComponentType<P> | { default: ComponentType<P> }>, requested = false) {
  const create = () => reactLazy(() => load().then((part) => "default" in part ? part : { default: part }));
  let current = create();
  const reset = () => { current = create(); };
  function Content(props: P) {
    return createElement(current, props);
  }
  return function LazyPart(props: P) {
    return <PartBoundary requested={requested} resetLoader={reset}><Content {...props} /></PartBoundary>;
  };
}
