

export function hasOpenOverlayModal(): boolean {
  return [...document.querySelectorAll("[role=menu],[role=dialog],[role=alertdialog]")].some(
    (el) => !el.closest("[data-closing],[inert]"),
  );
}

export function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  return Boolean(target.closest('input,textarea,select,[contenteditable="true"],[contenteditable=""]'));
}
