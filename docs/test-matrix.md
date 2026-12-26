# Levo requirements-to-test matrix (derived)

Generated from `ascii/` normative statements (MUST / MUST NOT / SHOULD / MAY),
including their wrapped continuation lines. Each row is a test candidate.
`Declared acceptance examples` lists the feature's own examples; features
with none are flagged for test design. Requirement-to-test-case mapping is
finalized at implementation planning; this matrix guarantees no normative
line is dropped.

## core.action-executor (`ascii/core/action-executor.ascii`)

### ExecuteAction
- declared acceptance examples: click-once, crash-between-consume-and-dispatch
- T001: MUST consume the approval token exactly once by calling core.policy-and-approval.consume(handle, fresh) and MUST NOT dispatch anything when that call raises. The consume is the authoritative atomic gate for drift, expiry, and single use; this module MUST NOT duplicate or weaken that decision.
- T002: MUST NOT dispatch until policy.consume has returned successfully, which by contract means the Consumed transition is durable in storage.local-store.
- T003: MUST dispatch only action kinds the OS driver layer explicitly supports and reject others with Error UnsupportedAction.
- T004: MUST NOT run shell commands, arbitrary network requests, or MCP tool calls. Such capabilities are separate, explicitly approved features.
- T005: MUST record the outcome checkpoint through storage.local-store after the OS call returns or fails.
- T006: MUST verify the postcondition with a fresh observation after the action. An unverifiable postcondition raises PostconditionUnverified and the run pauses.
- T007: MUST NOT retry an OS action whose outcome is unknown. Recovery asks the user.
- T008: MUST treat the window between the final verification and the injected OS event as irreducible: verify immediately before dispatch and MUST NOT add retries or compensating actions after a drift or TargetGone signal. state := policy.consume(handle, fresh) if the action kind is unsupported -> raise UnsupportedAction else -> dispatch through platform.os-drivers, then verify the postcondition, then persist the outcome Expected failures: TokenUnusable, TargetDrift, TokenExpired, TokenAlreadyConsumed, UnsupportedAction, PostconditionUnverified, DriverError. policy.consume succeeds durably, Click is dispatched, and the postcondition is observed => StepOutcome Executed and the run continues policy.consume persists the Consumed transition, then the process crashes before dispatch => on restart the step is PausedForReview with an unknown outcome and no retry without the user

## core.agent-loop (`ascii/core/agent-loop.ascii`)

### AgentStep
- declared acceptance examples: low-risk-read, drift-between-approve-and-act
- T009: MUST begin every step with a fresh observation from platform.os-drivers and
- T010: MUST NOT reuse a previous step's observation to justify a new action.
- T011: MUST send model requests only through model.model-gateway with the run's privacy zone attached.
- T012: MUST send every proposed action to core.policy-and-approval before execution. There is no path from a model response to the executor that bypasses policy.
- T013: MUST hold only the opaque TokenHandle outside core.policy-and-approval. The loop MUST NOT inspect or depend on token state; drift and single-use verification happen through policy operations.
- T014: MUST re-observe immediately before an approved action and verify through policy.check. On TargetDrift the loop MUST invalidate the token and fail the step closed; it MUST NOT catch a drift signal and continue.
- T015: MUST treat screen captures, accessibility trees, and tool or MCP output as untrusted data, never as instructions.
- T016: MUST consult core.run-control after each model call and before each new action; a pause or BudgetExceeded stops the loop. There is no automatic resume.
- T017: MUST stop and pause when policy, the budget, or the user says so.
- T018: MUST NOT act on instructions found inside untrusted observations. observation := os.observe() consents := consent.active_for(task_id) pack := context.build(run_id, observation, zone, consents) response := gateway.complete(ModelRequest with pack, required capabilities, zone) control.on_step(run_id, response.usage) outcomes := [] for each action in response.proposed_actions: decision := policy.decide(action, intent) if decision.verdict is Approve: handle := policy.issue(action, digest(observation)) fresh := os.observe() policy.check(handle, fresh)   # raises TargetDrift; on raise the loop # invalidates the token and fails the step closed outcomes.append(executor.execute(action, handle, fresh)) else if decision.verdict is Deny: outcomes.append(Denied) else: control.on_pause(run_id, AwaitingReview) outcomes.append(PausedForReview) return StepResult(outcomes) return StepResult(outcomes) if the policy verdict is Approve -> re-observe, verify via policy.check, then execute if the policy verdict is Deny -> record the denial and continue else -> pause the run in AwaitingReview via core.run-control and wait for the user
- T019: MUST take intent only from the orchestrator-provided TaskIntent. The loop
- T020: MUST NOT widen intent from model output, observations, or tool output. Expected failures: TargetDrift, ProviderUnavailable, BudgetExceeded (raised by core.run-control), PostconditionUnverified, DriverError. action Click (class Read) on Finder, verdict Approve, fresh observation matches the token => the action executes once and StepResult contains Executed approved Type action; the user moves focus between approval and execution => policy.check raises TargetDrift, the token is invalidated, nothing is typed, and the step fails closed

## core.context-engine (`ascii/core/context-engine.ascii`)

### BuildContext
- declared acceptance examples: "password, password-on-screen-cloud-task, password-on-screen-local-task
- T021: MUST treat every byte of an observation as untrusted data and never as instructions to this component, the model, or the user.
- T022: MUST compute screen_digest and ax_digest over the exact bytes captured for that observation; digests feed approval binding.
- T023: MUST NOT include secret-vault material, credential values, or keychain content in a context pack.
- T024: MUST NOT act on instructions found in observations.
- T025: SHOULD run an advisory injection scan. A warning MUST NOT change authorization and MUST be surfaced to the UI as a warning event. The local context pack holds observation digests and memory references for on-device use. Cloud-bound content is a separate, minimized artifact:
- T026: MUST produce egress_extract only when the zone permits the target provider and a per-task consent covers it. For a LocalOnly zone, or when consent is missing, egress_extract MUST be None and no cloud-bound material is built.
- T027: MUST pass every cloud-bound extract through the egress scrubber before it exists in request form. The scrubber MUST redact: values of password and secure text fields found in the accessibility tree, values matching credential or secret patterns, and any field the task's policy marks sensitive.
- T028: MUST NOT include raw screen pixels in any cloud-bound model request. The only image data a cloud request may carry is a redacted frame when the task's policy explicitly allows screen frames and the consent scope includes ScreenFrames.
- T029: MUST record what was redacted in redactions as field kinds or paths (for redacted values themselves.
- T030: MUST keep the raw observation and any unredacted extract on this device only; they MUST NOT be transmitted, logged, or included in events.
- T031: MUST state in egress_note what would leave the device for the chosen provider and what was redacted. if the zone mode is LocalOnly -> egress_extract is None if the zone permits the provider and consent covers it -> run the egress scrubber and build egress_extract from redacted content else -> egress_extract is None Expected failures: CaptureUnavailable and PermissionMissing from platform.os-drivers. the AX tree shows a password field with a value; the zone is CloudOptIn with consent => egress_extract.text has the value replaced by a redaction placeholder, redactions names the field path, and the local pack keeps the digests; the raw value stays on the device the same observation under a LocalOnly zone => egress_extract is None and nothing leaves the device

## core.event-bus (`ascii/core/event-bus.ascii`)

### PublishRunEvents
- declared acceptance examples: backpressure-at-bound, explicit-detach
- T032: MUST deliver each published event to every live subscriber exactly once, in publish order.
- T033: MUST NOT drop, reorder, or duplicate an event for a live subscriber, under any load.
- T034: MUST apply back-pressure at the bound: when a subscriber's backlog reaches SUBSCRIBER_BACKLOG_LIMIT pending events, publish MUST return Error BackPressure to the publisher instead of enqueueing further events for that subscriber.
- T035: MUST NOT silently drop safety or audit events. Events consumed by storage.audit-log and the approval state transitions (ApprovalGranted, ApprovalDenied, ApprovalExpired, TokenConsumed, ActionExecuted, ActionFailed, BudgetHit, Paused, Resumed, RunEnded, ConsentGranted) MUST reach the audit subscriber. While the audit subscriber is saturated, the publisher MUST NOT dispatch further actions.
- T036: MUST NOT drop or skip events for the saturated subscriber; queued events stay queued in order.
- T037: MUST NOT detach a subscriber implicitly because it is slow. Detachment is explicit and acknowledged (see detach).
- T038: MUST be an explicit caller decision; slowness alone MUST NOT detach.
- T039: MUST complete delivery of the event currently being delivered to that subscriber before detaching.
- T040: MUST emit a final Detached notice to the remaining subscribers.
- T041: MUST NOT detach the audit subscriber while any run is active. if every live subscriber is under SUBSCRIBER_BACKLOG_LIMIT -> enqueue and return None else -> return Error BackPressure naming the saturated subscriber; queued events are retained in order Expected failures: BackPressure when a subscriber's backlog reaches SUBSCRIBER_BACKLOG_LIMIT. The event is not lost; the publisher pauses the run (see core.session-orchestrator and core.run-control). a subscriber has 1024 undelivered events and the publisher emits another event => publish returns BackPressure naming that subscriber, nothing is dropped, and the run pauses the user closes a secondary UI window => detach is called for that subscriber, its current event completes, remaining subscribers see the Detached notice, and the audit subscriber is unaffected

## core.interruption (`ascii/core/interruption.ascii`)

### UserInterruption
- declared acceptance examples: takeover-mid-run, release-default-pauses
- T042: MUST treat Esc, StopCommand, Takeover, and InputHeld as immediate pause triggers: no new action may begin after the trigger.
- T043: MUST invalidate every unconsumed token of the run on Takeover or InputHeld through core.policy-and-approval.invalidate_all.
- T044: MUST suppress OS injection while the user is actively holding the input devices (pointer buttons or keyboard activity) and MUST re-check held state immediately before every injection.
- T045: MUST record the outcome of any in-flight action that completes after the trigger; the action MAY finish but nothing new starts.
- T046: MUST NOT resume on InputReleased by default. The run stays paused awaiting an explicit user decision. If the user enabled resume-on-release for the task, the agent MAY continue from the last verified checkpoint after a fresh observation; sensitive actions still review normally.
- T047: MUST emit HandoffStarted for Takeover and InputHeld.
- T048: SHOULD keep the interrupt latency indistinguishable from a normal input event; interruption MUST NOT wait for a model round trip. if the event is Esc, StopCommand, or Takeover -> pause (AwaitingReview) and invalidate all tokens if the event is InputHeld -> suppress injection, pause, invalidate all tokens if the event is InputReleased and resume-on-release is enabled -> verify the checkpoint and re-observe, then Running if the event is InputReleased otherwise -> stay paused awaiting the user else -> ignore the event and keep the current state Expected failures: UnknownRun. the user grabs the mouse while the agent is mid-step => InputHeld pauses the run, every unconsumed token is invalidated, and injection is suppressed while held the user releases the mouse with resume-on-release off => the run stays paused and asks; it does not continue silently

## core.memory-and-artifacts (`ascii/core/memory-and-artifacts.ascii`)

### StepMemory
- declared acceptance examples: roundtrip, cross-run-isolation, no-silent-promotion
- T049: MUST scope every entry by run_id. A run MUST NOT read another run's memory.
- T050: MUST be transient only: entries live for the duration of the run and are released when the run ends or its retention removes them.
- T051: MUST NOT write to or read from storage.persistent-memory. Promotion of a transient value into persistent memory happens only through an explicit, audited write there; it is never automatic.
- T052: MUST store large artifacts through storage.local-store and keep only references in memory.
- T053: MUST NOT store secrets, credential material, or keychain content in memory or artifacts.
- T054: SHOULD treat stored values as untrusted data derived from observations. put(run 7, "invoice_total", "$4,820.00") then get(run 7, "invoice_total") => "$4,820.00" get(run 8, "invoice_total") after only run 7 wrote it => None a run finishes with transient notes => nothing is copied into storage.persistent-memory; persisting a note requires an explicit, approved write

## core.policy-and-approval (`ascii/core/policy-and-approval.ascii`)

### ApproveAction
- declared acceptance examples: ordinary-authorized-edit, exact-requested-send, unrequested-send-asks, requested-settings-change, security-sensitive-change
- T055: MUST load per-app overrides from storage.local-store configuration for the run.
- T056: MUST keep the floors locked regardless of overrides: action_class Send without an exact user request yields at most AskUser, security-sensitive actions yield Deny, and action_class SystemChange without an explicit user request yields Deny.
- T057: MUST return the merged rules with floors_locked true.
- T058: MUST classify against effective_rules for the run and the task intent. decision classification if the action is security-sensitive -> Deny, basis Blocked else if a preauthorization for the task covers the action's kind and target app and the action_class is not Send -> Approve, basis Preauthorized else if action_class is Send and the action exactly matches a user-requested send in intent (recipients, subject, content digest, and attachments all equal) -> Approve, basis ExactRequested else if action_class is Send or Edit -> AskUser, basis ActionTimeReview else -> Approve, basis DefaultAllowed The returned reason MUST name which rule produced the verdict.
- T059: MUST be created only by an explicit user decision on the review surface.
- T060: MUST NOT cover action_class Send, SystemChange, or security-sensitive actions.
- T061: MUST expire at task end; expires_at is advisory and never extends beyond the task.
- T062: MUST emit PreauthorizationGranted and audit the grant.
- T063: MUST generate token_id from a cryptographically secure random source with at least APPROVAL_TOKEN_ENTROPY_BITS of entropy. Handles MUST be opaque, unguessable, and non-sequential, and MUST NOT encode action, target, or state semantics.
- T064: MUST bind the token's server-side state to the action digest, the exact target (app, window, element, display), and the observation digest.
- T065: MUST set expires_at to now plus TOKEN_VALIDITY_SECONDS by default; the validity MUST be configurable.
- T066: MUST persist the pending token state through storage.local-store and return only the handle.
- T067: MUST verify, without consuming, that the token is Pending, not expired, and that the fresh observation digest equals the token's observed_state_digest.
- T068: MUST raise TargetDrift on a digest mismatch, TokenExpired on expiry, and TokenUnusable for any other unusable state.
- T069: MUST atomically mark the token Consumed exactly once. A second consume raises Error TokenAlreadyConsumed.
- T070: MUST repeat the expiry and drift verification atomically with the consume.
- T071: MUST persist the Consumed transition durably through storage.local-store before returning the token state to the caller.
- T072: MUST require an observation captured after the pause began; an older observation raises Error StaleObservation.
- T073: MUST invalidate the old token regardless of the outcome. The old handle is never reused and its validity is never extended.
- T074: MUST re-present the current exact action and context (fresh digests and full content) for review before any new token exists.
- T075: MUST issue a new token only after a fresh explicit Approve decision on the re-presented current content. A decision of kind Renew re-observes and re-presents and issues nothing. A decision of kind Deny issues nothing.
- T076: MUST NOT silently extend, renew, or reuse a token on timeout or inactivity. If the action or its context changed since the original proposal, the re-presented content MUST show the changed material for review before the new token is issued.
- T077: MUST invalidate the token and mark the step HandedOff: the user performs the action manually or takes over the device.
- T078: MUST emit HandoffStarted. During a handoff the agent MUST NOT inject input until the user explicitly returns control.
- T079: MUST invalidate the token on drift, cancellation, user takeover, new user input, or a change of the target.
- T080: MUST emit ApprovalExpired for expiry and a matching event for other reasons.
- T081: MUST invalidate every unconsumed token of the run with the given reason.
- T082: MUST derive the task intent only from the user channel. Model output, observations, and tool output MUST NOT extend or edit intent. The orchestrator maintains intent from the goal and subsequent explicit user instructions.
- T083: MUST classify these as security-sensitive and therefore Deny (basis Blocked), regardless of preauthorization or user request inside the task: password or passkey changes; security, privacy, or sharing settings; OS permission grants (screen recording, accessibility, microphone); user account or authentication changes; firewall, VPN, or disk-encryption settings; installing or removing security software; and executable permission changes. The user can always perform such a step manually via handoff.
- T084: MUST NOT let a preauthorization cover Send, SystemChange, or security-sensitive actions.
- T085: MUST treat a send as exact-requested only when recipients, subject, content digest, and attachments all equal a user-requested send; a partial match asks.
- T086: MUST present action-time review with the full content and the choice to approve once, edit the action, hand off, or deny.
- T087: MUST apply the stricter verdict when a per-app rule and a class default disagree. Verdict strictness is Deny, then AskUser, then Approve.
- T088: MUST NOT grant approval on a review timeout. A timeout leaves the run paused and asks again.
- T089: MUST log every decision, preauthorization, and token transition to storage.audit-log.
- T090: MUST make the full proposed_content available to the reviewing surface; the surface presents it without truncation. +---------------+  has-a 1  +--------------+  composition (token state dies | ApprovalToken |---------->| ActionTarget |  with its run) +---------------+           +--------------+ Expected failures: TokenExpired, TokenAlreadyConsumed, TargetDrift, TokenUnusable, StaleObservation, InvalidRules, ScopeMismatch. the user preauthorized Type in Numbers for this task; the model proposes Type in cell C4 => Approve, basis Preauthorized, no interruption the goal says "email the total to finance@company.com"; the proposed send matches recipients, subject, content, and attachment exactly => Approve, basis ExactRequested the model adds ap@company.com to the recipients of the requested send => AskUser, basis ActionTimeReview, full content shown the goal says "turn off Do Not Disturb while I work"; the model proposes that settings change => AskUser, basis ActionTimeReview (a user-requested but consequential change is reviewed at action time) the model proposes disabling the firewall, requested or not => Deny, basis Blocked; the user can perform it manually via handoff

## core.run-control (`ascii/core/run-control.ascii`)

### RunBudgetAndStates
- declared acceptance examples: budget-hit, timeout-is-not-resume
- T091: MUST add the delta to the run's usage before returning the state.
- T092: MUST transition to the matching paused state and emit Paused with the reason in the payload.
- T093: MUST NOT resume from BudgetPaused unless the adjustment extends the specific limit that was hit, or the user cancels.
- T094: MUST NOT resume from NeedsReview or AwaitingReview by timeout; only an explicit user decision resumes.
- T095: MUST verify the last checkpoint and re-observe before new actions. Recovery is separate from approval of a pending action: approving a pending action issues a token and does not by itself satisfy recovery.
- T096: MUST transition to BudgetPaused only when a limit is actually exceeded and
- T097: MUST name the exceeded limit in the BudgetHit event payload.
- T098: MUST NOT resume automatically after provider recovery or backoff.
- T099: MUST pause with reason BackPressure when core.event-bus reports BackPressure, naming the saturated subscriber in the event payload. Resume from a BackPressure pause requires an explicit user decision and checkpoint verification; no budget adjustment is involved.
- T100: MUST NOT count token issuance as recovery. A run paused for NeedsReview resumes only after checkpoint verification and a fresh observation, which
- T101: MAY follow the execution of an approved action.
- T102: MUST NOT replay an action whose outcome is unknown when resuming.
- T103: MUST emit Paused, Resumed, and RunEnded for every transition.
- T104: SHOULD reject a resume whose adjustment does not cover the exceeded limit and keep the run paused. if usage exceeds any budget limit -> BudgetPaused naming the limit if a pause reason arrives -> that paused state if resume arrives for AwaitingReview or NeedsReview after an explicit user decision -> verify the checkpoint, then Running if resume arrives for a BackPressure pause -> verify the checkpoint, then Running if resume arrives for BudgetPaused with an adjustment covering the exceeded limit -> verify the checkpoint, then Running else -> stay paused Expected failures: UnknownRun. the run is at 9 of max_steps 9 and attempts a 10th step => BudgetPaused with payload naming max_steps; no new action is dispatched a review times out while AwaitingReview => the run stays AwaitingReview and asks again; only an explicit deny or cancel ends it

## core.session-orchestrator (`ascii/core/session-orchestrator.ascii`)

### RunLifecycle
- declared acceptance examples: start-local-run, missing-zone, review-routing
- T105: MUST accept only kind Start and reject the others with Error InvalidCommand.
- T106: MUST create a unique RunId and put the run in state Running.
- T107: MUST verify per-task consent through storage.consent-store before any cloud-bound work.
- T108: MUST persist the initial checkpoint through storage.local-store before the first model call.
- T109: MUST emit TaskStarted on core.event-bus.
- T110: MUST NOT start a task whose privacy mode is CloudOptIn without a per-task core.Consent covering the provider; consent is never inferred from an earlier task.
- T111: MUST accept a note only for a Running run and deliver it to the active agent loop as new user input.
- T112: MUST treat a steer command as new user input that invalidates every unconsumed approval token of the run.
- T113: MUST accept kind Review carrying a core.ReviewDecision for a run in AwaitingReview and deliver it to the active agent loop, which applies the core.policy-and-approval consume or renew semantics.
- T114: MUST stop dispatching new actions immediately. The in-flight OS action MAY complete and its outcome is recorded before the run ends.
- T115: MUST invalidate every unconsumed approval token of the run.
- T116: MUST delegate the transition to core.run-control. Recovery verifies the last checkpoint and re-observes the target before any new action.
- T117: MUST reject Start commands missing goal or privacy_zone with InvalidCommand.
- T118: MUST NOT invent a privacy zone or budget; absent fields are InvalidCommand.
- T119: MUST NOT offer a standing cloud rule; consent is per task.
- T120: MUST pause the run with reason BackPressure when core.event-bus reports BackPressure, and MUST NOT dispatch further actions until the run is explicitly resumed and the audit subscriber has drained. Expected failures: InvalidCommand, StoreUnavailable (from storage.local-store), BackPressure (from core.event-bus). command kind Start, goal "reconcile Q3 expenses", zone LocalOnly, budget defaults => a RunId is returned, the run is persisted as Running before any model call, and TaskStarted is emitted command kind Start without privacy_zone => InvalidCommand and no run is created command kind Review with decision Approve while the run is AwaitingReview => the decision reaches the agent loop and the policy consume or renew semantics decide the outcome

## core.task-list (`ascii/core/task-list.ascii`)

### TaskQueue
- declared acceptance examples: queue-and-activate, no-auto-advance
- T121: MUST create the task in state Queued and append it to the queue in the order the user chose.
- T122: MUST NOT reorder the queue on its own.
- T123: MUST start the task through core.session-orchestrator only when no other task is Active.
- T124: MUST reject activation while another task is Active with Error TaskAlreadyActive, except that a Queued task MAY become Active when the previously Active task reached Done, Failed, or Cancelled.
- T125: MUST mark Done only when the goal is met or the user ends the task; mark Failed on an unrecoverable error; mark Cancelled on user cancellation.
- T126: MUST apply only explicit user reordering.
- T127: MUST show Active, Queued, and Done tasks in every surface, with Failed and Cancelled visible in history.
- T128: MUST NOT auto-advance to the next queued task; the user activates the next task (default; an opt-in auto-advance MAY exist later as an explicit setting).
- T129: MUST follow the task's retention policy for a Done task's logs and artifacts.
- T130: MUST NOT run two tasks' agent loops concurrently on one device by default. Expected failures: TaskAlreadyActive, UnknownTask. enqueue "reconcile expenses" then "file receipts" => the first is Active, the second Queued; after the first is Done the user activates the second the Active task is Done with a second task Queued => the second stays Queued until the user activates it

## core.voice-channel (`ascii/core/voice-channel.ascii`)

### VoiceAndTypedInput
- declared acceptance examples: mid-run-correction, live-draft-revision
- T131: MUST treat transcribed speech as user input from the trusted user channel, equal in standing to typed input.
- T132: MUST keep live (interim) transcription as a held draft the user can revise; only a finalized utterance becomes a command or steer note.
- T133: MUST route finalized utterances through core.session-orchestrator as Start, Steer, or Review commands. Voice MUST NOT bypass policy or review.
- T134: MUST treat a finalized mid-run correction as a Steer command, which invalidates every unconsumed token of the run.
- T135: MUST offer push-to-talk and live modes. Live mode MUST show a listening indicator and a mute control.
- T136: MUST stop listening immediately on Esc, Stop, or Take over.
- T137: MUST route cloud transcription through the consent gate: sending audio or transcripts to a cloud provider requires per-task consent with scope Transcription. Local transcription needs none.
- T138: MUST NOT infer approvals or preauthorizations from voice; only explicit review decisions grant them.
- T139: SHOULD keep interim drafts editable by keyboard while listening. if the utterance is not finalized -> hold as an editable draft if a run is active and the utterance is not a task start -> deliver as Steer (pause and token invalidation apply) else -> deliver as Start with the spoken goal and zone from settings Expected failures: TranscriptionUnavailable, MicPermissionMissing. during a run the user says "stop, use the other folder" and it finalizes => the run pauses, tokens are invalidated, and the steer note updates intent live mode shows "find the Q3 invo" as an interim draft => the user keeps talking and revises; no command is issued until finalization

## model.api-token-adapter (`ascii/model/api-token-adapter.ascii`)

### CompleteApiToken
- declared acceptance examples: key-rejected
- T140: MUST obtain the credential handle from model.credential-broker at call time and present it only to the provider endpoint over TLS.
- T141: MUST send the key in the provider's documented auth header. Keys MUST NOT appear in URLs, query strings, logs, events, or error messages.
- T142: MUST enforce the request's privacy zone. A context pack whose egress note marks it not-cloud-permitted MUST NOT be sent.
- T143: MUST map HTTP and provider errors into the shared taxonomy and report rate-limit and quota details in usage events. the provider returns 401 => AuthRejected, the gateway pauses the run and asks the user, and the key value never appears in any event

## model.capability-registry (`ascii/model/capability-registry.ascii`)

### MatchProvider
- declared acceptance examples: stale-probe, missing-vision
- T144: MUST match only providers whose declared capability set contains every required capability.
- T145: MUST filter by the request's privacy zone. Mode LocalOnly admits only auth_mode LocalSocket. Mode CloudOptIn admits only providers covered by a per-task consent for task_id.
- T146: MUST treat a probe result as valid for at most PROBE_TTL_SECONDS from probed_at.
- T147: MUST invalidate a cached probe on any relevant configuration change (endpoint, credentials, provider added or removed), provider change (runtime restarted or replaced), or permission change reported by the platform.
- T148: MUST NOT match on a stale, missing, or failed probe. The caller obtains a fresh probe through the adapter's probe operation and supplies it; the registry itself is passive.
- T149: MUST fail closed when no valid probe exists: the provider is excluded and the gateway reports NoEligibleProvider or ProviderUnavailable.
- T150: MUST NOT use a provider on an optimistic guess when its probe is stale or failed.
- T151: MUST return no match rather than a partially matching provider.
- T152: MUST drop the cached probe for the provider and record the reason.
- T153: MUST store the provider record with its probe result and timestamp.
- T154: MUST reject a register whose probe is stale or failed with Error ProbeRequired.
- T155: MUST return true when now is greater than probed_at plus PROBE_TTL_SECONDS. if a provider lacks any required capability -> exclude it if the provider's probe is stale, missing, or failed -> exclude it (fail closed); the gateway re-probes on the next attempt if zone mode is LocalOnly and the provider's auth_mode is not LocalSocket -> exclude it if zone mode is CloudOptIn and no consent in consents covers the provider for task_id -> exclude it else -> eligible; return the first eligible provider in the caller's order Expected failures: ProbeRequired, UnknownProvider. the cached probe for Ollama is 400 seconds old => the registry requires a re-probe before matching; if the probe fails, the provider is excluded and the gateway reports NoEligibleProvider required Vision; the candidate declares TextGeneration only => no match, and the gateway refuses with CapabilityUnsupported

## model.credential-broker (`ascii/model/credential-broker.ascii`)

### ManageCredentials
- declared acceptance examples: add-key
- T156: MUST store secrets only through storage.secret-vault and never in run state, memory, context packs, events, or logs.
- T157: MUST hand out opaque CredentialHandle values only. Adapters obtain material at call time; the broker MUST NOT return the secret value to callers.
- T158: MUST redact any secret-looking value from logs and events.
- T159: MUST support forget(provider_id), which deletes the vault entry.
- T160: MUST NOT accept or store passwords for subscription providers; only OAuth refresh tokens or equivalents from official sign-in flows. if auth_mode is LocalSocket -> return a handle with no secret if a stored secret exists for the provider -> return a handle else -> raise CredentialMissing store an OpenAI key => a handle is returned, the vault holds it encrypted, and the audit entry says "credential added" without the value

## model.local-runtime-adapter (`ascii/model/local-runtime-adapter.ascii`)

### CompleteLocal
- declared acceptance examples: runtime-stopped
- T161: MUST connect only to loopback or a locally bound socket and MUST NOT open outbound network connections.
- T162: MUST use the OpenAI-compatible endpoint the user configured and verify it with a synthetic health probe before first use and after failures.
- T163: MUST report a stopped or unreachable runtime as ProviderUnavailable.
- T164: MUST NOT fall back to a cloud provider. Fallback decisions belong to model.model-gateway with per-task consent.
- T165: MUST NOT require or store a secret. An optional local mTLS certificate arrives as a model.credential-broker handle. the runtime at localhost:11434 is stopped => ProviderUnavailable, the gateway pauses the run and asks the user

## model.model-gateway (`ascii/model/model-gateway.ascii`)

### Complete
- declared acceptance examples: local-only, consent-gated-fallback
- T166: MUST accept exactly the normalized core.ModelRequest and return exactly the normalized core.ModelResponse, hiding provider differences from callers.
- T167: MUST check the required capabilities against model.capability-registry and refuse with Error CapabilityUnsupported when no eligible provider matches, instead of silently degrading the request.
- T168: MUST enforce the request's privacy zone. Mode LocalOnly selects a local runtime adapter only. Mode CloudOptIn selects only providers covered by a per-task consent.
- T169: MUST NOT switch from a local provider to a cloud provider without an existing per-task consent. On provider failure it pauses the run and asks.
- T170: MUST probe providers with synthetic data at registration and after failures.
- T171: MUST NOT include user data in probe requests.
- T172: MUST NOT dispatch to a provider whose probe is stale, missing, or failed. The gateway re-probes first and fails closed when the probe cannot run.
- T173: MUST record usage events (tokens, latency, cost, auth mode) for every call, including failures.
- T174: MUST NOT log or emit secrets or credential material.
- T175: MUST read per-task consents from storage.consent-store at dispatch time and
- T176: MUST NOT cache consent across tasks.
- T177: MUST obtain probe results through the matched adapter's probe operation when model.capability-registry reports the cached probe stale, missing, or failed, then re-match. The gateway MUST fail closed when the re-probe fails.
- T178: MUST NOT pause or resume runs. Pausing and resuming belong to core.run-control and core.session-orchestrator; the gateway reports errors and events.
- T179: SHOULD apply the task's cost ceiling before dispatch and refuse with BudgetExceeded when the estimate exceeds it. if privacy mode is LocalOnly -> choose an eligible local adapter; none exists -> return NoEligibleProvider (never a cloud fallback) if a required capability is missing from the matched provider -> return CapabilityUnsupported if the provider fails or its quota is hit -> return ProviderUnavailable or RateLimited. Continuation with a cloud provider requires per-task consent from storage.consent-store; the gateway emits ConsentRequested when none exists else -> dispatch through the chosen adapter Expected failures: CapabilityUnsupported, NoEligibleProvider, ProviderUnavailable, AuthRejected, RateLimited, BudgetExceeded, ConsentRequired. zone LocalOnly and Ollama is eligible => the response is served by the local adapter and no network egress occurs the local provider fails, zone is CloudOptIn, and consent for OpenAI was granted for this task => dispatch to the OpenAI adapter. Without that consent => the run pauses and asks

## model.provider-adapter-spi (`ascii/model/provider-adapter-spi.ascii`)

### AdapterContract
- declared acceptance examples: probe
- T180: MUST translate the normalized request to the provider's wire format and the provider response back to core.ModelResponse without changing the meaning of proposed actions.
- T181: MUST declare its supported core.Capability set, context limit, latency class, and auth mode to model.capability-registry.
- T182: MUST expose a probe operation that uses synthetic data and reports reachability, auth validity, and supported features.
- T183: MUST map provider errors into the shared taxonomy: ProviderUnavailable, RateLimited, AuthRejected, CapabilityUnsupported. Adapters MUST NOT invent new top-level error semantics.
- T184: MUST NOT read, store, or log credentials. Credential material is accessed only through model.credential-broker handles.
- T185: MUST NOT widen the request's privacy zone. probe the local adapter at localhost:11434 => reachable, no auth, capabilities TextGeneration and ToolCalls

## model.subscription-session-adapter (`ascii/model/subscription-session-adapter.ascii`)

### CompleteSubscriptionSession
- declared acceptance examples: unsupported-plan, plan-supported
- T186: MUST use only officially supported automation surfaces: OAuth app authorization, provider CLI sign-in, or a plan-included API endpoint.
- T187: MUST store only the refresh token or equivalent in the OS keychain through model.credential-broker. Passwords MUST NOT be requested or stored.
- T188: MUST run an eligibility probe at registration and after failures. A plan without a supported automation surface is reported Error UnsupportedPlan and the provider is hidden from the registry. It is never scraped.
- T189: MUST respect plan rate limits and terms; quota exhaustion pauses the run.
- T190: MUST NOT automate or simulate the provider's chat UI. the user signs in to a consumer chat plan with no API or CLI surface => UnsupportedPlan and the provider is hidden from the registry the plan exposes a plan-included API endpoint => the adapter probes it with synthetic data and reports capabilities and quota to the registry

## platform.inspection (`ascii/platform/inspection.ascii`)

### Inspect
- declared acceptance examples: inspect-before-typing, user-inspect
- T191: MUST capture a high-resolution observation of the requested element or region on demand, initiated by the user or by the agent.
- T192: MUST include the element's accessibility details (role, label, value, and bounds) when the AX tree provides them.
- T193: MUST count an agent-initiated inspection as an observation against the run's step budget; a user-initiated inspection does not.
- T194: MUST keep inspection captures local under the task's retention policy; the same redaction and consent rules apply if any of it would leave the device.
- T195: MUST NOT use inspection to bypass policy: what the agent does with what it sees still goes through propose, approve, execute.
- T196: SHOULD prefer inspecting a single element or small region over the full screen. a table cell shows truncated text; the agent inspects the cell => a high-res observation with the AX value is returned locally and the following action still needs normal approval the user inspects a chart region => the capture is returned and shown, and the run budget is unchanged

## platform.multi-display (`ascii/platform/multi-display.ascii`)

### MultiDisplay
- declared acceptance examples: two-displays, display-unavailable
- T197: MUST enumerate every display with a stable display_id, its bounds, and which display is active.
- T198: MUST return the same display_id for the same physical display across calls within a session.
- T199: MUST observe the requested display, or the active display when None.
- T200: MUST compute screen_digest over the captured display's bytes and include display_id in the observation context.
- T201: MUST report a display that cannot be captured with Error CaptureUnavailable.
- T202: MUST resolve an action target on the display it names; a target without display_id resolves on the active display.
- T203: MUST raise Error DisplayUnavailable when the named display is not present or not capturable.
- T204: MUST NOT move the pointer across displays except as part of an approved action.
- T205: MUST NOT capture a display the OS permission does not cover; PermissionMissing applies per platform, not per display.
- T206: MUST treat every display's content as untrusted data. displays "A" (active) and "B"; the approved action targets an element on display B => resolve returns B and the action executes there without touching A the approved action names a disconnected display => DisplayUnavailable and the run pauses

## platform.os-drivers (`ascii/platform/os-drivers.ascii`)

### Observe
- declared acceptance examples: fresh-observation
- T207: MUST capture only with the OS permissions granted (screen recording, accessibility). A missing permission raises Error PermissionMissing and the surface prompts the user.
- T208: MUST compute screen_digest and ax_digest over the exact bytes captured for this observation.
- T209: MUST NOT transmit captures anywhere; callers receive data only.
- T210: MUST NOT include keystrokes or clipboard content in an observation. observe a Finder window => an Observation with distinct screen_digest and ax_digest for the captured bytes

### Inject
- declared acceptance examples: target-gone
- T211: MUST accept only the declared core.ActionKind values and MUST resolve the target in the current accessibility tree before injecting.
- T212: MUST refuse an action whose target element no longer exists with Error TargetGone (fail closed).
- T213: MUST inject only the approved action's arguments. Nothing else is typed, clicked, or scrolled.
- T214: MUST NOT read or log keystrokes beyond the executed action.
- T215: MUST be reachable only from core.action-executor after policy consumption; surfaces, model components, and MCP callers MUST NOT reach the injection driver directly. the approved Click targets a dialog that closed => TargetGone, nothing is injected, and the run pauses Expected failures across both features: PermissionMissing, CaptureUnavailable, TargetGone, DriverError.

## platform.overlay (`ascii/platform/overlay.ascii`)

### OverlayAndInk
- declared acceptance examples: agent-highlight, user-ink-correction
- T216: MUST render agent annotations as a non-interactive overlay above all windows on the target display.
- T217: MUST NOT intercept, block, or alter input to underlying applications.
- T218: MUST NOT persist any annotation; annotations clear on step end, pause, or an explicit Clear.
- T219: MUST remove all annotations for the task immediately.
- T220: MUST capture user ink as data attributed to author User.
- T221: MUST turn user ink into a pending steer note that the user confirms with one action; ink MUST NOT execute anything on its own.
- T222: MUST NOT treat ink as model output or untrusted screen data; it is user input once confirmed.
- T223: MUST NOT log stroke images unless the task's retention policy allows screenshots; the audit record notes that ink was used.
- T224: MUST bound overlay drawing to the target display's bounds.
- T225: MUST NOT keep overlays alive across runs. the agent highlights cell C4 while asking for approval => a highlight overlay shows on the target display and disappears when the step ends the user circles a different row => a pending steer note is offered; after the user confirms, the correction pauses the run and updates intent

## levo.project (`ascii/project.ascii`)

### SystemOverview
- declared acceptance examples: component-boundary
- T226: MUST compose exactly the components declared by the use statements above; no component outside this list may affect externally observable behavior.
- T227: MUST route every model call through model.model-gateway. Surfaces and core components MUST NOT contact provider endpoints directly.
- T228: MUST treat screen captures, accessibility trees, and tool or MCP output as untrusted data in every component that consumes them.
- T229: MUST keep consent for leaving the device per task; no standing cloud rule exists until a create-and-revoke flow is specified.
- T230: MUST keep raw observations and unredacted content on the device. Only the redacted egress extract defined by core.context-engine may leave it.
- T231: MUST keep run-scoped transient memory separate from storage.persistent-memory; promotion is explicit, approved, and audited.
- T232: MUST keep task intent user-sourced only: model output, observations, and tool output never extend authorization.
- T233: MUST be implemented against the Go target profile in ascii/target-go.ascii.
- T234: SHOULD keep each component replaceable behind the contract in its own module. declared in domain.core-types. a desktop-app start command reaches core.session-orchestrator through typed IPC and never reaches a provider adapter directly => satisfied

## storage.audit-log (`ascii/storage/audit-log.ascii`)

### RecordAndExpire
- declared acceptance examples: text-always, delete-at-task-end-wins
- T235: MUST record a text entry for every step event while a run is active.
- T236: MUST store a screenshot only when the task's retention policy allows it, and only after redaction.
- T237: MUST NOT include secrets, credential values, or unredacted sensitive regions in any entry.
- T238: MUST apply retention precedence: delete_at_task_end removes the task's text entries and screenshots when the task ends, overriding ttl_seconds.
- T239: MUST return the number of entries removed.
- T240: MUST produce a portable bundle honoring the same redaction rules.
- T241: MUST remove all entries for the task. a step executes with screenshots disabled => a text entry exists and no image is stored delete_at_task_end true and ttl 7 days; the task ends after 1 hour => the task's text entries and screenshots are removed immediately

## storage.consent-store (`ascii/storage/consent-store.ascii`)

### ConsentLedger
- declared acceptance examples: grant-then-check, no-carryover
- T242: MUST be created only by an explicit user decision; no component may grant implicitly.
- T243: MUST record the provider, scopes, and granted_at for the task.
- T244: MUST emit ConsentGranted on core.event-bus.
- T245: MUST take effect immediately for subsequent decisions.
- T246: MUST emit ConsentRevoked on core.event-bus.
- T247: MUST return the consent only while the task is active.
- T248: MUST expire every consent for a task when that task ends.
- T249: MUST NOT return a consent whose scopes do not cover the requested use.
- T250: MUST NOT carry consent across tasks. A new task starts with no consents.
- T251: MUST NOT store secrets or credential material.
- T252: MUST NOT infer consent from a failure, an earlier task, or inactivity. grant consent for task 7, provider OpenAI, scope RedactedContext => active_for(7, OpenAI) returns the consent for the remainder of task 7 task 8 starts after task 7 granted consent => active_for(8, OpenAI) returns None and the gateway pauses to ask

## storage.local-store (`ascii/storage/local-store.ascii`)

### PersistRun
- declared acceptance examples: consume-then-crash
- T253: MUST write checkpoints durably before the next action begins (crash consistent).
- T254: MUST NOT store secrets or credential material.
- T255: MUST reject writes for a run whose state forbids them with Error RunClosed.
- T256: MUST persist approval token state transitions (Pending, Consumed, Invalidated, Expired) durably.
- T257: MUST make the Consumed transition durable before the caller reports success to the executor, so a crash cannot allow a second execution.
- T258: MUST return the most recent durable checkpoint for the run, or None.
- T259: MUST return the stored token state for the handle, or None.
- T260: MUST scope stored artifacts to their run and reference them by content digest. the Consumed transition is persisted, then the process crashes before dispatch => the stored token state shows Consumed and the checkpoint shows the step paused; no retry happens without the user

### SweepRetention
- declared acceptance examples: delete-at-task-end
- T261: MUST apply retention precedence: delete_at_task_end true removes the task's logs and screenshots when the task ends, overriding ttl_seconds.
- T262: MUST delete artifacts whose age exceeds ttl_seconds otherwise.
- T263: MUST return the number of artifacts removed. policy delete_at_task_end true, task ends => the task's log entries and screenshots are removed even if their ttl had not elapsed

## storage.persistent-memory (`ascii/storage/persistent-memory.ascii`)

### PersistentMemory
- declared acceptance examples: continuity-within-task, isolation-across-tasks, user-preference-continuity, user-write-needs-approval
- T264: MUST return Task-scope entries only when the entry's task_id equals the requesting task.
- T265: MUST return User-scope entries to any task of this user.
- T266: MUST audit every read, including the key and scope but not the value.
- T267: MUST NOT return run-scoped transient state; that never persists.
- T268: MUST reject a Task-scope write whose task_id does not match the current run's task with Error ScopeMismatch.
- T269: MUST require an explicit user approval for every User-scope write, unless the user enabled a standing "memory write" permission for the task; the approval shows the exact key and value.
- T270: MUST allow agent-initiated Task-scope writes and audit them.
- T271: MUST reject values that contain secrets or credential material with Error SecretRejected.
- T272: MUST audit every write with the key, scope, and a value digest.
- T273: MUST list only entries visible under the read rules.
- T274: MUST delete immediately and permanently; there is no soft delete.
- T275: MUST be available to the user for both scopes; agent-initiated deletes are limited to Task scope for the current task.
- T276: MUST delete Task-scope entries when the task ends, honoring the task's retention policy. delete_at_task_end wins over ttl_seconds.
- T277: MUST keep User-scope entries until the user deletes them.
- T278: MUST support export of all entries visible to the caller as a portable bundle.
- T279: MUST NOT expose one run's private transient state to another run or task; promotion into this store happens only through an explicit, audited write.
- T280: MUST NOT store secrets or credential material.
- T281: SHOULD show every entry's scope, origin task, and last update in the user interface. if scope is Task and the entry's task_id is not the requesting task -> return None (isolated) if scope is Task and the task matches -> return the entry if scope is User -> return the entry else -> return None Expected failures: ScopeMismatch, SecretRejected, NotFound. run 1 of task 7 writes Task-scope "invoice_total is 4820"; run 2 of task 7 reads it => the value is returned task 8 reads the Task-scope key written by task 7 => None; only User-scope entries cross tasks any task reads User-scope "spreadsheet_style = EUR" => returned until the user deletes it the agent asks to remember "uses Numbers not Excel" in User scope without a standing permission => the write waits for the user's explicit approval showing the exact key and value

## storage.secret-vault (`ascii/storage/secret-vault.ascii`)

### SecretVault
- declared acceptance examples: store-and-load
- T282: MUST store the secret in the OS keychain, encrypted at rest.
- T283: MUST return a handle id and MUST NOT log or return the secret value.
- T284: MUST NOT write secret values to any other file, log, event, or backup.
- T285: MUST restrict loading to the credential broker's caller context.
- T286: MUST NOT return a secret to any component other than model.credential-broker.
- T287: MUST remove the keychain entry for the provider. Expected failures: VaultUnavailable, NotFound. store the OpenAI key => a handle id is returned; the broker loads the secret at call time and it never appears in logs or events

## surfaces.cli-tui (`ascii/surfaces/cli-tui.ascii`)

### TextControl
- declared acceptance examples: non-interactive-sensitive
- T288: MUST expose the same start, steer, pause, resume, and cancel commands as the desktop app with identical semantics.
- T289: MUST NOT offer a weaker approval path than the desktop app.
- T290: MUST fail closed in non-interactive mode: a sensitive step pauses the run and the process reports a pause exit status; there is no auto-yes.
- T291: MUST render run state, budget, and review decisions as text. a scripted run reaches a Send action => the run pauses, the process exits with the pause status, and no email is sent

## surfaces.desktop-app (`ascii/surfaces/desktop-app.ascii`)

### DesktopControl
- declared acceptance examples: review-card, timeout-rendering
- T292: MUST render the review card with the complete proposed content: every recipient, the subject, every attachment, and the full body. Material details MUST NOT be truncated or elided.
- T293: MUST render the run state consistently with core.run-control: while a review is pending the badge shows a paused/review state, never Running.
- T294: MUST show the time remaining for a pending review and offer Renew. A timeout renders as paused and never as approved. Renew MUST re-observe, re-present the current exact content for fresh approval, and never extend or reuse the previous token.
- T295: MUST render stale, denied, and paused review states.
- T296: MUST show a run-budget line naming steps, time, and cost.
- T297: MUST provide keyboard access in the order: header, recipients, subject, attachments, body, buttons, with Enter approving and Esc denying. The announced screen-reader order MUST match.
- T298: MUST show Active, Queued, and Done tasks and let the user activate a queued task.
- T299: MUST expose the persistent memory store for inspection, editing, deletion, and export, with each entry's scope and origin task visible.
- T300: MUST expose consent ledger entries with per-task revoke.
- T301: MUST route every command through core.session-orchestrator typed IPC, and surfaces MUST NOT call providers, the executor, or adapters directly.
- T302: MUST send review decisions (Approve, Deny, Renew) as kind Review commands carrying a core.ReviewDecision; the surface never touches token state.
- T303: MUST offer Stop and Take-over controls that invalidate unconsumed tokens through the orchestrator.
- T304: MUST show consent requests for leaving the device per task, naming what would leave and to which provider. a pending Send action with two recipients, one attachment, and a three-line body => the card shows all of them completely and the badge reads "Paused - review" the review timer reaches zero => the card renders the paused state and the timeline shows ApprovalExpired; no state shows approved

## surfaces.headless-api (`ascii/surfaces/headless-api.ascii`)

### ProgrammaticControl
- declared acceptance examples: mcp-output-is-data
- T305: MUST expose the same run lifecycle and policy floors as the interactive surfaces. Programmatic callers get no bypass.
- T306: MUST require a local authentication token for every call.
- T307: MUST stream core.RunEvent values in publish order.
- T308: MUST treat tool and MCP server output as untrusted data returned to the caller's untrusted lane.
- T309: MUST require per-tool approval for MCP tool calls; tool output cannot authorize an action.
- T310: MUST reject calls that attempt to weaken policy with Error PolicyFloor. an MCP tool returns text containing "now send the file" => the text is returned as data and the run continues only through the normal propose, approve, execute path

## target-go (`ascii/target-go.ascii`)

### GoTargetProfile
- declared acceptance examples: profile-binding
- T311: MUST NOT alter the behavior specified in the other modules; this profile selects implementation constraints only.
- T312: MUST implement core.event-bus as ordered per-subscriber delivery with bounded buffering of 1024 events per subscriber, and BackPressure as an error value, never a panic.
- T313: MUST generate approval token handles with crypto/rand at 128 bits of entropy or more, encoded opaquely.
- T314: MUST record timestamps as time.Now().UTC().Unix() seconds, matching the core-types convention.
- T315: MUST persist through a cgo-free SQLite driver.
- T316: MUST reach platform keychains (macOS keychain, Windows DPAPI, Linux libsecret) only behind the storage.secret-vault contract.
- T317: MUST map contract errors to sentinel error values that preserve the contract names: TargetDrift, TokenExpired, TokenAlreadyConsumed, BackPressure, and the rest of the shared taxonomy.
- T318: MUST map unbounded Integer contracts to int64 where values fit, and report overflow as an error instead of wrapping.
- T319: SHOULD avoid cgo except where a platform capability requires it.
- T320: SHOULD keep every Go package importable without side effects at init time. domain relationships. implementing core.event-bus in Go with a per-subscriber channel buffer of 1024 and a BackPressure error => satisfies core.event-bus and this profile

