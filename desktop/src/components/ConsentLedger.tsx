import { useState } from "react";
import type { Dispatch } from "react";
import { ApiError, errorMessage } from "../api";
import type { ConsentEntry } from "../api";
import type { ConsentRequest, StoreAction } from "../store";

export interface ConsentLedgerClient {
  grantConsent(input: { task_id: string; provider_id: string; scopes: string[] }): Promise<{ ok: true }>;
  revokeConsent(input: { task_id: string; provider_id: string }): Promise<{ ok: true }>;
}

export interface ConsentLedgerProps {
  consents: ConsentEntry[];
  requests: ConsentRequest[];
  error?: string;
  client: ConsentLedgerClient;
  dispatch: Dispatch<StoreAction>;
}

interface ScopeInfo {
  label: string;
  detail: string;
}

/** Names what would leave the device for each consent scope. */
export function describeScope(scope: string): ScopeInfo {
  const norm = scope.replace(/[^a-z]/gi, "").toLowerCase();
  switch (norm) {
    case "redactedcontext":
      return {
        label: "redacted context",
        detail: "redacted screen context and accessibility tree; raw pixels never leave the device",
      };
    case "screenframes":
      return { label: "screen frames", detail: "screenshots of your screen" };
    case "filecontents":
      return { label: "file contents", detail: "contents of files the run reads" };
    case "transcription":
      return { label: "transcription", detail: "speech transcription from your microphone" };
    default:
      return { label: scope.toLowerCase(), detail: "data described by this scope" };
  }
}

function formatGranted(at: number): string {
  if (!at || at <= 0) return "";
  try {
    return new Date(at * 1000).toLocaleString();
  } catch {
    return "";
  }
}

export function ConsentLedger({ consents, requests, error, client, dispatch }: ConsentLedgerProps) {
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [localError, setLocalError] = useState<string | undefined>(undefined);
  const shownError = localError ?? error;

  const grant = async (request: ConsentRequest) => {
    const key = `${request.task_id}:${request.provider_id}`;
    setBusyKey(key);
    setLocalError(undefined);
    try {
      await client.grantConsent({
        task_id: request.task_id,
        provider_id: request.provider_id,
        scopes: request.scopes,
      });
      dispatch({
        type: "consents/granted",
        task_id: request.task_id,
        provider_id: request.provider_id,
        scopes: request.scopes,
        at: Math.floor(Date.now() / 1000),
      });
    } catch (err) {
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "consents/failed", error: message });
    } finally {
      setBusyKey(null);
    }
  };

  const deny = (request: ConsentRequest) => {
    dispatch({
      type: "consentRequest/denied",
      task_id: request.task_id,
      provider_id: request.provider_id,
    });
  };

  const revoke = async (entry: ConsentEntry) => {
    const key = `${entry.task_id}:${entry.provider_id}`;
    setBusyKey(key);
    setLocalError(undefined);
    try {
      await client.revokeConsent({ task_id: entry.task_id, provider_id: entry.provider_id });
      dispatch({ type: "consents/revoked", task_id: entry.task_id, provider_id: entry.provider_id });
    } catch (err) {
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "consents/failed", error: message });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="consent-ledger" data-testid="consent-ledger">
      <h2 className="panel-title">Consent ledger</h2>
      {shownError && (
        <p className="inline-error" role="alert" data-testid="consents-error">
          {shownError}
        </p>
      )}

      {requests.map((request) => {
        const key = `${request.task_id}:${request.provider_id}`;
        return (
          <section
            className="consent-request-card"
            key={key}
            data-testid="consent-request"
            aria-label="Consent requested"
          >
            <div className="consent-request-head">
              <span className="badge badge-consent-request">Consent requested</span>
              <span className="consent-request-provider">
                Task <code>{request.task_id || "unknown"}</code> wants to send data to{" "}
                <strong>{request.provider_id}</strong> — data would leave this device.
              </span>
            </div>
            <p className="consent-request-label">What would leave this device:</p>
            {request.scopes.length === 0 ? (
              <p className="muted small">No scopes were specified in the request.</p>
            ) : (
              <ul className="consent-scope-list">
                {request.scopes.map((scope) => {
                  const info = describeScope(scope);
                  return (
                    <li key={scope}>
                      <strong>{info.label}</strong> <code>{scope}</code> — {info.detail}
                    </li>
                  );
                })}
              </ul>
            )}
            <div className="consent-request-actions">
              <button
                type="button"
                className="btn primary"
                data-testid="consent-grant"
                onClick={() => void grant(request)}
                disabled={busyKey !== null}
              >
                Grant
              </button>
              <button
                type="button"
                className="btn danger"
                data-testid="consent-deny"
                onClick={() => deny(request)}
                disabled={busyKey !== null}
              >
                Deny
              </button>
            </div>
          </section>
        );
      })}

      {consents.length === 0 ? (
        <p className="muted">No consents granted.</p>
      ) : (
        <ul className="consent-rows">
          {consents.map((entry) => {
            const key = `${entry.task_id}:${entry.provider_id}`;
            return (
              <li
                className="consent-row"
                key={key}
                data-testid={`consent-${entry.task_id}-${entry.provider_id}`}
              >
                <div className="consent-main">
                  <div className="consent-title">
                    <strong>{entry.provider_id}</strong>
                    <span className="consent-task">
                      task <code>{entry.task_id}</code>
                    </span>
                  </div>
                  <div className="consent-scopes">
                    {entry.scopes.map((scope) => {
                      const info = describeScope(scope);
                      return (
                        <span className="badge badge-scope" key={scope} title={info.detail}>
                          {info.label}
                        </span>
                      );
                    })}
                  </div>
                  {entry.granted_at > 0 && (
                    <span className="consent-granted">granted {formatGranted(entry.granted_at)}</span>
                  )}
                </div>
                <button
                  type="button"
                  className="btn small danger-ghost"
                  data-testid={`consent-revoke-${entry.task_id}-${entry.provider_id}`}
                  onClick={() => void revoke(entry)}
                  disabled={busyKey !== null}
                  title="Revoke this provider's consent for this task"
                >
                  Revoke
                </button>
              </li>
            );
          })}
        </ul>
      )}
      <p className="muted small consent-note">Consent never carries across tasks; a new task starts with none.</p>
    </div>
  );
}
