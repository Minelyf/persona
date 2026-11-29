import { useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { Spinner, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { DictationEngine, type DictationPhase } from "./dictation-engine";
import { DictationWave } from "./DictationWave";

export function DictationBar({ onText, onDone, onPhase }: { onText: (text: string) => void; onDone: (cancelled: boolean) => void; onPhase: (active: boolean) => void }) {
  const [phase, setPhase] = useState<DictationPhase>("starting");
  const [backend, setBackend] = useState<"hub" | "native" | "browser">();
  const backendRef = useRef<"hub" | "native" | "browser" | undefined>(undefined);
  const [seconds, setSeconds] = useState(0), [spinner, setSpinner] = useState(false);
  const level = useRef(0);
  const callbacks = useRef({ onText, onDone, onPhase }); callbacks.current = { onText, onDone, onPhase };
  const engine = useRef<DictationEngine | null>(null);
  useEffect(() => {
    callbacks.current.onPhase(true);
    const e = new DictationEngine({ phase: setPhase, backend: value => { backendRef.current = value; setBackend(value); }, text: text => callbacks.current.onText(text), level: n => { level.current = n; },
      done: cancelled => { callbacks.current.onPhase(false); callbacks.current.onDone(cancelled); },
      error: code => { const key = code === "not-allowed" || code === "service-not-allowed" ? "dictate_permission" : code === "speech-denied" ? "dictate_speech_permission" : code === "audio-capture" ? "dictate_no_mic" : ["upstream_busy", "no_upstream", "unavailable", "upstream_unavailable", "upstream_failed", "upstream_forbidden"].includes(code) || (code === "network" && backendRef.current === "hub") ? "dictate_service_unavailable" : code === "network" ? "dictate_network" : "dictate_retry"; toast(t(`chat-composer.${key}`), "error"); } });
    engine.current = e; e.start();
    const escape = (event: KeyboardEvent) => { if (event.key === "Escape") { event.preventDefault(); event.stopImmediatePropagation(); e.cancel(); } };
    window.addEventListener("keydown", escape, true);
    return () => { window.removeEventListener("keydown", escape, true); e.dispose(); callbacks.current.onPhase(false); };
  }, []);
  useEffect(() => {
    if (phase !== "listening" || backend !== "browser") return;
    let disposed = false, stream: MediaStream | undefined, context: AudioContext | undefined, frame = 0;
    const decay = setInterval(() => { level.current *= 0.8; }, 100);
    void (async () => {
      try {
        stream = await navigator.mediaDevices.getUserMedia({ audio: true });
        if (disposed) { stream.getTracks().forEach(track => track.stop()); return; }
        context = new AudioContext();
        const analyser = context.createAnalyser(); analyser.fftSize = 1024;
        context.createMediaStreamSource(stream).connect(analyser);
        const samples = new Float32Array(analyser.fftSize);
        const update = () => {
          analyser.getFloatTimeDomainData(samples);
          let sum = 0; for (const sample of samples) sum += sample * sample;
          const db = 20 * Math.log10(Math.max(Math.sqrt(sum / samples.length), 0.000001));
          level.current = Math.max(0, Math.min(1, (db + 50) / 36));
          frame = requestAnimationFrame(update);
        };
        update();
      } catch { /* The speech activity envelope remains available. */ }
    })();
    return () => { disposed = true; clearInterval(decay); cancelAnimationFrame(frame); stream?.getTracks().forEach(track => track.stop()); void context?.close(); };
  }, [phase, backend]);
  useEffect(() => { if (phase !== "listening") return; const id = setInterval(() => setSeconds(n => n + 1), 1000); return () => clearInterval(id); }, [phase]);
  useEffect(() => { if (phase !== "finishing") { setSpinner(false); return; } const id = setTimeout(() => setSpinner(true), 150); return () => clearTimeout(id); }, [phase]);
  return <div data-dictation-control data-dictation-strip className="flex h-[30px] min-w-0 flex-1 items-center gap-2" style={{ animation: "fade-in 150ms ease-out" }}>
    <button type="button" className="touch-hit flex size-7 shrink-0 items-center justify-center rounded-full bg-hover text-ink-2 transition-[background-color,color,opacity,transform] duration-150 hover:bg-hover-2 active:scale-[0.94]" title={t("chat-composer.dictate_cancel")} aria-label={t("chat-composer.dictate_cancel")} onMouseDown={e => e.preventDefault()} onClick={() => engine.current?.cancel()}><Icon name="x" size={14} stroke={2.2} /></button>
    <span className={`size-1.5 shrink-0 rounded-full ${phase === "listening" ? "bg-danger-fill dictation-recording-dot" : "bg-ink-3"}`} />
    <span className="shrink-0 whitespace-nowrap text-[12px] text-ink-2 tabular-nums">{phase === "starting" ? t("chat-composer.dictate_starting") : phase === "finishing" ? t("chat-composer.dictate_finishing") : `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`}</span>
    {phase === "listening" && <span role="status" className="sr-only">{t("chat-composer.dictate_listening")}</span>}
    <DictationWave level={level} paused={phase === "finishing"} />
    <button type="button" className="touch-hit flex size-7 shrink-0 items-center justify-center rounded-full bg-ink text-surface transition-[background-color,color,opacity,transform] duration-150 enabled:hover:opacity-90 active:scale-[0.94]" aria-label={t("chat-composer.dictate_stop")} title={t("chat-composer.dictate_stop")} onMouseDown={e => e.preventDefault()} onClick={() => engine.current?.stop()}>{spinner ? <Spinner /> : <Icon name="stop" size={12} />}</button>
  </div>;
}
