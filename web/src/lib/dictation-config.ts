import { useSyncExternalStore } from "react";

export type DictationMode = "auto" | "hub" | "device";
export type DictationConfig = { mode: DictationMode; extension: string; ready: boolean; supported: boolean };
type AssistantDictation = { dictation_transcription_mode?: unknown; dictation_transcription_extension?: unknown; dictation_transcription_ready?: unknown };
const initial: DictationConfig = { mode: "auto", extension: "", ready: false, supported: false };
let current = initial;
let generation = 0;
let pending: Promise<void> | undefined;
let watchingOwner = false;
const listeners = new Set<() => void>();
export function getDictationConfig(): DictationConfig { return current; }
export function hubDictationAvailable(): boolean {
  return current.supported && current.mode !== "device" && current.ready && window.isSecureContext === true && typeof navigator.mediaDevices?.getUserMedia === "function";
}
export function useDictationConfig(): DictationConfig { return useSyncExternalStore(subscribe, getDictationConfig, () => initial); }
function subscribe(callback: () => void) { listeners.add(callback); return () => { listeners.delete(callback); }; }
export function applyAssistantDictationConfig(info: AssistantDictation): void {
  const mode = info.dictation_transcription_mode;
  current = mode === "auto" || mode === "hub" || mode === "device"
    ? { mode, extension: typeof info.dictation_transcription_extension === "string" ? info.dictation_transcription_extension : "", ready: info.dictation_transcription_ready === true, supported: true }
    : initial;
  generation++;
  listeners.forEach(callback => callback());
}
export function warmDictationConfig(): Promise<void> {
  if (pending) return pending;
  const previous = generation;
  pending = import("./api").then(async ({ api, credentialOwner, subscribeCredentialOwner }) => {
    if (!watchingOwner) { watchingOwner = true; subscribeCredentialOwner(() => applyAssistantDictationConfig({})); }
    const owner = credentialOwner();
    const info = await api<AssistantDictation>("/assistant", { skipManagerSelection: true });
    if (previous === generation && owner === credentialOwner()) applyAssistantDictationConfig(info);
  }).catch(() => {}).finally(() => { pending = undefined; });
  return pending;
}
