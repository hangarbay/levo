export interface DesktopBootstrap {
  baseUrl: string;
  token: string;
}

export interface BootstrapLocation {
  origin: string;
  hash: string;
}

/**
 * Reads the desktop connection handed over in the URL fragment:
 * `#token=...` (optionally `server=...`). Returns null in a regular browser.
 */
export function desktopBootstrap(
  location: BootstrapLocation = window.location,
): DesktopBootstrap | null {
  const injected = typeof window !== "undefined" ? window.__LEVO_BOOTSTRAP__ : undefined;
  if (injected && typeof injected.token === "string" && injected.token !== "") {
    const baseUrl = (injected.baseUrl ?? injected.base_url ?? location.origin).replace(/\/+$/, "");
    if (baseUrl) return { baseUrl, token: injected.token };
  }
  const raw = location.hash.startsWith("#") ? location.hash.slice(1) : location.hash;
  if (!raw) return null;
  const params = new URLSearchParams(raw);
  const token = params.get("token");
  if (!token) return null;
  const server = params.get("server");
  const baseUrl = (server ?? location.origin).replace(/\/+$/, "");
  if (!baseUrl) return null;
  return { baseUrl, token };
}

// Injected by `levo desktop` into the served index.html.
declare global {
  interface Window {
    __LEVO_BOOTSTRAP__?: { baseUrl?: string; base_url?: string; token?: string };
  }
}
