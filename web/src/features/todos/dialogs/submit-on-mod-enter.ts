import { composing } from "../../../lib/send-history";

/** ⌘↩ / Ctrl+↩ anywhere in a dialog's form submits it (audit item 70), as New Agent, Compose and the inbox's hand-off do
 *  (lib/shortcuts.ts keeps Mod+Enter for dialogs); a multi-line field keeps Enter for its new lines. The form's own
 *  submit decides, so one busy or incomplete stays as it is. */
export function submitOnModEnter(e: React.KeyboardEvent<HTMLFormElement>) {
  if (e.defaultPrevented || e.key !== "Enter" || !(e.metaKey || e.ctrlKey) || composing(e.nativeEvent)) return;
  e.preventDefault();
  e.currentTarget.requestSubmit();
}
