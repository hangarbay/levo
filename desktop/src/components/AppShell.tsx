import type { ReactNode } from "react";
import type { ConnectionStatus } from "../store";

export interface AppShellProps {
  commandBar: ReactNode;
  onOpenSetup?: () => void;
  setupReady?: boolean;
  runPanel: ReactNode;
  timelinePanel: ReactNode;
  tasksPanel: ReactNode;
  consentsPanel: ReactNode;
  memoryPanel: ReactNode;
  connectionStatus: ConnectionStatus;
  onShowOverlay?: () => void;
  /** Announced to screen readers when the run/review state changes. */
  liveMessage?: string;
}

const STATUS_LABELS: Record<ConnectionStatus, string> = {
  disconnected: "Disconnected",
  connecting: "Connecting",
  connected: "Connected",
  reconnecting: "Reconnecting",
  error: "Connection failed",
};

export function AppShell({
  commandBar,
  onOpenSetup,
  setupReady = true,
  runPanel,
  timelinePanel,
  tasksPanel,
  consentsPanel,
  memoryPanel,
  connectionStatus,
  onShowOverlay,
  liveMessage,
}: AppShellProps) {
  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="brand">
          <span className="brand-mark" aria-hidden="true">
            ▮
          </span>
          <b>levo</b>
          <span className="brand-sub">desktop control</span>
        </div>
        <div className="topbar-actions">
          {onShowOverlay && (
            <button className="btn small" type="button" data-testid="open-prompt" onClick={onShowOverlay}>
              Prompt
            </button>
          )}
          <span className={`conn-pill conn-${connectionStatus}`} data-testid="app-conn-pill">
            {STATUS_LABELS[connectionStatus]}
          </span>
          {onOpenSetup && (
            <button
              className={`btn small setup-button ${setupReady ? "" : "setup-needed"}`}
              type="button"
              data-testid="open-setup"
              onClick={onOpenSetup}
            >
              {setupReady ? "Setup" : "Setup needed"}
            </button>
          )}
        </div>
      </header>
      <div className="prompt-slot">{commandBar}</div>
      <div className="sr-only" role="status" aria-live="polite" data-testid="app-live">
        {liveMessage ?? ""}
      </div>
      <main className="app-main">
        <div className="app-col app-col-main">
          <section className="panel panel-run" aria-label="Run">
            {runPanel}
          </section>
          <section className="panel panel-timeline" aria-label="Timeline">
            {timelinePanel}
          </section>
        </div>
        <div className="app-col app-col-side">
          <section className="panel" aria-label="Tasks">
            {tasksPanel}
          </section>
          <section className="panel" aria-label="Consents">
            {consentsPanel}
          </section>
          <section className="panel" aria-label="Memory">
            {memoryPanel}
          </section>
        </div>
      </main>
    </div>
  );
}
