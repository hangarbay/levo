import { useState } from "react";
import type { LevoApi } from "../api";
import type { StoreAction } from "../store";

const LABELS: Record<string, { label: string; detail: string }> = {
  accessibility: {
    label: "Accessibility",
    detail: "Required to inspect the frontmost app and safely target actions.",
  },
  "screen-recording": {
    label: "Screen recording",
    detail: "Required to capture local observations for supervised runs.",
  },
  microphone: {
    label: "Microphone",
    detail: "Only needed if you use voice input.",
  },
};

export interface PermissionSetupProps {
  permissions: Record<string, string>;
  permissionsError?: string;
  permissionRequests?: Record<string, string>;
  client: LevoApi;
  dispatch: (action: StoreAction) => void;
}

export function PermissionSetup({
  permissions,
  permissionsError,
  permissionRequests = {},
  client,
  dispatch,
}: PermissionSetupProps) {
  const [busy, setBusy] = useState<string | null>(null);
  const [requestError, setRequestError] = useState<string | null>(null);
  const ordered = ["accessibility", "screen-recording", "microphone"];

  const refresh = async () => {
    try {
      dispatch({ type: "permissions/fetched", permissions: await client.getPermissions() });
    } catch (error) {
      dispatch({ type: "permissions/failed", error: error instanceof Error ? error.message : String(error) });
    }
  };

  const request = async (permission: string) => {
    setBusy(permission);
    setRequestError(null);
    try {
      const result = await client.requestPermission(permission);
      dispatch({ type: "permission/requested", permission, state: result.state });
      await refresh();
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      dispatch({ type: "permission/requestFailed", permission, error: message });
      setRequestError(message);
      await refresh();
    } finally {
      setBusy(null);
    }
  };

  return (
    <section className="panel permission-panel" aria-labelledby="permission-heading" data-testid="permission-setup">
      <div className="panel-heading">
        <h2 id="permission-heading">Mac permissions</h2>
        <button className="btn small" type="button" onClick={() => void refresh()} disabled={busy !== null}>
          Refresh
        </button>
      </div>
      <p className="muted">Levo asks macOS to open System Settings only when you choose a permission below.</p>
      {(permissionsError || requestError) && <p className="inline-error" role="alert">{requestError || permissionsError}</p>}
      <div className="permission-list">
        {ordered.map((name) => {
          const info = LABELS[name];
          const state = permissions[name] ?? "unknown";
          const optional = name === "microphone";
          return (
            <article className="permission-row" key={name} data-testid={`permission-${name}`}>
              <div className="permission-copy">
                <div className="permission-title">
                  <strong>{info.label}</strong>
                  <span className={`badge permission-state permission-${state}`} data-testid={`permission-state-${name}`}>
                    {state}
                  </span>
                  {optional && <span className="muted small">optional</span>}
                </div>
                <p className="muted small">{info.detail}</p>
                {permissionRequests[name] && permissionRequests[name] !== state && (
                  <p className="muted small">Settings opened; current status: {state}.</p>
                )}
              </div>
              <button
                className="btn small"
                type="button"
                disabled={busy !== null}
                onClick={() => void request(name)}
              >
                {busy === name ? "Opening…" : state === "granted" ? "Review in Settings" : "Open Settings"}
              </button>
            </article>
          );
        })}
      </div>
      <p className="permission-note muted small">
        Levo runs actions only after permissions are granted and each consequential action is reviewed.
      </p>
    </section>
  );
}
