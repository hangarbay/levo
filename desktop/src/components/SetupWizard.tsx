import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import type { ConnectionStatus } from "../store";

export interface SetupWizardProps {
  open: boolean;
  onClose: () => void;
  connectionStatus: ConnectionStatus;
  connected: boolean;
  modelReady: boolean;
  permissionsReady: boolean;
  connectionNode: ReactNode;
  modelNode: ReactNode;
  permissionNode: ReactNode;
}

interface StepDef {
  id: string;
  title: string;
  done: boolean;
}

export function SetupWizard({
  open,
  onClose,
  connectionStatus,
  connected,
  modelReady,
  permissionsReady,
  connectionNode,
  modelNode,
  permissionNode,
}: SetupWizardProps) {
  const defaultStep = () => (!connected ? 0 : !modelReady ? 1 : !permissionsReady ? 2 : 3);
  const [step, setStep] = useState(defaultStep);
  const wasOpen = useRef(false);

  useEffect(() => {
    if (open && !wasOpen.current) setStep(defaultStep());
    wasOpen.current = open;
    // The initial step is chosen when the wizard opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  if (!open) return null;
  const steps: StepDef[] = [
    { id: "connection", title: "Connect", done: connected },
    { id: "model", title: "Model", done: modelReady },
    { id: "permissions", title: "Permissions", done: permissionsReady },
    { id: "ready", title: "Ready", done: connected && modelReady && permissionsReady },
  ];
  const current = steps[step] ?? steps[0];

  return (
    <div className="wizard-overlay" role="presentation">
      <section
        className="wizard-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="setup-wizard-title"
        data-testid="setup-wizard"
      >
        <header className="wizard-head">
          <div>
            <h2 id="setup-wizard-title">Levo setup</h2>
            <p className="muted small">
              {connectionStatus === "connected"
                ? "Connection is automatic for the desktop app; complete the steps below."
                : "Connect to the local Levo service, then configure a model and permissions."}
            </p>
          </div>
          <button className="btn small" type="button" data-testid="wizard-close" onClick={onClose}>
            Close
          </button>
        </header>
        <ol className="wizard-steps" aria-label="Setup steps">
          {steps.map((s, i) => (
            <li key={s.id}>
              <button
                type="button"
                className={`wizard-step ${i === step ? "active" : ""} ${s.done ? "done" : ""}`}
                data-testid={`wizard-step-${s.id}`}
                aria-current={i === step ? "step" : undefined}
                onClick={() => setStep(i)}
              >
                <span className="wizard-step-index">{s.done ? "✓" : i + 1}</span>
                {s.title}
              </button>
            </li>
          ))}
        </ol>
        <div className="wizard-body" data-testid={`wizard-body-${current.id}`}>
          {step === 0 && <div className="wizard-step-content">{connectionNode}</div>}
          {step === 1 && (
            <div className="wizard-step-content">
              {connected ? modelNode : <p className="muted">Connect to Levo first to configure a model.</p>}
            </div>
          )}
          {step === 2 && (
            <div className="wizard-step-content">
              {connected ? (
                permissionNode
              ) : (
                <p className="muted">Connect to Levo first to check OS permissions.</p>
              )}
            </div>
          )}
          {step === 3 && (
            <div className="wizard-step-content" data-testid="wizard-ready">
              <h3>You’re ready to use Levo</h3>
              <ul className="wizard-summary">
                <li>{connected ? "Connected to the local Levo service." : "Connection is still required."}</li>
                <li>{modelReady ? "Model is reachable." : "Model is not reachable yet."}</li>
                <li>
                  {permissionsReady
                    ? "Accessibility and screen recording permissions are granted."
                    : "Accessibility or screen recording permission is still needed."}
                </li>
              </ul>
              <p className="muted">
                Type a task in the single input at the top. Cloud runs ask for per-task consent before any redacted
                context leaves this device.
              </p>
            </div>
          )}
        </div>
        <footer className="wizard-footer">
          <button
            className="btn"
            type="button"
            data-testid="wizard-back"
            onClick={() => setStep((s) => Math.max(0, s - 1))}
            disabled={step === 0}
          >
            Back
          </button>
          {step < steps.length - 1 ? (
            <button
              className="btn primary"
              type="button"
              data-testid="wizard-next"
              onClick={() => setStep((s) => Math.min(steps.length - 1, s + 1))}
            >
              Next
            </button>
          ) : (
            <button className="btn primary" type="button" data-testid="wizard-finish" onClick={onClose}>
              Start using Levo
            </button>
          )}
        </footer>
      </section>
    </div>
  );
}
