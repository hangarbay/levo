import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import type { LevoApi, ModelStatus, ProviderKind } from "../api";
import type { StoreAction } from "../store";

export interface ModelSetupProps {
  model?: ModelStatus;
  error?: string;
  client: LevoApi;
  dispatch: (action: StoreAction) => void;
  loginPollMs?: number;
}

interface ProviderPreset {
  kind: ProviderKind;
  label: string;
  providerId: string;
  baseUrl: string;
  modelId: string;
  cloud: boolean;
  login?: boolean;
}

// Order matters: OpenAI, Anthropic, other providers, then Ollama last.
export const PROVIDER_PRESETS: ProviderPreset[] = [
  {
    kind: "openai",
    label: "OpenAI (API key)",
    providerId: "openai",
    baseUrl: "https://api.openai.com",
    modelId: "gpt-4o-mini",
    cloud: true,
  },
  {
    kind: "chatgpt",
    label: "ChatGPT subscription (browser login)",
    providerId: "chatgpt",
    baseUrl: "",
    modelId: "gpt-5.1-codex",
    cloud: true,
    login: true,
  },
  {
    kind: "anthropic",
    label: "Anthropic (API key)",
    providerId: "anthropic",
    baseUrl: "https://api.anthropic.com",
    modelId: "claude-3-5-sonnet-latest",
    cloud: true,
  },
  {
    kind: "openai-compatible",
    label: "Other provider (OpenAI-compatible)",
    providerId: "openai-compatible",
    baseUrl: "",
    modelId: "",
    cloud: true,
  },
  {
    kind: "local",
    label: "Ollama / local runtime",
    providerId: "ollama",
    baseUrl: "http://127.0.0.1:11434",
    modelId: "llama3",
    cloud: false,
  },
];

function presetFor(kind: ProviderKind): ProviderPreset {
  return PROVIDER_PRESETS.find((p) => p.kind === kind) ?? PROVIDER_PRESETS[PROVIDER_PRESETS.length - 1];
}

export function ModelSetup({ model, error, client, dispatch, loginPollMs = 1000 }: ModelSetupProps) {
  const [kind, setKind] = useState<ProviderKind>(model?.provider_kind ?? "local");
  const [providerId, setProviderId] = useState(model?.provider_id || "ollama");
  const [baseUrl, setBaseUrl] = useState(model?.base_url || "http://127.0.0.1:11434");
  const [modelId, setModelId] = useState(model?.model_id || "llama3");
  const [apiKey, setApiKey] = useState("");
  const [supportsVision, setSupportsVision] = useState(false);
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [login, setLogin] = useState<{ id: string; authUrl: string; status: string } | null>(null);

  useEffect(() => {
    if (!model) return;
    setKind(model.provider_kind);
    if (model.provider_id) setProviderId(model.provider_id);
    if (model.base_url) setBaseUrl(model.base_url);
    if (model.model_id) setModelId(model.model_id);
    setSupportsVision(Boolean(model.supports_screen));
  }, [model?.provider_kind, model?.provider_id, model?.base_url, model?.model_id, model?.supports_screen]);

  const preset = presetFor(kind);
  const cloud = preset.cloud;
  const isLogin = preset.login === true;
  const sameProvider = model?.provider_kind === kind && model?.provider_id === providerId.trim();
  const keyStored = Boolean(model?.has_credential && sameProvider);
  const needsKey = cloud && !isLogin && !keyStored;
  const canSave = modelId.trim() !== "" && (isLogin || baseUrl.trim() !== "") && (!needsKey || apiKey.trim() !== "") && !busy;

  useEffect(() => {
    if (!login || login.status !== "pending") return;
    let cancelled = false;
    const timer = window.setInterval(() => {
      void client
        .getChatGPTLogin(login.id)
        .then(async (state) => {
          if (cancelled) return;
          if (state.status === "completed") {
            setLogin(null);
            const next = await client.getModel();
            dispatch({ type: "model/fetched", model: next });
          } else if (state.status === "failed") {
            setLogin(null);
            const message = state.error || "ChatGPT sign-in failed";
            dispatch({ type: "model/failed", error: message });
            setLocalError(message);
          }
        })
        .catch((err) => {
          if (cancelled) return;
          const message = err instanceof Error ? err.message : String(err);
          setLogin(null);
          dispatch({ type: "model/failed", error: message });
          setLocalError(message);
        });
    }, loginPollMs);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [login, client, dispatch, loginPollMs]);

  const chooseKind = (next: ProviderKind) => {
    setKind(next);
    const p = presetFor(next);
    setProviderId(p.providerId);
    setBaseUrl(p.baseUrl);
    setModelId(p.modelId);
    setApiKey("");
    setSupportsVision(next !== "local");
    setLocalError(null);
  };

  const refresh = async () => {
    setBusy(true);
    setLocalError(null);
    try {
      const next = await client.getModel();
      dispatch({ type: "model/fetched", model: next });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      dispatch({ type: "model/failed", error: message });
      setLocalError(message);
    } finally {
      setBusy(false);
    }
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!canSave) return;
    setBusy(true);
    setLocalError(null);
    if (isLogin) {
      try {
        const started = await client.startChatGPTLogin({
          provider_id: preset.providerId,
          model_id: modelId.trim(),
        });
        setLogin({ id: started.login_id, authUrl: started.auth_url, status: "pending" });
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        dispatch({ type: "model/failed", error: message });
        setLocalError(message);
      } finally {
        setBusy(false);
      }
      return;
    }
    try {
      const next = await client.configureModel({
        provider_kind: kind,
        provider_id: providerId.trim() || preset.providerId,
        model_id: modelId.trim(),
        base_url: baseUrl.trim(),
        ...(cloud && apiKey.trim() !== "" ? { api_key: apiKey.trim() } : {}),
        supports_vision: kind === "local" ? supportsVision : true,
      });
      setApiKey("");
      dispatch({ type: "model/fetched", model: next });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      dispatch({ type: "model/failed", error: message });
      setLocalError(message);
    } finally {
      setBusy(false);
    }
  };

  const reachable = model?.reachable === true;
  const shownError = localError || error || model?.error;

  return (
    <section className="panel model-setup" aria-labelledby="model-setup-heading" data-testid="model-setup">
      <div className="panel-heading">
        <h2 id="model-setup-heading">Model setup</h2>
        <span className={`badge model-status ${reachable ? "model-ready" : "model-down"}`} data-testid="model-status">
          {reachable ? "Model ready" : cloud ? "Cloud model not ready" : "Local model not reachable"}
        </span>
      </div>
      <p className="muted">
        Choose the model provider here. The <strong>Server URL and token</strong> in the connection bar above are
        separate: they authenticate this desktop window to the local Levo service on 127.0.0.1. They are not model
        provider credentials.
      </p>
      <form className="model-form" onSubmit={(e) => void save(e)}>
        <label className="field">
          <span className="field-label">Provider</span>
          <select
            className="input"
            data-testid="model-provider-kind"
            value={kind}
            onChange={(e) => chooseKind(e.target.value as ProviderKind)}
          >
            {PROVIDER_PRESETS.map((p) => (
              <option key={p.kind} value={p.kind}>
                {p.label}
              </option>
            ))}
          </select>
        </label>
        {(kind === "local" || kind === "openai-compatible") && (
          <label className="field">
            <span className="field-label">Provider id</span>
            <input
              className="input"
              data-testid="model-provider"
              value={providerId}
              onChange={(e) => setProviderId(e.target.value)}
              placeholder={preset.providerId}
              spellCheck={false}
            />
          </label>
        )}
        {!isLogin && (
          <label className="field grow">
            <span className="field-label">
              {cloud ? "Provider API base URL (https)" : "Local endpoint (loopback only)"}
            </span>
            <input
              className="input mono"
              data-testid="model-base-url"
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
              placeholder={cloud ? "https://…" : preset.baseUrl}
              spellCheck={false}
            />
          </label>
        )}
        <label className="field">
          <span className="field-label">Model id</span>
          <input
            className="input mono"
            data-testid="model-id"
            value={modelId}
            onChange={(e) => setModelId(e.target.value)}
            placeholder={preset.modelId || "model-id"}
            spellCheck={false}
          />
        </label>
        {cloud && !isLogin && (
          <label className="field grow">
            <span className="field-label">API key (stored in OS keychain)</span>
            <input
              className="input mono"
              data-testid="model-api-key"
              type="password"
              autoComplete="off"
              spellCheck={false}
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder={keyStored ? "Stored — leave blank to keep" : "Paste provider API key"}
            />
          </label>
        )}
        {kind === "local" && (
          <label className="command-option" data-testid="model-vision-option">
            <input
              type="checkbox"
              checked={supportsVision}
              onChange={(e) => setSupportsVision(e.target.checked)}
            />
            Supports screen images (Vision)
          </label>
        )}
        <div className="connection-buttons">
          <button className="btn primary" type="submit" data-testid="model-save" disabled={!canSave}>
            {busy ? "Checking…" : isLogin ? (keyStored ? "Sign in again with ChatGPT" : "Sign in with ChatGPT") : "Test & save"}
          </button>
          <button className="btn" type="button" data-testid="model-retest" onClick={() => void refresh()} disabled={busy}>
            Check connection
          </button>
        </div>
      </form>

      {kind === "openai" && (
        <p className="setup-note" data-testid="provider-guidance">
          OpenAI API access is separate from a ChatGPT subscription. ChatGPT Plus/Pro does not include API calls; use
          an API key from platform.openai.com, and note usage is billed by OpenAI.
        </p>
      )}
      {kind === "chatgpt" && (
        <div className="setup-note" data-testid="provider-guidance">
          ChatGPT subscription sign-in uses OpenAI’s official OAuth loopback PKCE flow (the same public client as the
          Codex CLI). Levo never asks for your ChatGPT password; only the OAuth token bundle is stored in your OS
          keychain and refreshed automatically. ChatGPT plan limits apply, and this subscription is separate from
          OpenAI API billing.
          {login && (
            <p className="login-pending" data-testid="chatgpt-login-pending">
              Waiting for browser sign-in…{" "}
              <a href={login.authUrl} target="_blank" rel="noreferrer">
                Open the ChatGPT sign-in page
              </a>
            </p>
          )}
        </div>
      )}
      {kind === "anthropic" && (
        <p className="setup-note" data-testid="provider-guidance">
          Anthropic API access is separate from a Claude Pro/Max subscription. Use an Anthropic API key from
          console.anthropic.com; Levo sends it only in the provider’s auth header.
        </p>
      )}
      {kind === "openai-compatible" && (
        <p className="setup-note" data-testid="provider-guidance">
          Other OpenAI-compatible providers (for example OpenRouter, Groq, Together) need an https base URL without
          <code>/v1</code>, a model id, and their API key. Provider id is shown in consent and audit entries.
        </p>
      )}
      {kind === "local" && (
        <p className="setup-note" data-testid="provider-guidance">
          Ollama, llama.cpp, vLLM, or LM Studio on this machine. Only loopback endpoints are accepted and no API key
          is needed; screen context never leaves the device for local runs.
        </p>
      )}
      {cloud && (
        <p className="setup-note consent-note" data-testid="cloud-consent-note">
          Cloud provider: nothing leaves this device until you grant per-task consent for a Cloud run. After consent,
          only the redacted extract is sent; Test &amp; save performs a synthetic health check with no user data.
        </p>
      )}
      {shownError && (
        <p className="inline-error" role="alert" data-testid="model-error">
          {shownError}
        </p>
      )}
      <p className="muted small">
        Model changes apply immediately and are saved in the local Levo store (credentials stay in the OS keychain
        and are never shown again).
      </p>
      <ol className="setup-steps">
        <li>Pick a provider and fill in its endpoint, model id, and (for cloud) API key or ChatGPT sign-in.</li>
        <li>Choose Test &amp; save / Sign in, grant macOS permissions below, and check both show ready.</li>
        <li>For cloud runs choose the Cloud privacy zone so Levo pauses for per-task consent first.</li>
      </ol>
    </section>
  );
}
