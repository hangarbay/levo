import { useCallback, useEffect, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent } from "react";
import type { ConsentRequest } from "../store";
import { describeScope } from "./ConsentLedger";

export interface OverlayPromptProps {
  value: string;
  onChange: (value: string) => void;
  onSubmit: () => void;
  onStop?: () => void;
  mode: "run" | "steer" | "disabled";
  privacyLabel: string;
  includeScreen: boolean;
  onIncludeScreen: (value: boolean) => void;
  screenSupported: boolean;
  busy?: boolean;
  setupReady?: boolean;
  statusLabel: string;
  statusTone?: "idle" | "working" | "error" | "ready";
  statusDetail?: string;
  error?: string;
  result?: string;
  reviewNode?: React.ReactNode;
  consentRequest?: ConsentRequest | null;
  onGrantConsent?: (request: ConsentRequest) => void | Promise<void>;
  onDenyConsent?: (request: ConsentRequest) => void;
  onOpenDetails: () => void;
  onOpenSetup?: () => void;
  onVoiceDraft?: (text: string) => void;
  onVoiceFinal?: (text: string) => void;
}

type SpeechRecognitionLike = {
  lang: string;
  interimResults: boolean;
  continuous: boolean;
  start: () => void;
  stop: () => void;
  onresult: ((event: SpeechRecognitionEventLike) => void) | null;
  onerror: ((event: unknown) => void) | null;
  onend: (() => void) | null;
};

type SpeechRecognitionEventLike = {
  resultIndex: number;
  results: ArrayLike<{ isFinal: boolean; 0: { transcript: string } }>;
};

function speechRecognition(): (new () => SpeechRecognitionLike) | null {
  if (typeof window === "undefined") return null;
  const w = window as unknown as Record<string, unknown>;
  const ctor = (w.SpeechRecognition ?? w.webkitSpeechRecognition) as (new () => SpeechRecognitionLike) | undefined;
  return ctor ?? null;
}

export function OverlayPrompt({
  value,
  onChange,
  onSubmit,
  onStop,
  mode,
  privacyLabel,
  includeScreen,
  onIncludeScreen,
  screenSupported,
  busy = false,
  setupReady = true,
  statusLabel,
  statusTone = "idle",
  statusDetail,
  error,
  result,
  reviewNode,
  consentRequest,
  onGrantConsent,
  onDenyConsent,
  onOpenDetails,
  onOpenSetup,
  onVoiceDraft,
  onVoiceFinal,
}: OverlayPromptProps) {
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const recognitionRef = useRef<SpeechRecognitionLike | null>(null);
  const [listening, setListening] = useState(false);
  const [voiceSupported] = useState(() => speechRecognition() !== null);
  const disabled = mode === "disabled" || busy;

  useEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 132)}px`;
  }, [value]);

  useEffect(() => () => recognitionRef.current?.stop(), []);

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (disabled || value.trim() === "") return;
    onSubmit();
  };

  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      if (!disabled && value.trim() !== "") onSubmit();
    }
  };

  const stopVoice = useCallback(() => {
    recognitionRef.current?.stop();
    recognitionRef.current = null;
    setListening(false);
  }, []);

  const startVoice = () => {
    const Ctor = speechRecognition();
    if (!Ctor || disabled) return;
    const recognition = new Ctor();
    recognition.lang = navigator.language || "en-US";
    recognition.interimResults = true;
    recognition.continuous = false;
    recognition.onresult = (event) => {
      let finalText = "";
      let interimText = "";
      for (let i = event.resultIndex; i < event.results.length; i += 1) {
        const result = event.results[i];
        if (result.isFinal) finalText += result[0].transcript;
        else interimText += result[0].transcript;
      }
      if (interimText && onVoiceDraft) onVoiceDraft(interimText);
      if (finalText && onVoiceFinal) onVoiceFinal(finalText.trim());
    };
    recognition.onerror = () => stopVoice();
    recognition.onend = () => setListening(false);
    recognitionRef.current = recognition;
    recognition.start();
    setListening(true);
  };

  return (
    <div className="overlay-root" data-view="overlay">
      <section className="overlay-card" data-testid="overlay-card" aria-label="Levo prompt">
        <header className="overlay-head overlay-drag">
          <span className="overlay-brand">{privacyLabel === "Cloud" ? "levo · cloud" : "levo"}</span>
          <span className={`conn-pill conn-${statusTone}`} data-testid="overlay-status">
            {statusLabel}
          </span>
          <div className="overlay-head-actions">
            {onOpenSetup && !setupReady && (
              <button className="overlay-icon" type="button" data-testid="overlay-setup" onClick={onOpenSetup} title="Setup needed">
                ⚙
              </button>
            )}
            <button className="overlay-icon" type="button" data-testid="overlay-details" onClick={onOpenDetails} title="Details, timeline, consents, and memory">
              ⌘
            </button>
          </div>
        </header>
        <form className="overlay-composer" onSubmit={submit}>
          <textarea
            ref={inputRef}
            className="overlay-input"
            data-testid="overlay-input"
            value={value}
            onChange={(e) => onChange(e.target.value)}
            onKeyDown={onKeyDown}
            disabled={disabled}
            rows={1}
            placeholder={
              mode === "steer"
                ? "Steer the current task…"
                : mode === "disabled"
                  ? setupReady
                    ? "Connect to Levo…"
                    : "Finish setup to start…"
                  : "Control computer"
            }
            spellCheck={false}
          />
          <div className="overlay-actions">
            <button
              className="overlay-icon"
              type="button"
              data-testid="overlay-mic"
              onClick={() => (listening ? stopVoice() : startVoice())}
              disabled={!voiceSupported || disabled}
              title={voiceSupported ? (listening ? "Stop voice input" : "Voice input") : "Speech recognition unavailable"}
            >
              {listening ? "■" : "🎙"}
            </button>
            {mode !== "disabled" && screenSupported && onIncludeScreen && (
              <label className="overlay-option" data-testid="overlay-screen" title="Local stays on-device; cloud requires consent">
                <input type="checkbox" checked={includeScreen} onChange={(e) => onIncludeScreen(e.target.checked)} />
                Screen
              </label>
            )}
            <button
              className="btn primary overlay-submit"
              type="submit"
              data-testid="overlay-submit"
              disabled={disabled || value.trim() === ""}
            >
              {busy ? "…" : mode === "steer" ? "Steer" : "Run"}
            </button>
            {onStop && mode !== "disabled" && (
              <button className="btn danger overlay-stop" type="button" data-testid="overlay-stop" onClick={onStop} disabled={busy}>
                Stop
              </button>
            )}
          </div>
        </form>
        {(statusDetail || error || result) && (
          <div className="overlay-status-line" data-testid="overlay-status-detail">
            {error ? <span className="overlay-error">{error}</span> : result ? <span className="overlay-result">{result}</span> : statusDetail}
          </div>
        )}
        {consentRequest && (
          <section className="overlay-consent" data-testid="overlay-consent">
            <p>
              <strong>{consentRequest.provider_id}</strong> wants to send:
            </p>
            <ul>
              {consentRequest.scopes.map((scope) => {
                const info = describeScope(scope);
                return (
                  <li key={scope}>
                    <strong>{info.label}</strong> — {info.detail}
                  </li>
                );
              })}
            </ul>
            <div className="overlay-actions">
              <button className="btn primary" type="button" data-testid="overlay-consent-grant" onClick={() => void onGrantConsent?.(consentRequest)}>
                Grant
              </button>
              <button className="btn danger" type="button" data-testid="overlay-consent-deny" onClick={() => onDenyConsent?.(consentRequest)}>
                Deny
              </button>
            </div>
          </section>
        )}
        {reviewNode && <div className="overlay-review">{reviewNode}</div>}
      </section>
    </div>
  );
}
