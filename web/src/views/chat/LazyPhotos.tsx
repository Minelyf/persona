// Photo grids and thumbnails load when a chat contains pictures (src/startup-preload.ts FIRST_SCREEN_BUDGET).
import { lazyPart } from "../LazyPart";
import { Suspense, type ComponentProps } from "react";

const LoadedAttachedPhotos = lazyPart(() => import("./AttachedPhotos").then((m) => m.AttachedPhotos));
const LoadedMessagePictures = lazyPart(() => {
  // A picture just sent comes back from the transcript as an attached photo: have that code in by then.
  void LoadedAttachedPhotos.preload().catch(() => {});
  return import("./InlinePhotos").then((m) => m.MessagePictures);
});
const LoadedThumb = lazyPart(() => import("./InlinePhotos").then((m) => m.Thumb));

export function AttachedPhotos(props: ComponentProps<typeof LoadedAttachedPhotos>) {
  // Without photos the list is empty. Offline the code cannot load, and asking for it took the whole page (#42085).
  if (!props.paths.length) return null;
  return <Suspense fallback={null}><LoadedAttachedPhotos {...props} /></Suspense>;
}

export function MessagePictures(props: ComponentProps<typeof LoadedMessagePictures>) {
  return <Suspense fallback={null}><LoadedMessagePictures {...props} /></Suspense>;
}

export function Thumb(props: ComponentProps<typeof LoadedThumb>) {
  return <Suspense fallback={null}><LoadedThumb {...props} /></Suspense>;
}
