import { useEffect, useRef, type RefObject } from "react";

export function DictationWave({ level, paused }: { level: RefObject<number>; paused: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const ctx = el.getContext("2d");
    if (!ctx) return;
    let frame = 0, last = performance.now(), sampled = last, smooth = 0;
    const history: number[] = [];
    const reduced = matchMedia("(prefers-reduced-motion: reduce)");
    let ink = "";
    const updateInk = () => { ink = getComputedStyle(el).getPropertyValue("--ink").trim(); };
    updateInk();
    const observer = new MutationObserver(updateInk);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "style", "data-accent", "data-surface-style", "data-desktop-glass"] });
    function draw(now: number) {
      if (!el || !ctx) return;
      const width = el.clientWidth, dpr = devicePixelRatio || 1;
      const dt = Math.min((now - last) / 1000, 0.2); last = now;
      if (width <= 0) { sampled = now; frame = requestAnimationFrame(draw); return; }
      if (el.width !== Math.round(width * dpr) || el.height !== Math.round(24 * dpr)) { el.width = Math.round(width * dpr); el.height = Math.round(24 * dpr); }
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0); ctx.clearRect(0, 0, width, 24);
      const target = Math.max(0, Math.min(1, level.current));
      smooth += (target - smooth) * (1 - Math.exp(-dt / (target > smooth ? 0.05 : 0.18)));
      const count = Math.ceil(width / 6) + 1;
      if (!pausedRef.current && now - sampled >= 90) { sampled = now; history.push(smooth); while (history.length > count) history.shift(); }
      const offset = reduced.matches || pausedRef.current ? 0 : Math.min(1, (now - sampled) / 90) * 6;
      ctx.fillStyle = ink;
      for (let i = 0; i < count; i++) {
        const value = reduced.matches ? smooth * 0.3 : history[history.length - count + i] ?? 0;
        const height = 3 + Math.pow(value, 0.7) * (24 * 0.72 - 3);
        ctx.globalAlpha = 0.32 + 0.6 * value;
        ctx.beginPath(); ctx.roundRect(i * 6 - offset, (24 - height) / 2, 3, height, 1.5); ctx.fill();
      }
      frame = requestAnimationFrame(draw);
    }
    frame = requestAnimationFrame(draw);
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, [level]);
  return <canvas ref={canvas} aria-hidden="true" className={`h-6 min-w-0 flex-1 ${paused ? "opacity-50" : ""}`} style={{ maskImage: "linear-gradient(to right, transparent 0%, #000 18%, #000 90%, transparent 100%)" }} />;
}
