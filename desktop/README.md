# Levo desktop shell

React + TypeScript + Vite UI over the token-protected local Levo API. The
native window is a Tauri 2 wrapper that starts the Go API as a bundled sidecar.

## Web shell (browser)

```bash
npm install
npm run dev      # http://127.0.0.1:5173
npm test         # vitest unit + component tests
npm run build    # tsc + vite build → dist/
```

Connect the shell to a running `levo serve` (default
`http://127.0.0.1:8787`, token from `levo serve --token ...`).

## Native macOS / Windows / Linux app

The Tauri window starts the API itself: it picks a free loopback port, generates
a fresh token, spawns the bundled `levo` sidecar from the app data directory,
and hands the connection to the shell automatically. Closing the window stops
the sidecar.

Build the Go sidecar for this machine:

```bash
make desktop-sidecar
```

Then, from a terminal with the Rust toolchain available:

```bash
cargo install tauri-cli --version "^2"   # once
cd desktop
npx tauri dev      # window over the dev shell
npx tauri build    # release app bundle
```

`npx tauri build` requires an app icon; run `npx tauri icon <png>` once to
generate `desktop/src-tauri/icons` and add the generated files to
`bundle.icon` in `src-tauri/tauri.conf.json` (currently empty).

## macOS permissions

The shell shows the permission status the Go runtime reports
(`GET /api/permissions`) and can open the matching System Settings pane
(`POST /api/permissions/{name}/request`). Nothing is captured until the
permission is granted and an action is approved.

## Architecture notes

- All commands go through `src/api.ts` (typed client) and `src/store.ts`
  (pure reducer). Surfaces never touch providers or the executor.
- The Tauri webview is restricted by CSP to itself and `http://127.0.0.1:*`;
  the API only allows the desktop origins via CORS and still requires the
  token on every request.
- The sidecar runs against its own SQLite store under the app data directory;
  the database file is not shared with `levo serve` CLI sessions.
