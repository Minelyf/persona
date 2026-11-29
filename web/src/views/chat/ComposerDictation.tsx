import { lazy, Suspense, useEffect, useState } from "react";
import { t } from "../../i18n";
import { hubDictationAvailable, useDictationConfig, warmDictationConfig } from "../../lib/dictation-config";
import { Icon } from "../../ui/icons";

const load = () => import("./DictationBar");
const Bar = lazy(() => load().then(m => ({ default: m.DictationBar })));
const desktopSupport = new WeakMap<object, boolean>();
function desktopDictationSupported(bridge: NonNullable<Window["personaDesktop"]>) {
  const cached = desktopSupport.get(bridge);
  if (cached !== undefined) return cached;
  const supported = bridge.dictationSupported?.() === true;
  desktopSupport.set(bridge, supported);
  return supported;
}
export function dictationAvailable() {
  if (hubDictationAvailable()) return true;
  if (window.personaDesktop) return desktopDictationSupported(window.personaDesktop);
  const w = window as Window & { SpeechRecognition?: unknown; webkitSpeechRecognition?: unknown };
  return window.isSecureContext === true && !!(w.SpeechRecognition || w.webkitSpeechRecognition);
}
export function ComposerDictation({ className, onStart, onText, onDone, onActive }: { className: string; onStart: () => void; onText: (text: string) => void; onDone: (cancelled: boolean) => void; onActive: (active: boolean) => void }) {
  const [active, setActive] = useState(false);
  useDictationConfig();
  useEffect(() => {
    if (!window.personaDesktop && !window.matchMedia?.("(pointer: fine)").matches) return;
    const id = setTimeout(() => void warmDictationConfig(), 0);
    return () => clearTimeout(id);
  }, []);
  if (active) return <Suspense fallback={<div data-dictation-control className="h-[30px] flex-1" />}><Bar onText={onText} onDone={cancelled => { setActive(false); onDone(cancelled); }} onPhase={onActive} /></Suspense>;
  if (!dictationAvailable()) return null;
  return <button data-dictation-control type="button" className={className} title={t("chat-composer.dictate")} aria-label={t("chat-composer.dictate")} onMouseEnter={() => void load()} onPointerDown={() => void load()} onMouseDown={e => e.preventDefault()} onClick={() => { onStart(); onActive(true); setActive(true); }}><Icon name="mic" size={15} stroke={2} className="text-ink-2" /></button>;
}
