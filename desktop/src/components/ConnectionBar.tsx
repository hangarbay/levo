import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import type { ConnectionStatus } from "../store";

export interface ConnectionBarProps {
  status: ConnectionStatus;
  error?: string;
  defaultBaseUrl?: string;
  defaultToken?: string;
  onConnect: (baseUrl: string, token: string) => void | Promise<void>;
  onDisconnect?: () => void;
}

const STATUS_LABELS: Record<ConnectionStatus, string> = {
  disconnected: "Disconnected",
  connecting: "Connecting",
  connected: "Connected",
  reconnecting: "Reconnecting",
  error: "Connection failed",
};

export function ConnectionBar({
  status,
  error,
  defaultBaseUrl = "http://127.0.0.1:8787",
  defaultToken = "",
  onConnect,
  onDisconnect,
}: ConnectionBarProps) {
  const [baseUrl, setBaseUrl] = useState(defaultBaseUrl);
  const [token, setToken] = useState(defaultToken);
  useEffect(() => {
    setBaseUrl(defaultBaseUrl);
  }, [defaultBaseUrl]);
  useEffect(() => {
    if (defaultToken) setToken(defaultToken);
  }, [defaultToken]);
  const connected = status === "connected";
  const canConnect = baseUrl.trim() !== "" && token.trim() !== "" && status !== "connecting";

  const onSubmit = (event: FormEvent) => {
    event.preventDefault();
    if (!canConnect) return;
    void onConnect(baseUrl.trim(), token.trim());
  };

  return (
    <form className="connection-bar" data-testid="connection-bar" onSubmit={onSubmit}>
      <div className="connection-fields">
        <label className="field">
          <span className="field-label">Levo server URL (local API)</span>
          <input
            className="input"
            data-testid="connection-base-url"
            name="base-url"
            type="url"
            autoComplete="off"
            spellCheck={false}
            value={baseUrl}
            onChange={(e) => setBaseUrl(e.target.value)}
            placeholder="http://127.0.0.1:8787"
          />
        </label>
        <label className="field">
          <span className="field-label">Levo API token</span>
          <input
            className="input mono"
            data-testid="connection-token"
            name="token"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={token}
            onChange={(e) => setToken(e.target.value)}
            placeholder="paste the levo token"
          />
        </label>
        <div className="connection-buttons">
          <button type="submit" className="btn primary" data-testid="connection-connect" disabled={!canConnect}>
            Connect
          </button>
          {connected && onDisconnect && (
            <button
              type="button"
              className="btn"
              data-testid="connection-disconnect"
              onClick={() => onDisconnect()}
            >
              Disconnect
            </button>
          )}
        </div>
      </div>
      <p className="muted small connection-help">
        These authenticate this desktop window to the local Levo service only; model provider credentials are set in
        Model setup below.
      </p>
      <p
        className={`connection-status status-${status}`}
        role="status"
        aria-live="polite"
        data-testid="connection-status"
      >
        <span className={`conn-dot conn-${status}`} aria-hidden="true" />
        {STATUS_LABELS[status]}
        {connected && <span className="conn-url"> · {baseUrl}</span>}
      </p>
      {error && (
        <p className="inline-error" role="alert" data-testid="connection-error">
          {error}
        </p>
      )}
    </form>
  );
}
