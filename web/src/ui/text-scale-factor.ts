// The text size as a number, for text measured in script (SVG labels, axis room, canvas widths; #51472). Its own file,
// imported only by the views that measure, so the first screen does not carry it (look.ts loads at start).
import { useSyncExternalStore } from "react";
import { subscribe, textSize, type TextSize } from "./look";

/** Each text size's factor, the value styles.css gives --text-scale (`calc(12 / 13)`, unset, `calc(14 / 13)`). Read
 *  from the saved choice, not the computed property: that reads back as the `calc()` string, which is not a number. */
export const TEXT_SCALES: Readonly<Record<TextSize, number>> = { small: 12 / 13, standard: 1, large: 14 / 13 };

const standard = (): TextSize => "standard";

/** The text size's factor (TEXT_SCALES); re-renders when the user changes the text size. A server render (a shared or
 *  exported picture) draws at Standard, where --text-scale is 1. */
export const useTextScale = (): number => TEXT_SCALES[useSyncExternalStore(subscribe, textSize, standard)];
