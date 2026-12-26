import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import type { LevoApi, ModelStatus } from "../api";
import type { StoreAction } from "../store";

export interface ModelSetupProps {
  model?: ModelStatus;
  error?: string;
  client: LevoApi;
  dispatch: (action: StoreAction) => void;
}

const DEFAULT_BASE_URL = "http://127.0.0.1:11434";
const DEFAULT_MODEL = "llama3";

export function ModelSetup({ model, error, client, dispatch }: ModelSetupProps) {
  const [provider, setProvider] = useState("ollama");
  const [baseUrl, setBaseUrl] = useState(DEFAULT_BASE_URL);
  const [modelId, setModelId] = useState(DEFAULT_MODEL);
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);

  useEffect(() => {
    if (!model) return;
    if (model.provider_id) setProvider(model.provider_id);
    if (model.base_url) setBaseUrl(model.base_url);
    if (model.model_id) setModelId(model.model_id);
  }, [model?.provider_id, model?.base_url, model?.model_id]);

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
    if (!modelId.trim() || !baseUrl.trim() || busy) return;
    setBusy(true);
    setLocalError(null);
    try {
      const next = await client.configureModel({
        provider_id: provider.trim() || "ollama",
        model_id: modelId.trim(),
        base_url: baseUrl.trim(),
      });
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
          {reachable ? "Local model ready" : "Local model not reachable"}
        </span>
      </div>
      <p className="muted">
        Levo runs locally and talks only to a loopback OpenAI-compatible runtime (Ollama, llama.cpp, vLLM, or LM
        Studio). No API key or secret is entered here; credentials for future cloud providers stay in the OS keychain.
      </p>
      <ol className="setup-steps">
        <li>Start a local model runtime on this machine and note its endpoint.</li>
        <li>Enter the endpoint and model id below, then choose Test &amp; save.</li>
        <li>Grant macOS permissions below and start a run when both show ready.</li>
      </ol>
      <form className="model-form" onSubmit={(e) => void save(e)}>
        <label className="field">
          <span className="field-label">Provider id</span>
          <input
            className="input"
            data-testid="model-provider"
            value={provider}
            onChange={(e) => setProvider(e.target.value)}
            placeholder="ollama"
            spellCheck={false}
          />
        </label>
        <label className="field grow">
          <span className="field-label">Local endpoint (loopback only)</span>
          <input
            className="input mono"
            data-testid="model-base-url"
            value={baseUrl}
            onChange={(e) => setBaseUrl(e.target.value)}
            placeholder={DEFAULT_BASE_URL}
            spellCheck={false}
          />
        </label>
        <label className="field">
          <span className="field-label">Model id</span>
          <input
            className="input mono"
            data-testid="model-id"
            value={modelId}
            onChange={(e) => setModelId(e.target.value)}
            placeholder={DEFAULT_MODEL}
            spellCheck={false}
          />
        </label>
        <div className="connection-buttons">
          <button
            className="btn primary"
            type="submit"
            data-testid="model-save"
            disabled={busy || !modelId.trim() || !baseUrl.trim()}
          >
            {busy ? "Checking…" : "Test & save"}
          </button>
          <button className="btn" type="button" data-testid="model-retest" onClick={() => void refresh()} disabled={busy}>
            Check connection
          </button>
        </div>
      </form>
      {shownError && (
        <p className="inline-error" role="alert" data-testid="model-error">
          {shownError}
        </p>
      )}
      <p className="muted small">
        Model changes apply immediately and are saved in the local Levo store. Non-loopback endpoints are rejected so
        screen context cannot silently leave this device.
      </p>
    </section>
  );
}
