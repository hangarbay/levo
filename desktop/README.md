# Levo desktop shell

React + TypeScript + Vite UI over the token-protected local Levo API. The
native window is a Tauri 2 application that embeds both the built web assets
and the compiled Go API, so `cargo build` produces one self-contained executable
(no Tauri CLI or sidecar file needed).

## Build and run the desktop app

```bash
make desktop
```

or manually:

```bash
cd desktop && npm install && npm run build
cargo build --release --manifest-path desktop/src-tauri/Cargo.toml
./desktop/src-tauri/target/release/levo-desktop
```

`desktop/src-tauri/build.rs` runs `go build ./cmd/levo` for the host platform
and embeds the resulting binary into the desktop executable. At launch the app
extracts the API into its app data directory, picks a free loopback port,
generates a fresh token, starts the API against a local SQLite store, and hands
the connection to the shell automatically. Closing the window stops the API.

`npx tauri build` is only needed later for bundling a `.app`/installer with an
icon; development and single-binary builds do not require tauri-cli. To bundle,
run `npx tauri icon <png>` once, add the generated files to `bundle.icon` in
`src-tauri/tauri.conf.json`, and use the Tauri CLI.

## Web shell only (browser)

```bash
npm install
npm run dev      # http://127.0.0.1:5173
npm test         # vitest unit + component tests
npm run build    # tsc + vite build → dist/
```

Connect to a running `levo serve` (default `http://127.0.0.1:8787`, token from
`levo serve --token ...`).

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
- The embedded API runs against its own SQLite store under the app data
  directory; the database file is not shared with `levo serve` CLI sessions.
