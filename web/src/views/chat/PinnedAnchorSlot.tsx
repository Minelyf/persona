// Lightweight first-screen gate for per-conversation pinned reading anchors (#25420):
// loads PinnedAnchorBar lazily only when the active conversation actually has at least one pin.
import { lazyImport } from "../LazyPart";
import { memo, Suspense, type ReactNode } from "react";
import { useMessagePins, type MessagePin } from "../../lib/message-pin-store";
import type { ReturnPosition } from "./PinnedAnchorBar";

const PinnedAnchorBar = lazyImport(() => import("./PinnedAnchorBar").then((m) => m.default));

export interface PinnedAnchorSlotProps {
  mid: string;
  sid: string;
  scroller: HTMLDivElement | null;
  onJumpToPin: (pin: MessagePin) => void | Promise<unknown>;
  onReturnToEnd: () => void;
  onReturnToPosition: (point: ReturnPosition) => void;
  sendEpoch?: number;
  extraActions?: (pin: MessagePin) => ReactNode;
}

export const PinnedAnchorSlot = memo(function PinnedAnchorSlot({
  mid,
  sid,
  scroller,
  onJumpToPin,
  onReturnToEnd,
  onReturnToPosition,
  sendEpoch,
  extraActions,
}: PinnedAnchorSlotProps) {
  const pins = useMessagePins(mid, sid);
  if (pins.length === 0) return null;
  return (
    <Suspense fallback={null}>
      <PinnedAnchorBar
        mid={mid}
        sid={sid}
        pins={pins}
        scroller={scroller}
        onJumpToPin={onJumpToPin}
        onReturnToEnd={onReturnToEnd}
        onReturnToPosition={onReturnToPosition}
        sendEpoch={sendEpoch}
        extraActions={extraActions}
      />
    </Suspense>
  );
});
