import type { FormEvent } from "react";

export type CommandMode = "run" | "steer" | "disabled";
export type RunZone = "local" | "cloud";

export interface CommandBarProps {
  value: string;
  onChange: (value: string) => void;
  onSubmit: () => void;
  mode: CommandMode;
  zone: RunZone;
  onZoneChange: (zone: RunZone) => void;
  cloudEnabled: boolean;
  includeScreen?: boolean;
  onIncludeScreen?: (value: boolean) => void;
  busy?: boolean;
  setupReady?: boolean;
  onOpenSetup?: () => void;
}

export function CommandBar({
  value,
  onChange,
  onSubmit,
  mode,
  zone,
  onZoneChange,
  cloudEnabled,
  includeScreen = false,
  onIncludeScreen,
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
        : zone === "cloud"
          ? "Ask Levo to do something…"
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
      {mode === "run" && zone === "cloud" && onIncludeScreen && (
        <label className="command-option" data-testid="command-screen" title="Requires ScreenFrames consent; nothing is sent until consent is granted">
          <input
            type="checkbox"
            checked={includeScreen}
            onChange={(e) => onIncludeScreen(e.target.checked)}
          />
          Screen
        </label>
      )}
      {mode === "run" && (
        <select
          className="input command-zone"
          data-testid="command-zone"
          aria-label="Privacy zone"
          value={zone}
          onChange={(e) => onZoneChange(e.target.value === "cloud" ? "cloud" : "local")}
          disabled={disabled}
        >
          <option value="local">Local</option>
          <option value="cloud" disabled={!cloudEnabled}>
            Cloud
          </option>
        </select>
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
