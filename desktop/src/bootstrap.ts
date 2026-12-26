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
