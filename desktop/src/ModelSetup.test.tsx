import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ModelSetup } from "./components/ModelSetup";
import type { LevoApi, ModelStatus } from "./api";

function fakeClient(overrides: Partial<LevoApi> = {}): LevoApi {
  return {
    getModel: vi.fn(async (): Promise<ModelStatus> => ({
      provider_id: "ollama",
      model_id: "llama3",
      base_url: "http://127.0.0.1:11434",
      reachable: false,
      error: "provider unavailable",
    })),
    configureModel: vi.fn(async (config): Promise<ModelStatus> => ({
      provider_id: config.provider_id ?? "ollama",
      model_id: config.model_id,
      base_url: config.base_url,
      reachable: true,
    })),
    ...overrides,
  } as unknown as LevoApi;
}

const unreachable: ModelStatus = {
  provider_id: "ollama",
  model_id: "llama3",
  base_url: "http://127.0.0.1:11434",
  reachable: false,
  error: "provider unavailable",
};

describe("ModelSetup", () => {
  it("shows guided first-run steps and saves a loopback model configuration", async () => {
    const client = fakeClient();
    const dispatch = vi.fn();
    render(<ModelSetup model={unreachable} client={client} dispatch={dispatch} />);
    expect(screen.getByText("Model setup")).toBeInTheDocument();
    expect(screen.getByTestId("model-status")).toHaveTextContent("Local model not reachable");
    expect(screen.getByText(/Start a local model runtime/)).toBeInTheDocument();
    expect(screen.getByText(/No API key or secret is entered here/)).toBeInTheDocument();

    fireEvent.change(screen.getByTestId("model-base-url"), { target: { value: "http://127.0.0.1:11435" } });
    fireEvent.change(screen.getByTestId("model-id"), { target: { value: "qwen2.5" } });
    fireEvent.click(screen.getByTestId("model-save"));

    await waitFor(() => expect(client.configureModel).toHaveBeenCalled());
    expect(client.configureModel).toHaveBeenCalledWith({
      provider_id: "ollama",
      model_id: "qwen2.5",
      base_url: "http://127.0.0.1:11435",
    });
    expect(dispatch).toHaveBeenCalledWith({
      type: "model/fetched",
      model: expect.objectContaining({ reachable: true, model_id: "qwen2.5" }),
    });
  });

  it("shows validation/network errors without leaking fields", async () => {
    const client = fakeClient({
      configureModel: vi.fn(async () => {
        throw new Error("ollama: spi: non-loopback endpoint rejected");
      }),
    });
    const dispatch = vi.fn();
    render(<ModelSetup model={unreachable} client={client} dispatch={dispatch} />);
    fireEvent.change(screen.getByTestId("model-base-url"), { target: { value: "http://example.com" } });
    fireEvent.click(screen.getByTestId("model-save"));
    expect(await screen.findByRole("alert")).toHaveTextContent("non-loopback endpoint rejected");
    expect(dispatch).toHaveBeenCalledWith({
      type: "model/failed",
      error: "ollama: spi: non-loopback endpoint rejected",
    });
  });
});
