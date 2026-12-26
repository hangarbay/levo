# Levo desktop shell

React + TypeScript + Vite UI over the token-protected local Levo API. The
desktop app is built entirely with Go: the shell assets are embedded into the
`levo` binary and `levo desktop` runs the API in-process, serves the shell from
the same loopback origin, and opens it in an app window (Chromium app mode when
installed, otherwise the default browser).

## Build and launch

```bash
make desktop
```

This builds the frontend, copies it into the Go embed directory, compiles
`bin/levo` with the `desktop` build tag, and launches `levo desktop`. No Rust,
cargo, Tauri, or sidecar process is involved.

Manual steps:

```bash
cd desktop && npm install && npm run build
cd .. && rm -rf internal/surfaces/desktopui/dist
cp -R desktop/dist internal/surfaces/desktopui/dist
go build -tags desktop -o bin/levo ./cmd/levo
./bin/levo desktop                    # opens the window
./bin/levo desktop --no-browser       # print the URL only
```

`levo desktop` accepts `--addr 127.0.0.1:0` (loopback only, port 0 = free),
`--db` (default: user config dir/levo/desktop.db), `--model-url` (loopback
OpenAI-compatible endpoint), `--token`, and `--no-browser`. It generates a
fresh token per launch and hands it to the shell in the URL fragment, which the
shell reads and clears immediately.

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
- In desktop mode the UI is same-origin with the API; the dev server origin is
  the only cross-origin allowed via CORS. Every API request still requires the
  token.
- The desktop binary runs against its own SQLite store under the user config
  directory; it is not shared with `levo serve` CLI sessions.
