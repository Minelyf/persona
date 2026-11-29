import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { Spinner, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

interface Recognition {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  onstart: (() => void) | null;
  onresult: ((event: { results: SpeechRecognitionResultList }) => void) | null;
  onend: (() => void) | null;
  onerror: ((event: { error: string }) => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
}

export function ComposerDictation({ onText, onActive, className }: { onActive: (active: boolean) => void; onText: (text: string) => void; className: string }) {
  const browser = window as Window & {
    SpeechRecognition?: new () => Recognition;
    webkitSpeechRecognition?: new () => Recognition;
  };
  const Recognizer = browser.SpeechRecognition ?? browser.webkitSpeechRecognition;
  const active = useRef<Recognition | null>(null);
  const [phase, setPhase] = useState<"idle" | "starting" | "listening" | "finishing">("idle");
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
  return <div className="flex min-w-0 max-w-[48%] items-center rounded-full data-[active=true]:bg-hover" data-active={phase !== "idle"}>
    {phase !== "idle" && <span className="min-w-0 truncate ps-3 pe-1 text-xs text-ink-2">
      <span role="status" className={preview && phase === "listening" ? "sr-only" : undefined}>{status}</span>
      {phase === "listening" && preview}
    </span>}
    <button type="button" className={className} title={label} aria-label={label} aria-pressed={phase !== "idle"}
      disabled={phase === "finishing"} onMouseDown={event => event.preventDefault()} onClick={toggle}>
      {phase === "finishing" ? <Spinner /> : <Icon name={phase === "idle" ? "mic" : "stop"} size={15} stroke={2}
        className={phase === "idle" ? "text-ink-2" : "text-accent-ink"}/>}
    </button>
  </div>;
}
