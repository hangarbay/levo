export interface DesktopConnection {
  base_url: string;
  token: string;
}

type TauriInvoke = (cmd: string, args?: Record<string, unknown>) => Promise<unknown>;

function getTauriInvoke(): TauriInvoke | null {
  if (typeof window === "undefined") return null;
  const internals = (window as unknown as { __TAURI_INTERNALS__?: { invoke?: TauriInvoke } })
    .__TAURI_INTERNALS__;
  return typeof internals?.invoke === "function" ? internals.invoke : null;
}

/** Returns true inside the native Tauri window. */
export function isTauriDesktop(): boolean {
  return getTauriInvoke() !== null;
}

/**
 * Asks the Tauri shell for the loopback API URL and token of the managed
 * sidecar process. Returns null in a regular browser.
 */
export async function desktopConnection(): Promise<DesktopConnection | null> {
  const invoke = getTauriInvoke();
  if (!invoke) return null;
  const raw = await invoke("levo_connection");
  if (
    typeof raw !== "object" ||
    raw === null ||
    typeof (raw as { base_url?: unknown }).base_url !== "string" ||
    typeof (raw as { token?: unknown }).token !== "string"
  ) {
    throw new Error("desktop shell returned an invalid connection");
  }
  return { base_url: (raw as DesktopConnection).base_url, token: (raw as DesktopConnection).token };
}
