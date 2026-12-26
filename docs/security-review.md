# Levo threat-model review

Scope: v0.1.0-alpha Go implementation of the `ascii/` contracts. This review checks
the shipped code against the security requirements the contracts commit to:
injection boundary, egress scrubber, secret storage, consent, approval tokens,
audit, and the OS driver boundary. Every claim below cites the code and the test
that enforces it.

## Assets and trust boundaries

| Asset | Trust boundary |
|-------|----------------|
| User intent | User channel only (`RunCommand.Goal`, steer, review decisions). Model output is untrusted data and never sets or edits intent. |
| Screen and accessibility data | Stays local. Only the context pack / redacted extract may leave the device, and only for a cloud task with explicit per-task consent. |
| Provider credentials | Live in the OS vault; the credential broker holds only opaque handles. |
| Approval authority | A human decision, bound to an exact action digest, target, and observed-state digest, represented by a single-use opaque handle. |
| OS input | Only the action executor may reach `driver.Inject`, and only after a token is consumed. |
| Audit trail | Text audit entries are always on; retention cannot be bypassed. |

## Requirements review

### Injection boundary (model output is data)

- The agent loop parses model output strictly as an action-plan JSON document
  (`ParseActions` in `internal/core/agentloop/agentloop.go`); unknown kinds or
  classes are rejected instead of executed.
- Intent-aware policy (`internal/core/policy`) decides `Deny` / `Approve` /
  `AskUser`; preauthorization can only narrow, and per-app overrides can only
  tighten.
- The only path to `driver.Inject` is `internal/core/executor`, which consumes
  the token before dispatch, verifies the target postcondition, and refuses
  replay of ambiguous outcomes. `Inject` re-resolves the target and fails closed
  with `ErrTargetGone`.
- Tokens are CSPRNG handles with at least 128 bits of entropy, stored hashed
  (`internal/storage/store`), consumed atomically in one SQLite transaction,
  and invalidated on drift, cancel, takeover, handoff, or new input.
- Renewal is two-step: the old handle dies, the fresh observation is bound to
  the new handle, and the user approves again. Timeout is never an approval.
- Interruption suppresses injection while input is held and invalidates pending
  tokens (`internal/core/interruption`).
- Tests: `TestPolicyExecutorGate`, `TestDriftAtReviewFailsClosed`,
  `TestInterruptionAuditMemoryGate`, `TestPolicy_TokenLifecycleProperty`.

#- ChatGPT subscription sign-in uses OpenAI's official OAuth PKCE flow (no
  passwords are requested or stored); only the OAuth token bundle is stored in
  the OS vault through the credential broker, refreshed ahead of expiry, and
  rotated via the same opaque handle. Cloud requests from that adapter require
  the same per-task consent and send only the redacted extract.

- Local screenshot attachments stay on-device and are sent only when the
  selected local provider declares Vision and the user leaves the Screen
  toggle on; cloud screenshots require explicit ScreenFrames consent for the
  task and redacted context consent.

## Egress and the scrubber

- `internal/core/context` builds the model input and, for cloud-bound calls,
  emits only a redacted extract. Passwords/secure fields, API keys, bearer
  tokens, PEM blocks, and Luhn-valid card numbers are removed from the extract
  and listed in the redaction list.
- The gateway refuses cloud providers with a nil extract
  (`ErrRedactionRequired`), local-only zones never select a cloud provider, and
  there is no silent local-to-cloud escalation: a CloudOptIn task needs a
  per-task consent for the specific provider and scope.
- `FuzzScrub` asserts the property that a sensitive field's raw value never
  survives in scrubbed text or the redaction list. Seeds run in the normal test
  suite; `go test -fuzz FuzzScrub` explores further.
- Raw screen pixels are never sent to providers; only text observations enter
  the context engine.
- Tests: `TestEgressBoundaryGate`, `FuzzScrub`.

### Secrets and the vault

- Provider API keys entered in Model setup are stored through the credential
  broker into the OS vault; only opaque handle/vault references are persisted
  in SQLite settings, and keys are never returned by the API UI, logged, or
  placed in error text.
- Cloud model runs require the Cloud privacy zone and per-task consent; starts
  without consent fail closed and emit ConsentRequested naming the provider and
  scope, and only the redacted extract is dispatched after consent.

- `internal/storage/vault` is imported only by `internal/model/credbroker`, and
  the broker keeps no secret material after `Store` returns; adapters get
  secrets only through `Resolve` on a handle they were given.
- Platform backends: macOS keychain via `security(1)`; Windows DPAPI
  (`CryptProtectData`, user scope) with blobs under `%AppData%\levo\vault`
  written `0600` inside a `0700` directory; Linux `secret-tool` (libsecret)
  with the secret passed on stdin, never in argv. Unknown platforms fail closed
  with `ErrUnavailable`.
- Vault failures (locked keychain, denied prompt, missing tool, unreadable
  blob) propagate as errors and never fabricate a secret or echo it in the
  error text.
- Tests: `TestKeychainVault_InjectedFailures`,
  `TestSecretToolVault_StoreLoadDelete`, `TestFailureInjectionGate`,
  `TestBroker_StoreResolveForgetAndIsolation`.

### Consent and privacy

- Consent is per task, per provider, per scope, and expires with the task.
  There are no standing rules in v0.1.
- Missing or revoked consent refuses the call and emits `ConsentRequested`;
  the run does not fall back to another provider silently.
- Persistent user memory writes are approval-gated; task memory is isolated per
  task.
- Tests: `TestEgressBoundaryGate`, `TestInterruptionAuditMemoryGate`.

### Audit and retention

- Audit text entries are always on; the audit subscriber cannot be detached
  while any run is active (`ErrAuditProtected`).
- Retention precedence: delete-at-task-end beats TTL, and screenshot storage is
  optional. The audit log is a bounded, ordered event-bus subscriber with
  all-or-nothing back-pressure so slow consumers never silently drop events.
- Tests: `TestRunLifecycleGate`, `TestInterruptionAuditMemoryGate`,
  `TestBus_BoundsProperty`.

### OS driver boundary and robustness

- The local HTTP API accepts cross-origin browser calls only from the Vite dev
  origin (`http://127.0.0.1:5173`); the desktop binary serves the UI and API
  from the same loopback origin and still requires the API token on every
  request. The desktop app binds a loopback address only, uses a fresh per-launch
  token, and hands it to the shell in the URL fragment which the shell reads and
  clears immediately.
- `internal/core` imports only the driver interface; concrete drivers are wired
  in `cmd/levo` through `internal/platform/autodriver` by GOOS.
- All three drivers (macOS `screencapture`/`osascript`, Linux
  `xdotool`/`wmctrl`/`xrandr`/capture tools, Windows PowerShell +
  `System.Windows.Forms` + user32 P/Invoke) fail closed: missing permission →
  `ErrPermissionMissing`, missing target → `ErrTargetGone`, unknown display →
  `ErrDisplayUnavailable`, unsupported kind → `ErrUnsupported`. Observations
  never read keystrokes or clipboard. Argument validation rejects malformed
  actions before any command runs, and no driver invokes a shell.
- Failure injection gates: provider timeout → `ErrProviderUnavailable` with no
  action; revoked accessibility permission → observation fails closed and
  recovers after re-grant; corrupt database, read-only directory, and a
  competing SQLite writer all resolve to explicit errors or waited-and-committed
  writes, never silent data loss.
- Tests: `TestFailureInjectionGate`, `TestStore_CorruptFileFailsClosed`,
  `TestStore_UnwritableLocationFailsClosed`, `TestStore_BusyWaitsAndSucceeds`,
  `TestController_StateMachineProperty`, driver unit tests for each OS.

## Residual risks and accepted gaps

- The OS drivers are system-tools implementations (experimental, not native
  ScreenCaptureKit/AXUIElement/CGEvent or UI Automation/AT-SPI). They depend on
  external CLIs being installed; when they are missing, the drivers fail closed.
  Linux and Windows drivers are covered by unit tests with injected command
  runners and cross-compile checks, not by live desktop runs in CI.
- Subscription providers only use official plan/API surfaces; scraping is out of
  scope by contract. Eligibility probes can be stale; the gateway re-probes and
  fails closed.
- Audit replay execution and trigger hosting are intentional v0.1 gaps (see
  `docs/parity-matrix.md`).
- The desktop shell uses a Wails 3 native WebView window (WKWebView/WebView2/
  WebKitGTK) with the API in-process on a loopback origin; the cgo-free build
  falls back to a Chromium app-mode window or the default browser.
- The macOS keychain backend passes the secret to `security(1)` as an argument
  (the tool's only non-interactive form); on hosts where process arguments are
  visible to other users, prefer the platform's interactive prompt flow when it
  lands.

## Follow-ups

- Native accessibility drivers (AXUIElement, UI Automation, AT-SPI) replacing
  the system-tools shims, with a live-desktop smoke suite gated by build tag.
- OS keychain integration test that exercises a real locked/denied keychain
  prompt on macOS and a real DPAPI round-trip on Windows CI.
- Repeat this review when the desktop shell and IPC surface land.
