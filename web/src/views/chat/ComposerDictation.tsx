import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

interface Recognition {
  lang: string;
  continuous: boolean;
  onresult: ((event: { results: SpeechRecognitionResultList }) => void) | null;
  onend: (() => void) | null;
  onerror: ((event: { error: string }) => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
}

export function ComposerDictation({ onText, className }: { onText: (text: string) => void; className: string }) {
  const browser = window as Window & {
    SpeechRecognition?: new () => Recognition;
    webkitSpeechRecognition?: new () => Recognition;
  };
  const Recognizer = browser.SpeechRecognition ?? browser.webkitSpeechRecognition;
  const active = useRef<Recognition | null>(null);
  const [phase, setPhase] = useState<"idle" | "listening" | "finishing">("idle");
  const insert = useRef(onText);
  useLayoutEffect(() => { insert.current = onText; });
  useLayoutEffect(() => () => {
    const current = active.current;
    active.current = null;
    current?.abort();
  }, []);
  if (!Recognizer) return null;
  const label = phase === "idle" ? t("chat-composer.dictate") : phase === "listening" ? t("chat-composer.dictate_stop") : t("chat-composer.dictate_finishing");
  function toggle() {
    if (active.current) {
      setPhase("finishing");
      active.current.stop();
      return;
    }
    if (!Recognizer) return;
    const session = new Recognizer();
    let transcript = "";
    function finish(error?: string) {
      if (active.current !== session) return;
      active.current = null;
      setPhase("idle");
      if (transcript.trim()) insert.current(transcript.trim());
      if (error || !transcript.trim()) toast(error === "not-allowed" || error === "service-not-allowed"
        ? t("chat-composer.dictate_permission") : t("chat-composer.dictate_retry"), "error");
    }
    active.current = session;
    session.lang = document.documentElement.lang || navigator.language;
    session.continuous = true;
    session.onresult = ({ results }) => {
      transcript = Array.from(results).filter(result => result.isFinal).map(result => result[0].transcript).join("");
    };
    session.onend = () => finish();
    session.onerror = ({ error }) => finish(error);
    setPhase("listening");
    try { session.start(); } catch { finish("start"); }
  }
  return <button type="button" className={className} title={label} aria-label={label} aria-pressed={phase !== "idle"}
    disabled={phase === "finishing"} onMouseDown={event => event.preventDefault()} onClick={toggle}>
    <Icon name={phase === "idle" ? "mic" : "stop"} size={15} stroke={2} />
  </button>;
}
