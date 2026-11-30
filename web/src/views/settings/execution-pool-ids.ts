export function slugify(text: string, fallback: string): string {
  const s = text
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^[^a-z0-9]+/, "")
    .replace(/-+$/, "")
    .slice(0, 32);
  return s || fallback;
}

export function unusedId(text: string, fallback: string, taken: ReadonlySet<string>, reserved?: ReadonlySet<string>): string {
  const base = slugify(text, fallback);
  for (let n = 1; ; n++) {
    const suffix = n === 1 ? "" : `-${n}`;
    const stem = base.slice(0, 32 - suffix.length).replace(/-+$/, "");
    const id = `${stem}${suffix}`;
    if (!taken.has(id) && !reserved?.has(id)) return id;
  }
}
