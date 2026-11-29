import { type RefObject, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n";
import { Spinner, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

interface Recognition {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  onspeechstart: (() => void) | null;
  onspeechend: (() => void) | null;
  onstart: (() => void) | null;
  onresult: ((event: { results: SpeechRecognitionResultList }) => void) | null;
  onend: (() => void) | null;
  onerror: ((event: { error: string }) => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
}

export function ComposerDictation({ strip, onText, onActive, className }: { strip: RefObject<HTMLDivElement | null>; onActive: (active: boolean) => void; onText: (text: string) => void; className: string }) {
  const browser = window as Window & {
    SpeechRecognition?: new () => Recognition;
    webkitSpeechRecognition?: new () => Recognition;
  };
  const Recognizer = browser.SpeechRecognition ?? browser.webkitSpeechRecognition;
  const active = useRef<Recognition | null>(null);
  const [phase, setPhase] = useState<"idle" | "starting" | "listening" | "finishing">("idle");
  const pattern = useId();
  const [speaking, setSpeaking] = useState(false);
  const [preview, setPreview] = useState("");
  const insert = useRef(onText);
  useLayoutEffect(() => { insert.current = onText; });
  useLayoutEffect(() => () => {
    const current = active.current;
    active.current = null;
    current?.abort();
    onActive(false);
  }, [onActive]);
  if (!Recognizer) return null;
  const label = phase === "idle" ? t("chat-composer.dictate") : phase === "finishing" ? t("chat-composer.dictate_finishing") : t("chat-composer.dictate_stop");
  function toggle() {
    if (active.current) {
      setPhase("finishing");
      try { active.current.stop(); } catch { active.current?.abort(); }
      return;
    }
    if (!Recognizer) return;
    const session = new Recognizer();
    let transcript = "";
    function finish(error?: string) {
      if (active.current !== session) return;
      active.current = null;
      onActive(false);
      setPhase("idle");
      if (transcript.trim()) insert.current(transcript.trim());
      if (error || !transcript.trim()) toast(error === "not-allowed" || error === "service-not-allowed"
        ? t("chat-composer.dictate_permission") : t("chat-composer.dictate_retry"), "error");
    }
    active.current = session;
    onActive(true);
    session.lang = document.documentElement.lang || navigator.language;
    session.continuous = true;
    session.interimResults = true;
    session.onstart = () => {
      if (active.current === session) setPhase(previous => previous === "starting" ? "listening" : previous);
    };
    setSpeaking(false);
    session.onspeechstart = () => { if (active.current === session) setSpeaking(true); };
    session.onspeechend = () => { if (active.current === session) setSpeaking(false); };
    session.onresult = ({ results }) => {
      if (active.current !== session) return;
      setPreview(Array.from(results, result => result[0].transcript).join(""));
      transcript = Array.from(results).filter(result => result.isFinal).map(result => result[0].transcript).join("");
    };
    session.onend = () => finish();
    session.onerror = ({ error }) => finish(error);
    setPreview("");
    setPhase("starting");
    try { session.start(); } catch { finish("start"); }
  }
  const status = phase === "starting" ? t("chat-composer.dictate_starting")
    : phase === "finishing" ? t("chat-composer.dictate_finishing") : t("chat-composer.dictate_listening");
  return <>
    {phase !== "idle" && strip.current && createPortal(
      <div className="mx-2 flex min-w-0 flex-col gap-1 py-1 text-accent-ink" data-dictation-strip>
        <div className="flex min-w-0 items-baseline gap-2 text-xs">
          <span role="status" className="shrink-0 text-ink-2">{status}</span>
          <span dir="auto" className="min-w-0 truncate text-ink-3">{preview}</span>
        </div>
        <svg aria-hidden="true" width="100%" height="18" className="block overflow-hidden">
          <defs><pattern id={pattern} width="64" height="18" patternUnits="userSpaceOnUse">
            <path d="M0 9 Q4 9 6 7 T12 9 Q15 15 18 9 T24 9 Q27 -3 30 9 T36 9 Q39 16 42 9 T48 9 Q51 5 54 9 T60 9 H64"
              fill="none" stroke="currentColor" strokeWidth="1.5" />
          </pattern></defs>
          <rect width="100%" height="18" fill={`url(#${pattern})`} className="dictation-wave"
            data-speaking={speaking && phase === "listening"} />
        </svg>
      </div>, strip.current)}
    <button type="button" className={className} title={label} aria-label={label} aria-pressed={phase !== "idle"}
      disabled={phase === "finishing"} onMouseDown={event => event.preventDefault()} onClick={toggle}>
      {phase === "finishing" ? <Spinner /> : <Icon name={phase === "idle" ? "mic" : "stop"} size={15} stroke={2}
        className={phase === "idle" ? "text-ink-2" : "text-accent-ink"}/>}
    </button>
  </>;
}
