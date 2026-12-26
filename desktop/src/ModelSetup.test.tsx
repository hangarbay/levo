import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ModelSetup } from "./components/ModelSetup";
import type { LevoApi, ModelStatus } from "./api";

function fakeClient(overrides: Partial<LevoApi> = {}): LevoApi {
  return {
    getModel: vi.fn(async (): Promise<ModelStatus> => ({
      provider_kind: "local",
      provider_id: "ollama",
      model_id: "llama3",
      base_url: "http://127.0.0.1:11434",
      auth_mode: "LocalSocket",
      has_credential: false,
      consent_required: false,
      supports_screen: false,
      reachable: false,
      error: "provider unavailable",
    })),
    configureModel: vi.fn(async (config): Promise<ModelStatus> => ({
      provider_kind: config.provider_kind,
      provider_id: config.provider_id ?? "ollama",
      model_id: config.model_id,
      base_url: config.base_url,
      auth_mode: config.provider_kind === "local" ? "LocalSocket" : "ApiKey",
      has_credential: config.provider_kind !== "local",
      consent_required: config.provider_kind !== "local",
      supports_screen: false,
      reachable: true,
    })),
    ...overrides,
  } as unknown as LevoApi;
}

const cloudStored: ModelStatus = {
  provider_kind: "openai",
  provider_id: "openai",
  model_id: "gpt-4o-mini",
  base_url: "https://api.openai.com",
  auth_mode: "ApiKey",
  has_credential: true,
  consent_required: true,
  supports_screen: false,
  reachable: false,
  error: "status 401",
};

const localUnreachable: ModelStatus = {
  provider_kind: "local",
  provider_id: "ollama",
  model_id: "llama3",
  base_url: "http://127.0.0.1:11434",
  auth_mode: "LocalSocket",
  has_credential: false,
  consent_required: false,
  supports_screen: false,
  reachable: false,
  error: "provider unavailable",
};

describe("ModelSetup", () => {
  it("orders providers OpenAI, Anthropic, other, then Ollama last", () => {
    render(<ModelSetup model={localUnreachable} client={fakeClient()} dispatch={vi.fn()} />);
    const options = Array.from(screen.getByTestId("model-provider-kind").querySelectorAll("option")).map(
      (o) => o.textContent,
    );
    expect(options).toEqual([
      "OpenAI (API key)",
      "ChatGPT subscription (browser login)",
      "Anthropic (API key)",
      "Other provider (OpenAI-compatible)",
      "Ollama / local runtime",
    ]);
  });

  it("shows the OpenAI API-vs-subscription note and stores the key out of the UI", async () => {
    const client = fakeClient();
    const dispatch = vi.fn();
    render(<ModelSetup model={localUnreachable} client={client} dispatch={dispatch} />);
    fireEvent.change(screen.getByTestId("model-provider-kind"), { target: { value: "openai" } });
    expect(screen.getByTestId("provider-guidance")).toHaveTextContent(
      "OpenAI API access is separate from a ChatGPT subscription",
    );
    expect(screen.getByTestId("cloud-consent-note")).toBeInTheDocument();
    expect(screen.getByTestId("model-api-key")).toHaveAttribute("type", "password");

    fireEvent.change(screen.getByTestId("model-id"), { target: { value: "gpt-4o-mini" } });
    fireEvent.change(screen.getByTestId("model-api-key"), { target: { value: "sk-secret-value-123" } });
    fireEvent.click(screen.getByTestId("model-save"));

    await waitFor(() => expect(client.configureModel).toHaveBeenCalled());
    expect(client.configureModel).toHaveBeenCalledWith(expect.objectContaining({
      provider_kind: "openai",
      provider_id: "openai",
      model_id: "gpt-4o-mini",
      api_key: "sk-secret-value-123",
    }));
    expect(dispatch).toHaveBeenCalledWith({
      type: "model/fetched",
      model: expect.objectContaining({ provider_kind: "openai", consent_required: true }),
      supports_screen: false,
    });
  });

  it("keeps a stored cloud key without echoing it and shows consent guidance", async () => {
    const client = fakeClient({
      getModel: vi.fn(async (): Promise<ModelStatus> => ({
        provider_kind: "openai",
        provider_id: "openai",
        model_id: "gpt-4o-mini",
        base_url: "https://api.openai.com",
        auth_mode: "ApiKey",
        has_credential: true,
        consent_required: true,
        supports_screen: false,
        reachable: false,
        error: "status 401",
      })),
    });
    const dispatch = vi.fn();
    render(<ModelSetup model={cloudStored} error="status 401" client={client} dispatch={dispatch} />);
    expect(screen.getByTestId("model-provider-kind")).toHaveValue("openai");
    expect(screen.getByTestId("model-api-key")).toHaveProperty("value", "");
    expect(screen.getByTestId("model-api-key")).toHaveAttribute("placeholder", "Stored — leave blank to keep");
    expect(screen.getByTestId("cloud-consent-note")).toHaveTextContent(
      "nothing leaves this device until you grant per-task consent",
    );
    expect(screen.queryByText("sk-secret")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("model-retest"));
    await waitFor(() => expect(client.getModel).toHaveBeenCalled());
  });

  it("keeps local setup loopback-only and without API key fields", () => {
    const client = fakeClient();
    render(<ModelSetup model={localUnreachable} client={client} dispatch={vi.fn()} />);
    expect(screen.getByTestId("provider-guidance")).toHaveTextContent("Only loopback endpoints are accepted");
    expect(screen.queryByTestId("model-api-key")).not.toBeInTheDocument();
  });

  it("shows validation/network errors", async () => {
    const client = fakeClient({
      configureModel: vi.fn(async () => {
        throw new Error("cloud providers require an https base URL");
      }),
    });
    const dispatch = vi.fn();
    render(<ModelSetup model={localUnreachable} client={client} dispatch={dispatch} />);
    fireEvent.change(screen.getByTestId("model-provider-kind"), { target: { value: "openai-compatible" } });
    fireEvent.change(screen.getByTestId("model-id"), { target: { value: "model-x" } });
    fireEvent.change(screen.getByTestId("model-api-key"), { target: { value: "key" } });
    fireEvent.change(screen.getByTestId("model-base-url"), { target: { value: "http://example.com" } });
    fireEvent.click(screen.getByTestId("model-save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("cloud providers require an https base URL");
    expect(dispatch).toHaveBeenCalledWith({ type: "model/failed", error: "cloud providers require an https base URL" });
  });
});

describe("ModelSetup ChatGPT subscription login", () => {
  it("starts the official browser login, polls it, and refreshes the model", async () => {
    const startChatGPTLogin = vi.fn(async () => ({
      login_id: "login-1",
      auth_url: "https://auth.openai.com/oauth/authorize?x=1",
    }));
    let attempts = 0;
    const getChatGPTLogin = vi.fn(async () => {
      attempts += 1;
      if (attempts < 2) return { status: "pending" as const };
      return { status: "completed" as const };
    });
    const getModel = vi.fn(async (): Promise<ModelStatus> => ({
      provider_kind: "chatgpt",
      provider_id: "chatgpt",
      model_id: "gpt-5.1-codex",
      base_url: "https://chatgpt.com/backend-api/codex",
      auth_mode: "SubscriptionSession",
      has_credential: true,
      consent_required: true,
      supports_screen: false,
      reachable: true,
    }));
    const client = {
      ...fakeClient(),
      startChatGPTLogin,
      getChatGPTLogin,
      getModel,
    } as unknown as LevoApi;
    const dispatch = vi.fn();
    render(<ModelSetup model={localUnreachable} client={client} dispatch={dispatch} loginPollMs={5} />);

    fireEvent.change(screen.getByTestId("model-provider-kind"), { target: { value: "chatgpt" } });
    expect(screen.queryByTestId("model-base-url")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-key")).not.toBeInTheDocument();
    expect(screen.getByTestId("provider-guidance")).toHaveTextContent("OAuth loopback PKCE flow");
    expect(screen.getByTestId("cloud-consent-note")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("model-save"));
    await waitFor(() => expect(startChatGPTLogin).toHaveBeenCalledWith({
      provider_id: "chatgpt",
      model_id: "gpt-5.1-codex",
    }));
    expect(await screen.findByTestId("chatgpt-login-pending")).toHaveTextContent("Open the ChatGPT sign-in page");
    await waitFor(() => expect(getChatGPTLogin).toHaveBeenCalledWith("login-1"), { timeout: 1000 });
    await waitFor(() => expect(dispatch).toHaveBeenCalledWith({
      type: "model/fetched",
      model: expect.objectContaining({ provider_kind: "chatgpt", consent_required: true }),
      supports_screen: false,
    }));
    expect(screen.queryByTestId("chatgpt-login-pending")).not.toBeInTheDocument();
  });
});
