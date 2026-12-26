import type { FormEvent } from "react";

export type CommandMode = "run" | "steer" | "disabled";
export type RunZone = "local" | "cloud";

export interface CommandBarProps {
  value: string;
  onChange: (value: string) => void;
  onSubmit: () => void;
  mode: CommandMode;
  /** Derived from the configured provider; not a user choice. */
  privacyLabel: string;
  includeScreen: boolean;
  onIncludeScreen: (value: boolean) => void;
  screenSupported: boolean;
  busy?: boolean;
  setupReady?: boolean;
  onOpenSetup?: () => void;
}

export function CommandBar({
  value,
  onChange,
  onSubmit,
  mode,
  privacyLabel,
  includeScreen,
  onIncludeScreen,
  screenSupported,
  busy = false,
  setupReady = true,
  onOpenSetup,
}: CommandBarProps) {
  const disabled = mode === "disabled" || busy;
  const placeholder =
    mode === "steer"
      ? "Steer the current run…"
      : mode === "disabled"
        ? setupReady
          ? "Connect to Levo to start a run"
          : "Finish setup to start a run"
          : "Ask Levo to do something…";

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (disabled || value.trim() === "") return;
    onSubmit();
  };

  return (
    <form className="command-bar" data-testid="command-bar" onSubmit={submit}>
      <label className="sr-only" htmlFor="command-input">
        {mode === "steer" ? "Steer the current run" : "Task"}
      </label>
      <input
        id="command-input"
        className="input command-input"
        data-testid="command-input"
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        disabled={disabled}
        autoComplete="off"
        spellCheck={false}
      />
      {mode === "run" && (
        <span className="privacy-badge" data-testid="command-privacy" title="Derived from the configured model provider">
          {privacyLabel}
        </span>
      )}
      {mode === "run" && screenSupported && onIncludeScreen && (
        <label className="command-option" data-testid="command-screen" title="For local runs the screenshot stays on-device; for cloud runs it requires ScreenFrames consent">
          <input
            type="checkbox"
            checked={includeScreen}
            onChange={(e) => onIncludeScreen(e.target.checked)}
          />
          Screen
        </label>
      )}
      {mode === "disabled" && !setupReady && onOpenSetup ? (
        <button className="btn small" type="button" data-testid="command-setup" onClick={onOpenSetup}>
          Setup
        </button>
      ) : (
        <button
          className="btn primary command-submit"
          type="submit"
          data-testid="command-submit"
          disabled={disabled || value.trim() === ""}
        >
          {busy ? "Working…" : mode === "steer" ? "Steer" : "Run"}
        </button>
      )}
      {mode === "steer" && (
        <span className="sr-only" role="status">
          Steering the current run
        </span>
      )}
    </form>
  );
}
