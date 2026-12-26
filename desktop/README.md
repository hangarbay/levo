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

## Floating overlay

The native app now opens as a small, always-on-top, frameless overlay at the
top center: a single composer with Run/Steer, Stop, microphone input, and a
compact status pill. It expands when a review/consent is pending or the task
text grows, then collapses again. Timeline, tasks, consents, memory, and model
setup live behind the overlay's explicit details control.

## First-run setup wizard and command bar

On first launch (or whenever setup is incomplete) the shell opens a four-step
setup wizard: Connect → Model → Permissions → Ready. The wizard is reachable
anytime from the **Setup** button in the top bar and walks through connecting
the local Levo service, choosing the model provider (including ChatGPT
sign-in or a cloud API key), and granting macOS permissions. A single
floating SkyDive-style prompt sits at the top: submitting it runs the task
automatically until completion, review, budget pause, or an error. The privacy
badge follows the configured provider (On-device for local, Cloud with per-task
consent for cloud) instead of asking you to choose a zone each time. When the
provider declares Vision, the Screen toggle attaches the screenshot: local
pixels stay on-device; cloud pixels are sent only after explicit ScreenFrames
consent.



On first launch (or whenever setup is incomplete) the shell opens a four-step
setup wizard: Connect → Model → Permissions → Ready. The wizard is reachable
anytime from the **Setup** button in the top bar and walks through connecting
the local Levo service, choosing the model provider (including ChatGPT
sign-in or a cloud API key), and granting macOS permissions. The main screen
keeps one task input at the top: it starts a run when no run is active and
steers the live run otherwise, with Local/Cloud zone selection beside it.

The wizard embeds the guided setup panels:

- **Model setup** (`GET/POST /api/model`): provider dropdown in the order
  OpenAI, Anthropic, Other OpenAI-compatible, then Ollama/local runtime last.
  Local providers validate a loopback endpoint and need no key; cloud providers
  require an https endpoint and an API key stored through the credential broker
  into the OS vault, never returned to the UI or persisted in settings. OpenAI
  API keys are separate from a ChatGPT subscription (and Anthropic keys from a
  Claude Pro/Max subscription). Cloud providers show a consent notice and the
  run form exposes a Cloud privacy zone that asks for per-task consent before
  any redacted extract leaves the device. Status shows readiness or the server
  error; the config and credential reference persist across restarts.
- **Mac permissions** (`GET /api/permissions`, `POST /api/permissions/{name}/request`):
  open the matching System Settings pane for Accessibility, Screen Recording,
  and optional Microphone.

## ChatGPT subscription sign-in

The ChatGPT subscription option uses the official OAuth authorization-code +
PKCE loopback flow (the same public Codex client as the Codex CLI/Crush): the
browser receives OpenAI's authorization page, the callback on 127.0.0.1:1455
(or 1457) returns the code, and the token bundle is stored only in the OS
vault through the credential broker. Passwords are never requested or stored.
ChatGPT subscription access is separate from OpenAI API billing and plan limits
apply. The session is consent-gated like any cloud provider; after sign-in,
choose the Cloud privacy zone for runs so Levo pauses for per-task consent.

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
