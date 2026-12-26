# Levo implementation plan (Go)

Source of truth: `ascii/` (validated contracts). Supporting docs: `docs/parity-matrix.md`,
`docs/test-matrix.md` (320 requirement rows), `docs/levo-system-design.excalidraw`.
Target profile: `ascii/target-go.ascii` (Go 1.26+, one module, cgo-free SQLite, keychain
behind `storage.secret-vault`).

Every phase ends with a runnable demo and tests that cite the ascii module and test-matrix
IDs. No phase is "done" until its parity-matrix rows and acceptance examples pass.

## Repository layout

```
cmd/levo/                     CLI entry point (cobra)
internal/domain/              core-types: IDs, enums, records (no dependencies)
internal/core/
  eventbus/                   core.event-bus
  orchestrator/               core.session-orchestrator
  agentloop/                  core.agent-loop
  context/                    core.context-engine (digest + egress scrubber)
  policy/                     core.policy-and-approval
  executor/                   core.action-executor
  runcontrol/                 core.run-control
  memory/                     core.memory-and-artifacts
  tasks/                      core.task-list
  voice/                      core.voice-channel
  interruption/               core.interruption
internal/model/
  gateway/                    model.model-gateway
  registry/                   model.capability-registry (probe cache, 5 min TTL)
  spi/                        model.provider-adapter-spi
  adapters/local/             model.local-runtime-adapter
  adapters/apitoken/          model.api-token-adapter
  adapters/subscription/      model.subscription-session-adapter
  credbroker/                 model.credential-broker
internal/platform/
  drivers/darwin/             ScreenCaptureKit, AXUIElement, CGEvent
  display/                    platform.multi-display
  inspect/                    platform.inspection
  overlay/                    platform.overlay
internal/storage/
  store/                      SQLite: checkpoints, tokens, artifacts (local-store)
  vault/                      macOS keychain via `security` (secret-vault)
  audit/                      audit-log + retention sweep
  consent/                    consent-store
  memory/                     persistent-memory (Task/User scopes)
internal/surfaces/
  cli/                        CLI/TUI surface
  httpapi/                    headless API + MCP host
  ipc/                        typed IPC contract for the desktop app
desktop/                      React + TS shell, embedded into the Go desktop binary
```

Reference stack choices (implementation detail, not contract): SQLite via
`modernc.org/sqlite` (WAL, single writer), `cobra` CLI, `log/slog` with redaction handler,
`crypto/rand` + base64url handles, `crypto/sha256` for digests.

## Phase 0 — Skeleton and guardrails (S)

- `go mod init github.com/hangarbay/levo`; package skeleton above; no behavior yet.
- CI: `ascii validate`, `go vet ./...`, `go test ./...`, `gofmt -l`; PR template requiring
  ascii module + T-id citations from `docs/test-matrix.md`.
- `internal/domain` types mirroring `ascii/domain/core-types.ascii` (compile-time guard:
  a test enumerates enum values against the spec's names).
- Test helpers: fake clock, fake observation source, scripted model adapter, temp SQLite.

Exit: CI green, domain tests pass.

## Phase 1 — Deterministic core plumbing (M)

Build without OS or network dependencies, fully testable.

1. `eventbus`: ordered fan-out, per-subscriber buffer 1024, synchronous `BackPressure`
   error, explicit `Detach` with final notice, audit subscriber non-detachable during runs.
   Tests: ordering, exact-once, backlog bound, slow-subscriber backpressure, detach rules.
2. `storage/store`: schema + migrations; `save_checkpoint`, `load_last_checkpoint`,
   `save_token_state` / `load_token_state` (store SHA-256 of the handle, never the raw
   handle), recovery reads. Durability tests (crash-consistency via reopen).
3. `runcontrol`: state machine (Running, AwaitingReview, BudgetPaused, NeedsReview,
   Ended, Cancelled; PauseReason incl. BackPressure) exactly per contract; resume rules:
   budget pauses need the specific-limit adjustment; review timeouts never resume;
   BackPressure resume needs explicit user decision; token issuance is not recovery.
4. `sessionorchestrator` (headless): RunLifecycle start/steer/review/cancel/resume against
   the store, bus, consent store (stub), and run-control.
5. `tasks`: queue, activate, complete, no auto-advance.

Exit: state-machine property tests (all transitions) and orchestrator lifecycle tests pass
against a fake agent loop.

## Phase 2 — Model layer and egress boundary (M/L)

1. `registry`: probe records, 300 s TTL, invalidation on config/provider/permission change,
   passive matching on supplied probes, fail closed.
2. `spi` + `adapters/local`: loopback-only OpenAI-compatible client (Ollama/llama.cpp/vLLM/
   LM Studio), synthetic probe, error taxonomy; no outbound connections (test with a
   network guard).
3. `credentialbroker` + `vault` (macOS keychain first) + `consentstore`: handles only,
   per-task consent, no carry-over, revoke.
4. `context`: digest binding, egress readiness, egress scrubber (AX password/secure fields,
   API-key/credential patterns, card numbers; redaction paths only), `egress_extract`
   absent unless zone+consent allow.
5. `gateway`: route, capability check, probe orchestration, privacy guard, no cloud
   escalation, ConsentRequested events, usage events; no pause/resume ownership.
6. `adapters/apitoken` after local works; `adapters/subscription` last (eligibility probe,
   `UnsupportedPlan`, refresh-token-only).

Exit: golden-corpus redaction tests (secrets never survive), no-egress test for LocalOnly,
stale-probe and consent-gated fallback tests, adapter contract tests against a mock
provider server.

## Phase 3 — Policy, executor, and the first real OS drivers (L)

1. `policy`: `effective_rules` (locked floors), intent-aware `decide` (Blocked /
   Preauthorized / ExactRequested / ActionTimeReview / DefaultAllowed),
   `grant_preauthorization`, `issue` (CSPRNG ≥128-bit opaque handle), `check`, `consume`
   (single UPDATE ... WHERE state=pending in a tx), `renew` (two-step, fresh observation),
   `handoff`, `invalidate_all`; audit every transition.
2. `executor`: consume-before-dispatch, supported-kind check, outcome checkpoint,
   postcondition verify via fresh observation, no replay of unknown outcomes.
3. `drivers/darwin`: ScreenCaptureKit capture + digests, AX tree read, CGEvent input with
   target resolution (fail closed on TargetGone), permission probes; `display` for
   multi-display; `inspect` high-res; overlay + ink last in this phase.
4. macOS permission onboarding flow (TCC prompts, status).

Exit: unit tests with fake drivers for every token race in the test matrix (double approve,
cancel/takeover between check and act, crash between consume and dispatch, expiry boundary,
target change); one real manual end-to-end click/type on macOS behind a dev flag.

## Phase 4 — Agent loop end-to-end, CLI first (M)

1. `agentloop`: observe → context → gateway → decide → issue/check → execute; run-control
   hooks; intent is orchestrator-owned and user-sourced only.
2. `surfaces/cli`: start/steer/review/stop; the review prompt prints the full payload
   (no truncation) with approve/edit/hand off/deny; fail-closed non-interactive mode.
3. `interruption`: Esc/stop/takeover pause + token invalidation, held-input suppression,
   release stays paused by default, opt-in resume-on-release.
4. `audit` + retention sweep; `memory` (transient) + `persistent-memory` (Task/User scopes,
   approval-gated User writes, delete/export).

Exit: scripted demo run on a local model (e.g. reconcile a spreadsheet with review on the
send); approval/renew/drift/timeout/backpressure tests pass; crash-recovery test passes.

## Phase 5 — Surfaces and remaining parity features (M/L)

1. `voice`: push-to-talk + live transcription with held drafts, corrections as Steer,
   cloud transcription behind Transcription consent.
2. `surfaces/httpapi`: typed JSON API + event stream, local auth token, MCP host with
   per-tool approval and untrusted-output lane.
3. `ipc` + `desktop/` (React, TS, embedded in Go): implement Penpot A–E as the real product — onboarding
   (providers + permissions), live control (timeline, review sheet with full content,
   expiry countdown + two-step Renew, states), settings (providers, safety with effective
   policy, audit retention, consent & memory). Use the Penpot file as the visual spec and
   the HangarBay design tokens.
4. `overlay` ink/annotations, task queue UI, memory/consent ledger views.

Exit: desktop app performs the Phase 4 demo; UI states match the reviewed mockups; a11y
checks for the review sheet (keyboard order, screen-reader order).

## Phase 6 — Hardening and alpha release (M)

- Subscription adapter (eligibility probe, plan quotas), Windows/Linux drivers behind the
  same `platform` interfaces.
- Fuzz/property tests: scrubber corpus, token lifecycle, state machine, event bus bounds.
- Failure injection: provider timeouts, disk full, keychain denied, permission revoked
  mid-run, SQLite busy.
- Packaging (goreleaser, Homebrew tap pattern from ascii.lang), docs site, changelog,
  threat-model review against the security requirements (injection boundary, scrubber,
  keychain, consent).

Delivered: Linux and Windows system-tools drivers plus GOOS selection
(`internal/platform/autodriver`), DPAPI and libsecret platform vaults, `FuzzScrub`,
`TestPolicy_TokenLifecycleProperty`, `TestController_StateMachineProperty`,
`TestBus_BoundsProperty`, `TestStore_*` failure tests, `TestFailureInjectionGate`,
goreleaser + release workflow, cross-platform CI matrix, landing site, `CHANGELOG.md`,
and `docs/security-review.md`.

## Integration gates

Each component ships an end-to-end gate under `integration/` (build tag
`integration`, run by `make integTest` / `go test -race -tags=integration
./integration/...`) wired from real packages, loopback HTTP fake providers,
the fake OS driver, and a temp SQLite store. Gates are named by component, not
by delivery phase:

| Gate | What it proves |
|------|----------------|
| `TestRunLifecycleGate` | Start (checkpoint before loop, TaskStarted), steer invalidates pending tokens, pause/resume, budget pause needs the specific-limit adjustment, cancel emits RunEnded and releases audit protection |
| `TestEgressBoundaryGate` | Per-task consent gates a CloudOptIn start; password never enters a cloud extract; local-only never calls cloud; consent missing/revoked refuses with ConsentRequested; provider sees only the redacted extract; 5-minute probe TTL re-probes and fails closed; consent expires with the task; usage recorded per auth mode |
| `TestPolicyExecutorGate` | Intent-aware decisions; issue -> re-observe -> consume -> inject -> postcondition -> checkpoint; handle replay refused; drift invalidates; renew two-step (stale observation refused, old handle dead, new handle bound to current state); handoff; crash between consume and dispatch is ambiguous and never replayed; unsupported kind does not consume the token |
| `TestOverlayGate` | Ephemeral annotations, user ink as a pending steer note, and no execution from ink |
| `TestCLIInteractiveApproval`, `TestCLINonInteractiveFailsClosed`, `TestDriftAtReviewFailsClosed`, `TestInterruptionAuditMemoryGate` | Agent loop + CLI: model proposes an edit, human approves with full content, executor acts once, audit trail TaskStarted/ApprovalRequested/TokenConsumed/RunEnded; non-interactive fails closed; drift at review fails closed; held input pauses + invalidates; audit delete-at-task-end wins; persistent memory continuity/isolation |
| `TestLocalAPIGate` | Wired app behind token-protected HTTP API: start, step, full review content, approve, execute once, complete, cancel; unauthenticated calls refused; embedded local UI served |
| `TestSurfaceLedgerGate` | Desktop-surface ledgers over the live API: task queue states (start enqueues and activates, cancel cancels), review countdown (`expires_at` + server `now`) and budget line, memory store with scope and origin task plus delete/export, and per-task consent grant/list/revoke |
| `TestFailureInjectionGate` | Provider timeout fails closed with `ErrProviderUnavailable` and no action; permission revoked mid-run returns `ErrPermissionMissing`, suppresses injection, and recovers after re-grant; credential broker propagates vault store/load/delete failures without issuing handles or retaining/echoing secrets. Paired with the scrubber fuzz target (`FuzzScrub`) and the randomized token lifecycle property test (`TestPolicy_TokenLifecycleProperty`) |

## Testing strategy

- **Contract-to-test traceability:** every normative row in `docs/test-matrix.md` maps to
  at least one Go test; test names include the ascii module and slug of the acceptance
  example (e.g. `TestPolicy_DriftFailsClosed`). A CI script fails on unmapped rows.
- **Acceptance examples first:** each `example` in `ascii/` becomes a named case; examples
  are the definition of done for the feature.
- **Fakes at the seams:** clock, observation source, OS drivers, provider HTTP server,
  keychain, bus subscriber. Real drivers get a thin integration suite gated by build tag.
- **Race detector on** for core packages; `go test -race ./...` in CI.
- **Crash-consistency tests:** kill/reopen SQLite between consume and dispatch.

## Sequencing rules

- Nothing in `internal/core` may import `internal/platform` concrete drivers or provider
  adapters; only interfaces. Adapters are wired in `cmd/levo`.
- Any behavior question is resolved by editing `ascii/` first, then code (contract-first).
- Build local-only path to working before any cloud adapter: it proves privacy, probe,
  and consent logic with zero egress.

## Key risks

| Risk | Mitigation |
|------|------------|
| macOS TCC/AX APIs are slow or gated | Driver spike in Phase 3; fixtures from recorded AX trees; permission-status UX |
| Scrubber misses a secret | Fail-closed on uncertain fields; corpus + fuzz tests; no raw pixels to cloud |
| SQLite concurrency/crash | Single writer, WAL, tx-scoped consume, crash tests |
| Subscription plans unsupported | Eligibility probe; hidden provider; never scraped |
| Approval UX fatigue | Intent-aware policy + preauthorization so ordinary edits flow |
| Scope creep into desktop polish | CLI proves the loop first; desktop is a surface over IPC |

## Phase 7 — Desktop shell (follow-up, delivered)

The `desktop/` React + TypeScript + Vite shell implements the desktop surface of
`ascii/surfaces/desktop-app.ascii` over the token-protected local JSON API and
SSE stream: the full-content review card (header → recipients → subject →
attachments → body → buttons, Enter approves, Esc denies), review countdown and
two-step Renew with distinct stale/expired/paused states, the run-budget line,
event timeline, task queue with manual activation, memory inspection/edit/
delete/export with scope and origin task, per-task consent ledger, and the
cloud-consent request card naming what leaves and to which provider. A reducer
store and typed API client are unit-tested with vitest and component tests; a
the Go binary embeds the built shell, and `desktop`-tagged builds open a native Wails 3 window (cgo-free builds fall back to a browser app window).
