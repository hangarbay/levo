# Levo parity matrix vs Skydive-style desktop control

Status legend: **contracted** (normative ascii contract + acceptance examples),
**partial** (contracted, gaps listed), **intentional gap** (decided not to build
now). Every row names the authoritative module. Acceptance examples live in the
named feature; the derived requirement inventory is in `docs/test-matrix.md`.

| # | Feature | Contract | Acceptance examples | Status / notes |
|---|---------|----------|---------------------|----------------|
| 1 | Typed and live voice requests; mid-run voice corrections | `core/voice-channel` VoiceAndTypedInput | mid-run-correction; live-draft-revision | contracted. Live drafts are held until finalized; corrections steer and invalidate tokens. |
| 2 | Voice safety (no voice-granted approvals; mute; local-first transcription) | `core/voice-channel` | (requirements) | contracted. Approvals never come from voice; cloud transcription needs Transcription consent. |
| 3 | Active / queued / done tasks; user-ordered queue; no auto-advance | `core/task-list` TaskQueue | queue-and-activate; no-auto-advance | contracted. |
| 4 | User-input interruption (Esc, stop, takeover) | `core/interruption` UserInterruption | takeover-mid-run | contracted. Interrupt latency is input-like, not model-bound. |
| 5 | Held-input release semantics | `core/interruption` | release-default-pauses | contracted. Release stays paused by default; opt-in resume-on-release per task. |
| 6 | Multi-display targeting | `platform/multi-display` MultiDisplay | two-displays; display-unavailable | contracted. |
| 7 | Inspect / high-resolution observation | `platform/inspection` Inspect | inspect-before-typing; user-inspect | contracted. Agent inspections count against the run budget. |
| 8 | On-screen annotation (agent highlights) and user ink corrections | `platform/overlay` OverlayAndInk | agent-highlight; user-ink-correction | contracted. Ink becomes a steer note only after user confirmation. |
| 9 | Live desktop view with agent cursor and target highlights | `platform/overlay` + `surfaces/desktop-app` | agent-highlight | contracted (overlay is the contract; pixels are the live feed). |
| 10 | Action timeline + mid-run steering (typed/voice) | `core/session-orchestrator` steer; `core/agent-loop` | steer invalidation in orchestrator examples | contracted. |
| 11 | Approval review bound to action + target, re-observe, fail closed | `core/policy-and-approval` issue/check/consume; `core/agent-loop`; `core/action-executor` | consume-once; drift-between-approve-and-act; click-once | contracted. |
| 12 | Token lifecycle: opaque single-use handle, expiry, atomic consume, invalidation, renew | `core/policy-and-approval` | timeout-never-approves; renew-requires-fresh-approval | contracted. Renewal is two-step: re-present, then fresh approval. |
| 13 | Intent-aware authorization: preauthorized edits, exact requested sends, requested settings changes, security-sensitive blocks | `core/policy-and-approval` decide + grant_preauthorization | ordinary-authorized-edit; exact-requested-send; unrequested-send-asks; requested-settings-change; security-sensitive-change | contracted. Replaces blanket class policy. |
| 14 | Handoff (user performs the step; agent yields) | `core/policy-and-approval` handoff; `core/interruption` | (handoff requirements) | contracted. Security-sensitive steps are always reachable via manual handoff. |
| 15 | Run budgets, pause/resume states, checkpoint recovery | `core/run-control`; `storage/local-store` | budget-hit; timeout-is-not-resume; consume-then-crash | contracted. |
| 16 | Privacy zones; per-task consent; no silent cloud escalation | `model/model-gateway`; `storage/consent-store`; `core/context-engine` | local-only; consent-gated-fallback; password-on-screen-cloud-task | contracted. Standing rules intentionally not offered until a create/revoke flow is designed. |
| 17 | Egress redaction (passwords, secrets never leave unredacted) | `core/context-engine` | password-on-screen-cloud-task; password-on-screen-local-task | contracted. |
| 18 | Provider-agnostic models: local, API key, subscription (official surfaces only) | `model/*` | runtime-stopped; key-rejected; unsupported-plan | contracted. |
| 19 | Capability probing, staleness (5 min), fail closed | `model/capability-registry`; `model/model-gateway` | stale-probe; missing-vision | contracted. |
| 20 | Persistent task notes and user preferences (cross-run continuity + isolation) | `storage/persistent-memory`; `core/memory-and-artifacts` | continuity-within-task; isolation-across-tasks; user-write-needs-approval | contracted. |
| 21 | Audit log, retention precedence, wipe/export | `storage/audit-log`; `storage/local-store` SweepRetention | text-always; delete-at-task-end-wins | contracted. |
| 22 | Event bus ordering, 1024 backlog, back-pressure, explicit detach | `core/event-bus` | backpressure-at-bound; explicit-detach | contracted. |
| 23 | Headless API / MCP with per-tool approval | `surfaces/headless-api` | mcp-output-is-data | contracted. |
| 24 | CLI/TUI parity, fail-closed non-interactive | `surfaces/cli-tui` | non-interactive-sensitive | contracted. |
| 25 | History and replay | `storage/audit-log` export | text-always | partial: replay execution from audit data is not yet contracted (intentional gap until v0.2). |
| 26 | Scheduled/webhook triggers | `surfaces/headless-api` (callers) | (none) | intentional gap for v0.1: trigger hosting is out of scope; the API surface accepts external triggers. |
| 27 | Screen-region redaction UX and consent ledger UI | Penpot E (design) + `core/context-engine` | password-on-screen-cloud-task | partial: the desktop shell renders the consent ledger and per-task revoke plus consent requests; the redaction-region UX stays pending. |
| 28 | Windows/Linux platform parity | `platform/*` platform-neutral contracts | (none) | partial: experimental system-tools drivers (Linux: xdotool/wmctrl/xrandr/capture chain; Windows: PowerShell + user32 P/Invoke) wired by GOOS, and platform vaults (Windows DPAPI, Linux libsecret `secret-tool`) behind `storage/secret-vault`. Native accessibility APIs (UI Automation, AT-SPI) remain follow-up work. |

Intentional v0.1 gaps (decided): audit replay execution, webhook/scheduler
hosting, standing cloud-consent rules, auto-advance task queue.
