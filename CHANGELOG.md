# Changelog

## v0.1.0-alpha (2026-12-25)

First alpha of Levo, a local-first desktop-control agent that works with any
model: local runtimes, API-key providers, or official subscription plan APIs.

### Added

- **Contracts and docs**: the authoritative `ascii/` specification set,
  `docs/parity-matrix.md`, `docs/test-matrix.md`, the system design diagram,
  the implementation plan, and `docs/security-review.md`.
- **Core**: event bus with 1024-event bounded backlog and all-or-nothing
  back-pressure, run-control budgets and pause/resume rules, orchestrator with
  lossless command/event delivery, task queue, agent loop, transient and
  persistent memory, audit log with retention precedence, interruption service,
  and voice-channel scaffolding.
- **Policy and execution**: intent-aware policy, opaque single-use approval
  tokens with atomic consume and two-step renewal, drift detection, handoff,
  executor with postconditions and crash-ambiguity guards, plus an experimental
  macOS OS driver.
- **Models**: local loopback adapter, API-token adapter, subscription plan-API
  adapter, capability registry with 5-minute probe TTL, provider gateway with
  redacted-extract enforcement, and credential broker backed by the OS vault.
- **Context engine**: egress scrubber over password fields, API keys, bearer
  tokens, PEM blocks, and card numbers, with `FuzzScrub` property coverage.
- **ChatGPT subscription login**: official OAuth PKCE loopback sign-in (OpenAI auth server + Codex Responses backend), refresh-token rotation through the credential broker, OS-vault storage, and per-task consent-gated cloud runs.
- **Provider setup and cloud consent**: provider dropdown (OpenAI, Anthropic, other OpenAI-compatible, Ollama last), provider-specific setup copy distinguishing API keys from ChatGPT/Claude subscriptions, OS-keychain credentials via the broker, persisted model config, and a Cloud privacy zone that requests per-task consent before any redacted extract leaves the device.
- **First-run setup**: guided model configuration panel (`GET/POST /api/model`) with loopback validation, live reachability status, and persistence across restarts; macOS permission onboarding with System Settings links.
- **Floating SkyDive-style prompt**: one prominent prompt at the top auto-selects on-device vs cloud from the configured provider, submits and runs automatically, shows model results/errors, and sends the screenshot plus text when the provider supports Vision (cloud requires ScreenFrames consent).
- **Floating prompt and automatic privacy mode**: the top prompt floats above the workspace; its privacy badge follows the selected provider (on-device or cloud with consent) with no manual zone picker, and local providers can opt into screenshot attachments when the model supports Vision.
- **Prompt-to-model path**: submitted prompts run automatically until done/pause/error, carry the user goal into local and cloud model payloads, show the model result and step errors, and can send an authorized screen frame only after ScreenFrames consent and provider Vision support.
- **Floating overlay**: the native window is a compact always-on-top frameless composer at top center with Run/Steer/Stop, voice input, status pill, consent and review controls; diagnostic panels open in a separate optional details window, keeping the overlay bounds stable and non-blocking. Provider E2E gate covers the consent → start → streamed model → lifecycle path.
- **Setup wizard and command bar**: four-step first-run wizard (Connect → Model → Permissions → Ready) with Setup access from the top bar, plus a single top task input that starts a run or steers the live run with Local/Cloud zone selection.
- **Desktop shell**: `desktop/` React + TypeScript + Vite surface implementing the desktop contract — full-content review card with fixed keyboard order (Enter approve, Esc deny), server-clock review countdown and two-step Renew, distinct stale/expired/paused states, run-budget line with resume adjustment, event timeline, task queue with manual activation, memory inspect/edit/delete/export, consent ledger with per-task revoke and consent-request cards, embedded into the Go binary (`make build` / `make run`), which runs the API in-process on a free loopback port with a fresh token, serves the shell from the same origin, and opens a native Wails 3 WebView window (with a cgo-free browser fallback); the surface shows macOS permission status and can open the matching System Settings pane.
- **Surfaces**: CLI with full review cards and fail-closed non-interactive
  mode, token-protected local HTTP API and embedded web UI, event stream, and
  typed IPC contract.
- **Platform**: Linux system-tools driver (`xdotool`, `wmctrl`, `xrandr`,
  capture chain), Windows PowerShell driver, platform driver selection by GOOS,
  and platform vaults: Windows DPAPI blobs and Linux libsecret `secret-tool`
  (in addition to macOS keychain and the in-memory test vault).
- **Hardening**: failure-injection gate (provider timeout, permission revoked
  mid-run, vault failures), randomized token-lifecycle and run-control state
  machine property tests, event-bus bounds property test, corrupt/read-only/busy
  SQLite store tests, cross-platform build CI matrix, and goreleaser release
  packaging with Homebrew tap and RPM outputs.
- **Landing site**: HangarBay-styled static site with product screenshots and a
  GitHub Pages workflow.

### Changed

- Integration gates are named by component (`TestRunLifecycleGate`,
  `TestEgressBoundaryGate`, `TestPolicyExecutorGate`, `TestOverlayGate`,
  `TestCLIInteractiveApproval`, `TestLocalAPIGate`, `TestFailureInjectionGate`,
  and related tests) instead of delivery phase.
- The local adapter's provider timeout is configurable for deterministic
  failure-injection tests.

### Known gaps

- Native Wails builds need cgo and per-OS system WebView libraries (Xcode CLT
  on macOS, GTK/WebKitGTK on Linux); Windows WebView2 builds cross-compile
  without cgo.
- OS drivers are system-tools implementations; native accessibility APIs
  (AXUIElement, UI Automation, AT-SPI) remain follow-up work.
- Audit replay execution and trigger hosting are intentionally out of scope for
  v0.1.
