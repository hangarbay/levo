import { afterEach, describe, expect, it, vi } from "vitest";
import { desktopConnection, isTauriDesktop } from "./tauri";

afterEach(() => {
  delete (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__;
});

describe("tauri bridge", () => {
  it("returns null in a regular browser", async () => {
    expect(isTauriDesktop()).toBe(false);
    await expect(desktopConnection()).resolves.toBeNull();
  });

  it("reads the managed sidecar connection in Tauri", async () => {
    const invoke = vi.fn(async () => ({ base_url: "http://127.0.0.1:4567", token: "secret-token" }));
    (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = { invoke };
    expect(isTauriDesktop()).toBe(true);
    await expect(desktopConnection()).resolves.toEqual({
      base_url: "http://127.0.0.1:4567",
      token: "secret-token",
    });
    expect(invoke).toHaveBeenCalledWith("levo_connection");
  });

  it("rejects a malformed desktop connection", async () => {
    const invoke = vi.fn(async () => ({ base_url: 42 }));
    (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = { invoke };
    await expect(desktopConnection()).rejects.toThrow("invalid connection");
  });
});
