# Levo desktop shell

React + TypeScript + Vite UI over the token-protected local Levo API. The
native app is built with **Wails 3** (Go + system WebView, the same stack used
by larvyn): `make build` compiles the shell assets into the single Go binary and
`make run` launches the native window with the API running in-process.

## Build and launch

```bash
make build   # compiles bin/levo
make run     # builds and opens the native window
```

This builds the frontend, copies it into the Go embed directory, compiles
`bin/levo` with `-tags "production desktop"` (Wails native window), and runs
`bin/levo` with no arguments (the desktop app). The Wails window loads the
shell from the same-origin loopback server started by the app, so API and SSE
traffic need no cross-origin setup. `levo serve` is still available in the same
binary for a headless API server.

Requirements for a native build:
- macOS: Xcode Command Line Tools (cgo + WKWebView/AppKit)
- Linux: `libgtk-3-dev` and `libwebkit2gtk-4.1-dev` (or GTK4/WebKitGTK 6)
- Windows: WebView2 runtime (bundled by Windows 11); crosses from Linux/macOS
  with `GOOS=windows CGO_ENABLED=0 go build -tags "production desktop"` if
  needed

Manual steps:

```bash
cd desktop && npm install && npm run build
cd .. && rm -rf internal/surfaces/desktopui/dist
cp -R desktop/dist internal/surfaces/desktopui/dist
CGO_ENABLED=1 go build -tags "production desktop" -o bin/levo ./cmd/levo
./bin/levo                            # native Wails window
./bin/levo --no-browser               # print the URL only (no window)
```

Without the `desktop` tag, `go build ./cmd/levo` still produces a cgo-free
binary whose default command opens the shell in a Chromium app-mode window or
the default browser; this is useful for development and headless machines.

The app accepts `--addr 127.0.0.1:0` (loopback only, port 0 = free),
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

## First-run setup

After connecting, the shell shows two guided setup panels:

- **Model setup** (`GET/POST /api/model`): enter the loopback OpenAI-compatible
  endpoint and model id (Ollama, llama.cpp, vLLM, LM Studio), then Test & save.
  The config is validated as loopback-only and persisted in the local store;
  no API key or secret is entered there. The connection status is clear:
  "Local model ready" or "Local model not reachable" with the server error.
- **Mac permissions** (`GET /api/permissions`, `POST /api/permissions/{name}/request`):
  open the matching System Settings pane for Accessibility, Screen Recording,
  and optional Microphone.

## macOS permissions

The shell shows the permission status the Go runtime reports
(`GET /api/permissions`) and can open the matching System Settings pane
(`POST /api/permissions/{name}/request`). Nothing is captured until the
permission is granted and an action is approved.

## Architecture notes

- All commands go through `src/api.ts` (typed client) and `src/store.ts`
  (pure reducer). Surfaces never touch providers or the executor.
- Wails provides the native window; the UI and API share the loopback origin,
  so no Wails JS bindings are needed and the existing web client is reused.
- The desktop binary runs against its own SQLite store under the user config
  directory; it is not shared with `levo serve` CLI sessions.
