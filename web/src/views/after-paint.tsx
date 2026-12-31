// Parts drawn only in rare states. Each comes from a chunk of its own off the first screen, which app-after-render.ts
// asks for right after the first render (preloadAfterPaint), so the part draws at once when its moment comes. Not
// loaded at idle (lib/lazy-page.ts `idle`): such a chunk counts in neither FIRST_SCREEN_BUDGET nor IDLE_TIER_BUDGET.
// Where a service worker runs, it keeps these chunks with the shell it keeps (vite.config.ts names them in the page,
// lib/sw-routes.ts afterPaintIn), so a page it opens offline has them too.
import { Suspense, type ComponentProps, type ReactNode } from "react";
import { lazyPage, lazyPage as lazy } from "../lib/lazy-page";
import { onDemand } from "../lib/on-demand";
import { lazyOverlay } from "./LazyOverlay";
import { PartBoundary } from "./LazyPart";
import type * as Reply from "./chat/CardReplyNote";
import type * as CollapsedModel from "./chat/CollapsedComposerModel";
import type * as Divider from "./chat/EngineSwitchDivider";
import type * as Forward from "./chat/ForwardCard";
import type * as ModelDivider from "./chat/ModelChangeDivider";
import type * as Notice from "./chat/ItemsLoadErrorNotice";
import type * as SideReq from "./chat/SideRequestLabel";
import type * as Peer from "./chat/PeerMessages";
import { ENGINE_DIVIDER_HEIGHT, MODEL_DIVIDER_HEIGHT } from "./chat/virtual/estimate";
import type * as NavHistory from "./NavHistoryMenu";

/** Where a session dragged over a single chat can be dropped to split the view (App.tsx SingleChatSplitDropDock).
 *  Says nothing when its chunk cannot be had (`ownNotice`): a drag is no request to open something, and a notice at
 *  every drag would pile up. A chunk that cannot be had leaves the page as it was; the next drag asks again. */
export const SplitDropZones = lazyOverlay(() => import("./SplitDropZones").then((m) => m.SplitDropZones), true);

/** What to do about a turn that ended on a model error (lib/turn-error-help.ts), for its error card. */
export const turnErrorHelp = onDemand(() => import("../lib/turn-error-help"));

export { RETRY_MS } from "./LazyPart";

function AfterPaintBoundary({ children, fallback = null }: { children: ReactNode; fallback?: ReactNode }) {
  return (
    <PartBoundary afterPaint fallback={fallback}>
      <Suspense fallback={fallback}>{children}</Suspense>
    </PartBoundary>
  );
}

type NoticeProps = ComponentProps<typeof Notice.ItemsLoadErrorNotice>;
type HintProps = ComponentProps<typeof Notice.ItemsLoadErrorHint>;
const loadNotice = () => import("./chat/ItemsLoadErrorNotice");
const LazyNotice = lazyPage<NoticeProps>(() => loadNotice().then((m) => m.ItemsLoadErrorNotice));
const LazyHint = lazyPage<HintProps>(() => loadNotice().then((m) => m.ItemsLoadErrorHint));
const loadNavHistory = () => import("./NavHistoryMenu");
export const NavHistoryMenu = lazyOverlay<NavHistory.NavHistoryMenuProps>(() => loadNavHistory().then((m) => m.NavHistoryPopover));
const LazyNavHistoryTooltip = lazyPage<NavHistory.NavHistoryTooltipProps>(() => loadNavHistory().then((m) => m.NavHistoryTooltip));

/** Hover/focus destination tooltip for NavHistoryArrows, from the same after-paint chunk as its menu. */
export function NavHistoryTooltip(props: NavHistory.NavHistoryTooltipProps) {
  return (
    <AfterPaintBoundary>
      <LazyNavHistoryTooltip {...props} />
    </AfterPaintBoundary>
  );
}

/** Preloads both the history dropdown menu and destination tooltip chunk. */
export const preloadNavHistoryOverlays = () => Promise.all([NavHistoryMenu.preload(), LazyNavHistoryTooltip.preload()]);

const LazyEngineSwitchDivider = lazyPage<ComponentProps<typeof Divider.EngineSwitchDivider>>(() => import("./chat/EngineSwitchDivider").then((m) => m.EngineSwitchDivider));
const LazyModelChangeDivider = lazyPage<ComponentProps<typeof ModelDivider.ModelChangeDivider>>(() => import("./chat/ModelChangeDivider").then((m) => m.ModelChangeDivider));
const LazyCardReplyNote = lazyPage<ComponentProps<typeof Reply.CardReplyNote>>(() => import("./chat/CardReplyNote").then((m) => m.CardReplyNote));
const LazySideRequestFrame = lazyPage<ComponentProps<typeof SideReq.SideRequestFrame>>(() => import("./chat/SideRequestLabel").then((m) => m.SideRequestFrame));
const LazyCollapsedComposerModel = lazyPage<ComponentProps<typeof CollapsedModel.CollapsedComposerModel>>(() => import("./chat/CollapsedComposerModel").then((m) => m.CollapsedComposerModel));
const loadPeer = () => import("./chat/PeerMessages");
const LazyPeerMessage = lazyPage<ComponentProps<typeof Peer.PeerMessage>>(() => loadPeer().then((m) => m.PeerMessage));
const LazyLoopTick = lazyPage<ComponentProps<typeof Peer.LoopTick>>(() => loadPeer().then((m) => m.LoopTick));
const loadForward = () => import("./chat/ForwardCard");
// Use `lazy(() => import(...))` while keeping lazyPage's retry-on-failure and warm-render semantics so UI governance
// (`web_host_guard`) statically tracks ForwardCard.tsx from the header reachability graph.
const LazyForwardBars = lazy<ComponentProps<typeof Forward.ForwardBars>>(() => import("./chat/ForwardCard").then((m) => m.ForwardBars));
const LazyForwardBlock = lazyPage<ComponentProps<typeof Forward.ForwardBlock>>(() => loadForward().then((m) => m.ForwardBlock));
const LazyForwardCards = lazyPage<ComponentProps<typeof Forward.ForwardCards>>(() => loadForward().then((m) => m.ForwardCards));

/** The line where a conversation moved to another engine (chat/EngineSwitchDivider.tsx). A chat opened before its chunk is
 *  in keeps the line's height for it, so nothing moves when it comes. */
export function EngineSwitchDivider(props: ComponentProps<typeof LazyEngineSwitchDivider>) {
  return <AfterPaintBoundary fallback={<div aria-hidden style={{ height: ENGINE_DIVIDER_HEIGHT }} />}><LazyEngineSwitchDivider {...props} /></AfterPaintBoundary>;
}

/** The line where a refusal's fallback changed the replies' model (chat/ModelChangeDivider.tsx). Keeps its height until
 *  its chunk is in so nothing shifts. */
export function ModelChangeDivider(props: ComponentProps<typeof LazyModelChangeDivider>) {
  return <AfterPaintBoundary fallback={<div aria-hidden style={{ height: MODEL_DIVIDER_HEIGHT }} />}><LazyModelChangeDivider {...props} /></AfterPaintBoundary>;
}

/** The line in place of a message sent from a card (chat/CardReplyNote.tsx), its height kept as the divider's is: under the
 *  card it answers it is a little lower than on its own. */
export function CardReplyNote(props: ComponentProps<typeof LazyCardReplyNote>) {
  return <AfterPaintBoundary fallback={<div aria-hidden className={props.attached ? "-mt-2 h-5" : "h-7"} />}><LazyCardReplyNote {...props} /></AfterPaintBoundary>;
}

/** A side-conversation message's label over the bubble (chat/SideRequestLabel.tsx). Keeps the bubble visible while its
 *  after-paint chunk loads. */
export function SideRequestFrame(props: ComponentProps<typeof LazySideRequestFrame>) {
  return <AfterPaintBoundary fallback={props.children}><LazySideRequestFrame {...props} /></AfterPaintBoundary>;
}

/** Compact active-model mark for a collapsed composer capsule (narrow / split / side panel, chat/CollapsedComposerModel.tsx). */
export function CollapsedComposerModel(props: ComponentProps<typeof LazyCollapsedComposerModel>) {
  return <AfterPaintBoundary><LazyCollapsedComposerModel {...props} /></AfterPaintBoundary>;
}

/** A peer teammate message (chat/PeerMessages.tsx), prefetched after the first paint so FoldedReport stays off the first screen. */
export function PeerMessage(props: ComponentProps<typeof LazyPeerMessage>) {
  return <AfterPaintBoundary><LazyPeerMessage {...props} /></AfterPaintBoundary>;
}

/** A /loop wake-up pill (chat/PeerMessages.tsx), prefetched after the first paint. */
export function LoopTick(props: ComponentProps<typeof LazyLoopTick>) {
  return <AfterPaintBoundary><LazyLoopTick {...props} /></AfterPaintBoundary>;
}

/** Pending forwards above the composer (chat/ForwardCard.tsx), prefetched after the first paint. */
export function ForwardBars(props: ComponentProps<typeof LazyForwardBars>) {
  return <AfterPaintBoundary><LazyForwardBars {...props} /></AfterPaintBoundary>;
}

/** A single sent forward at the top of a bubble (chat/ForwardCard.tsx), prefetched after the first paint. */
export function ForwardBlock(props: ComponentProps<typeof LazyForwardBlock>) {
  return <AfterPaintBoundary><LazyForwardBlock {...props} /></AfterPaintBoundary>;
}

/** Grouped sent forwards at the top of a bubble (chat/ForwardCard.tsx), prefetched after the first paint. */
export function ForwardCards(props: ComponentProps<typeof LazyForwardCards>) {
  return <AfterPaintBoundary><LazyForwardCards {...props} /></AfterPaintBoundary>;
}

/** Pinned above the chat scroller when the newest page of messages fails or is slow (chat/ItemsLoadErrorNotice.tsx). */
export function ItemsLoadErrorNotice(props: NoticeProps) {
  // drawn in its place, as the notice itself does (#35788): ChatView's own lazy part, outside this chunk and its boundary
  if (props.updating) return props.updating;
  return (
    <AfterPaintBoundary>
      <LazyNotice {...props} />
    </AfterPaintBoundary>
  );
}

/** The middle of a chat whose first page failed (chat/ItemsLoadErrorNotice.tsx). */
export function ItemsLoadErrorHint(props: HintProps) {
  if (props.updating) return props.updating;
  return (
    <AfterPaintBoundary>
      <LazyHint {...props} />
    </AfterPaintBoundary>
  );
}

/** Whether the notice and its hint are in, so that drawing one needs no fetch. */
export const loadErrorReady = () => LazyNotice.ready() && LazyHint.ready();

/** What works out which bots are kept to Orca (lib/bot-shut.ts). Nothing draws it, so nothing else would ever ask for it. */
const botBlocked = { preload: () => import("../lib/bot-blocked") };

/** Loads every part above now, once; a failed load is asked again once the browser is back online, or when a part is
 *  drawn. `only: "notice"`: just the load-error notice, its hint and the dropped-socket pill, which app-after-render.ts
 *  asks for with Data Saver on too: they are drawn when the network or the server is failing, when their own fetch
 *  would likely fail as well. And what closes the chats of a blocked bot, which is no convenience to save. */
export function preloadAfterPaint(only?: "notice"): Promise<unknown> {
  const parts = only === "notice" ? [LazyNotice, LazyHint, botBlocked] : [SplitDropZones, LazyNotice, LazyHint, NavHistoryMenu, LazyNavHistoryTooltip, LazyEngineSwitchDivider, LazyModelChangeDivider, LazyCardReplyNote, LazySideRequestFrame, LazyCollapsedComposerModel, LazyPeerMessage, LazyLoopTick, LazyForwardBars, LazyForwardBlock, LazyForwardCards, { preload: turnErrorHelp.load }, botBlocked];
  const all = Promise.all(parts.map((part) => part.preload()));
  all.catch(() => window.addEventListener("online", () => void preloadAfterPaint(only).catch(() => {}), { once: true }));
  return all;
}
