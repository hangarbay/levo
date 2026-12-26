import { describe, expect, it } from "vitest";
import type { LevoEvent } from "./api";
import { exceededLimitLabel } from "./components/BudgetLine";
import {
  createInitialState,
  humanizeEvent,
  reviewRemainingMs,
  runBadgeLabel,
  storeReducer,
} from "./store";
import type { LevoState, StoreAction } from "./store";
import {
  FULL_CONTENT,
  RECEIVED_AT,
  RUN_ID,
  SERVER_NOW,
  applyActions,
  makeBudget,
  makeReview,
  makeRun,
  pendingReviewState,
} from "./test/fixtures";

const evt = (type: string, payload: Record<string, string> = {}, at = SERVER_NOW): LevoEvent => ({
  type,
  at,
  payload,
});

describe("store: review lifecycle", () => {
  it("fetches a run into a pending review with server clock metadata", () => {
    const s = pendingReviewState();
    expect(s.activeRunId).toBe(RUN_ID);
    expect(s.reviewState.phase).toBe("pending");
    expect(s.reviewState.runId).toBe(RUN_ID);
    expect(s.reviewState.review?.content).toBe(FULL_CONTENT);
    expect(s.reviewState.expiresAt).toBe(SERVER_NOW + 30);
    expect(s.reviewState.serverNow).toBe(SERVER_NOW);
    expect(s.reviewState.receivedAt).toBe(RECEIVED_AT);
    expect(s.runs[RUN_ID].reviewPhase).toBe("pending");
  });

  it("computes remaining time from server now (drift corrected), not the client clock", () => {
    const rs = { expiresAt: 1030, serverNow: 1000, receivedAt: 1_000_000 };
    expect(reviewRemainingMs(rs, 1_000_000)).toBe(30_000);
    expect(reviewRemainingMs(rs, 1_000_000 + 10_000)).toBe(20_000);
    expect(reviewRemainingMs(rs, 1_000_000 + 30_000)).toBe(0);
    expect(reviewRemainingMs(rs, 1_000_000 + 60_000)).toBeLessThan(0);
    // A server clock that is far ahead of the client clock still works: the
    // delta from receipt time is what matters.
    const skewed = { expiresAt: 9_000_030, serverNow: 9_000_000, receivedAt: 500 };
    expect(reviewRemainingMs(skewed, 500)).toBe(30_000);
    expect(reviewRemainingMs(skewed, 500 + 30_000)).toBe(0);
  });

  it("transitions pending -> expired via an injected clock (no real timers) and logs ApprovalExpired", () => {
    const pending = applyActions([
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
    ]);
    expect(pending.reviewState.phase).toBe("pending");

    const almost = storeReducer(pending, { type: "clock/tick", nowMs: RECEIVED_AT + 29_999 });
    expect(almost.reviewState.phase).toBe("pending");
    expect(almost.timeline.some((e) => e.type === "ApprovalExpired")).toBe(false);

    const expired = storeReducer(almost, { type: "clock/tick", nowMs: RECEIVED_AT + 30_000 });
    expect(expired.reviewState.phase).toBe("expired");
    expect(expired.runs[RUN_ID].reviewPhase).toBe("expired");
    expect(expired.runs[RUN_ID].state).toBe("AwaitingReview");
    expect(expired.timeline.filter((e) => e.type === "ApprovalExpired")).toHaveLength(1);
    const last = expired.timeline[expired.timeline.length - 1];
    expect(last.type).toBe("ApprovalExpired");
    expect(last.text).toContain("ApprovalExpired");
    // Still paused, never approved.
    expect(expired.reviewState.phase).not.toBe("approved");
    expect(expired.runs[RUN_ID].review).toBeDefined();

    // Further ticks do not duplicate the ApprovalExpired timeline entry.
    const later = storeReducer(expired, { type: "clock/tick", nowMs: RECEIVED_AT + 60_000 });
    expect(later.timeline.filter((e) => e.type === "ApprovalExpired")).toHaveLength(1);
  });

  it("never renders an expired review as approved, even if a late ApprovalGranted arrives", () => {
    const expired = applyActions([
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
      { type: "clock/tick", nowMs: RECEIVED_AT + 31_000 },
    ]);
    const afterGrant = storeReducer(expired, {
      type: "events/received",
      events: [evt("ApprovalGranted", { run_id: RUN_ID, action_id: "act-1" })],
    });
    expect(afterGrant.reviewState.phase).toBe("expired");
    expect(afterGrant.runs[RUN_ID].reviewPhase).toBe("expired");
    expect(afterGrant.timeline[afterGrant.timeline.length - 1].type).toBe("ApprovalGranted");

    // A late ApprovalExpired SSE event marks a pending review as expired too.
    const pending = pendingReviewState();
    const fromEvent = storeReducer(pending, {
      type: "events/received",
      events: [evt("ApprovalExpired", { run_id: RUN_ID, action_id: "act-1" })],
    });
    expect(fromEvent.reviewState.phase).toBe("expired");
    expect(fromEvent.runs[RUN_ID].review).toBeDefined();
  });

  it("marks an already-expired review from a run fetch as expired, never pending", () => {
    const run = makeRun({
      now: SERVER_NOW + 40,
      review: makeReview({ expires_at: SERVER_NOW + 30 }),
    });
    const s = applyActions([{ type: "runs/fetched", run, receivedAt: RECEIVED_AT }]);
    expect(s.reviewState.phase).toBe("expired");
    expect(s.timeline.some((e) => e.type === "ApprovalExpired")).toBe(true);
  });

  it("approve clears the review and records the approved phase", () => {
    const pending = pendingReviewState();
    const approved = storeReducer(pending, {
      type: "runs/reviewSucceeded",
      runId: RUN_ID,
      kind: "approve",
      result: { outcomes: ["Send"], done: false, paused: false, paused_for_review: false, note: "ok" },
    });
    expect(approved.runs[RUN_ID].review).toBeUndefined();
    expect(approved.runs[RUN_ID].reviewPhase).toBe("approved");
    expect(approved.runs[RUN_ID].state).toBe("Running");
    expect(approved.reviewState.phase).toBe("approved");
    expect(approved.reviewState.review).toBeUndefined();
    expect(approved.timeline[approved.timeline.length - 1].text).toContain("Review approved");
    // badge must not claim "Paused — review" anymore
    expect(runBadgeLabel(approved.reviewState.phase, approved.runs[RUN_ID].state)).not.toBe(
      "Paused — review",
    );
  });

  it("deny clears the review and records the denied phase distinctly", () => {
    const pending = pendingReviewState();
    const denied = storeReducer(pending, {
      type: "runs/reviewSucceeded",
      runId: RUN_ID,
      kind: "deny",
      result: { outcomes: ["Send"], done: false, paused: true, paused_for_review: false, note: "denied" },
    });
    expect(denied.runs[RUN_ID].review).toBeUndefined();
    expect(denied.reviewState.phase).toBe("denied");
    expect(denied.reviewState.review).toBeUndefined();
    expect(runBadgeLabel(denied.reviewState.phase)).toBe("Review denied");
    expect(runBadgeLabel("expired")).toBe("Paused — review expired");
    expect(runBadgeLabel("pending")).toBe("Paused — review");
    expect(runBadgeLabel("stale")).toBe("Paused — review stale");
  });

  it("puts a drift 409 error in the timeline and marks the review stale (keeps content)", () => {
    const pending = pendingReviewState();
    const error = "policy: target drifted since approval";
    const stale = storeReducer(pending, {
      type: "runs/reviewFailed",
      runId: RUN_ID,
      kind: "approve",
      error,
      result: { outcomes: [], done: false, paused: true, paused_for_review: true, note: "" },
    });
    expect(stale.reviewState.phase).toBe("stale");
    expect(stale.reviewState.message).toBe(error);
    expect(stale.runs[RUN_ID].review).toBeDefined();
    expect(stale.runs[RUN_ID].reviewPhase).toBe("stale");
    const entry = stale.timeline[stale.timeline.length - 1];
    expect(entry.kind).toBe("error");
    expect(entry.text).toBe(error);
    expect(stale.timeline.some((e) => e.text.includes("target drifted since approval"))).toBe(true);
  });

  it("maps an expired token error to the expired phase", () => {
    const pending = pendingReviewState();
    const s = storeReducer(pending, {
      type: "runs/reviewFailed",
      runId: RUN_ID,
      kind: "approve",
      error: "review token expired",
    });
    expect(s.reviewState.phase).toBe("expired");
  });

  it("renew clears the old review/token, then a re-fetch presents the NEW content for fresh approval", () => {
    const pending = pendingReviewState();
    const renewing = storeReducer(pending, {
      type: "runs/reviewSucceeded",
      runId: RUN_ID,
      kind: "renew",
      result: { outcomes: [], done: false, paused: true, paused_for_review: true, note: "renewed" },
    });
    // Old content and old expiry must be gone until the re-fetch arrives.
    expect(renewing.runs[RUN_ID].review).toBeUndefined();
    expect(renewing.reviewState.review).toBeUndefined();
    expect(renewing.reviewState.expiresAt).toBeUndefined();
    expect(renewing.reviewState.phase).toBe("renewing");
    expect(renewing.runs[RUN_ID].needsReviewFetch).toBe(true);
    expect(runBadgeLabel(renewing.reviewState.phase)).toBe("Paused — refreshing review");

    const freshRun = makeRun({
      now: SERVER_NOW + 5,
      review: makeReview({
        action_id: "act-2",
        content: "Renewed: the current exact content",
        arguments: {
          to: "new@example.com",
          subject: "Fresh subject",
          attachments: "new.pdf",
          body: "fresh body",
        },
        expires_at: SERVER_NOW + 65,
      }),
    });
    const refreshed = storeReducer(renewing, {
      type: "runs/fetched",
      run: freshRun,
      receivedAt: RECEIVED_AT + 10_000,
    });
    expect(refreshed.reviewState.phase).toBe("pending");
    expect(refreshed.reviewState.actionId).toBe("act-2");
    expect(refreshed.reviewState.review?.content).toBe("Renewed: the current exact content");
    expect(refreshed.reviewState.expiresAt).toBe(SERVER_NOW + 65);
    expect(refreshed.reviewState.review?.arguments.to).toBe("new@example.com");
  });

  it("SSE ApprovalRequested clears a review for a different action and requests a re-fetch", () => {
    const pending = pendingReviewState();
    const s = storeReducer(pending, {
      type: "events/received",
      events: [evt("ApprovalRequested", { run_id: RUN_ID, action_id: "act-9", target_app: "Numbers", step_id: "step-3" })],
    });
    expect(s.runs[RUN_ID].review).toBeUndefined();
    expect(s.runs[RUN_ID].needsReviewFetch).toBe(true);
    expect(s.runs[RUN_ID].state).toBe("AwaitingReview");
    const entry = s.timeline[s.timeline.length - 1];
    expect(entry.text).toBe("ApprovalRequested — Numbers · step-3");
  });

  it("approval granted via SSE clears a pending review and moves the run to Running", () => {
    const pending = pendingReviewState();
    const s = storeReducer(pending, {
      type: "events/received",
      events: [evt("ApprovalGranted", { run_id: RUN_ID, action_id: "act-1" })],
    });
    expect(s.reviewState.phase).toBe("approved");
    expect(s.runs[RUN_ID].review).toBeUndefined();
    expect(s.runs[RUN_ID].state).toBe("Running");
  });
});

describe("store: budget", () => {
  it("keeps the fetched budget and BudgetHit pauses with the exceeded limit named", () => {
    const s0 = applyActions([
      {
        type: "runs/fetched",
        run: makeRun({
          state: "Running",
          review: undefined,
          budget: makeBudget({ steps: 19, max_steps: 20 }),
        }),
        receivedAt: RECEIVED_AT,
      },
    ]);
    expect(s0.runs[RUN_ID].budget?.steps).toBe(19);

    const hit = storeReducer(s0, {
      type: "events/received",
      events: [evt("BudgetHit", { run_id: RUN_ID, limit: "max_steps", reason: "max_steps reached" })],
    });
    expect(hit.runs[RUN_ID].state).toBe("BudgetPaused");
    expect(hit.runs[RUN_ID].budget?.exceeded_limit).toBe("max_steps");
    expect(exceededLimitLabel(hit.runs[RUN_ID].budget)).toBe("steps");
    expect(hit.timeline[hit.timeline.length - 1].type).toBe("BudgetHit");
  });

  it("an exceeded_limit budget is preserved through a run fetch and cleared on resume", () => {
    const exceededBudget = makeBudget({ steps: 20, max_steps: 20, exceeded_limit: "max_steps" });
    const s = applyActions([
      {
        type: "runs/fetched",
        run: makeRun({ state: "BudgetPaused", review: undefined, budget: exceededBudget }),
        receivedAt: RECEIVED_AT,
      },
    ]);
    expect(s.runs[RUN_ID].state).toBe("BudgetPaused");
    expect(exceededLimitLabel(s.runs[RUN_ID].budget)).toBe("steps");

    const resumed = storeReducer(s, {
      type: "runs/resumeSucceeded",
      runId: RUN_ID,
      status: "resumed",
    });
    expect(resumed.runs[RUN_ID].state).toBe("Running");
    expect(resumed.runs[RUN_ID].budget?.exceeded_limit).toBe(false);
    expect(exceededLimitLabel(resumed.runs[RUN_ID].budget)).toBeNull();
  });

  it("exceededLimitLabel names steps, time, and cost from string or boolean limit values", () => {
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: "max_steps" }))).toBe("steps");
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: "wall_clock_seconds" }))).toBe("time");
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: "cost_milli" }))).toBe("cost");
    expect(
      exceededLimitLabel(makeBudget({ steps: 20, max_steps: 20, exceeded_limit: true })),
    ).toBe("steps");
    expect(
      exceededLimitLabel(
        makeBudget({ elapsed_seconds: 600, wall_clock_seconds: 600, exceeded_limit: true }),
      ),
    ).toBe("time");
    expect(
      exceededLimitLabel(
        makeBudget({ cost_milli: 1000, cost_limit_milli: 1000, exceeded_limit: true }),
      ),
    ).toBe("cost");
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: "" }))).toBeNull();
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: false }))).toBeNull();
    expect(exceededLimitLabel(undefined)).toBeNull();
  });
});

describe("store: consents", () => {
  const requestEvent = evt("ConsentRequested", {
    run_id: RUN_ID,
    task_id: "task-7",
    provider_id: "openai",
    scopes: "RedactedContext,ScreenFrames",
  });

  it("shows a consent request from SSE and records it in the timeline", () => {
    const s = storeReducer(createInitialState(), {
      type: "events/received",
      events: [requestEvent],
    });
    expect(s.consentRequests).toHaveLength(1);
    expect(s.consentRequests[0]).toEqual({
      task_id: "task-7",
      provider_id: "openai",
      scopes: ["RedactedContext", "ScreenFrames"],
      requested_at: SERVER_NOW,
    });
    expect(s.timeline[s.timeline.length - 1].type).toBe("ConsentRequested");
    expect(s.timeline[s.timeline.length - 1].text).toContain("openai");
    expect(s.timeline[s.timeline.length - 1].text).toContain("task-7");
  });

  it("grant updates the ledger, removes the request, and keeps other requests", () => {
    let s = storeReducer(createInitialState(), {
      type: "events/received",
      events: [
        requestEvent,
        evt("ConsentRequested", {
          run_id: RUN_ID,
          task_id: "task-8",
          provider_id: "anthropic",
          scopes: "FileContents",
        }),
      ],
    });
    expect(s.consentRequests).toHaveLength(2);

    s = storeReducer(s, {
      type: "consents/granted",
      task_id: "task-7",
      provider_id: "openai",
      scopes: ["RedactedContext", "ScreenFrames"],
      at: SERVER_NOW + 1,
    });
    expect(s.consents).toHaveLength(1);
    expect(s.consents[0]).toEqual({
      task_id: "task-7",
      provider_id: "openai",
      scopes: ["RedactedContext", "ScreenFrames"],
      granted_at: SERVER_NOW + 1,
    });
    expect(s.consentRequests).toHaveLength(1);
    expect(s.consentRequests[0].task_id).toBe("task-8");
    expect(s.timeline[s.timeline.length - 1].type).toBe("ConsentGranted");

    // Granting the same task+provider again upserts instead of duplicating.
    s = storeReducer(s, {
      type: "consents/granted",
      task_id: "task-7",
      provider_id: "openai",
      scopes: ["RedactedContext"],
      at: SERVER_NOW + 2,
    });
    expect(s.consents).toHaveLength(1);
    expect(s.consents[0].scopes).toEqual(["RedactedContext"]);
  });

  it("deny removes the request without adding a ledger entry", () => {
    let s = storeReducer(createInitialState(), {
      type: "events/received",
      events: [requestEvent],
    });
    s = storeReducer(s, {
      type: "consentRequest/denied",
      task_id: "task-7",
      provider_id: "openai",
    });
    expect(s.consentRequests).toHaveLength(0);
    expect(s.consents).toHaveLength(0);
    expect(s.timeline[s.timeline.length - 1].type).toBe("ConsentDenied");
  });

  it("SSE ConsentGranted populates the ledger and ConsentRevoked removes only the matching entry", () => {
    let s = storeReducer(createInitialState(), {
      type: "events/received",
      events: [
        requestEvent,
        evt("ConsentGranted", {
          task_id: "task-7",
          provider_id: "openai",
          scopes: "RedactedContext,ScreenFrames",
          granted_at: "1700000100",
        }),
        evt("ConsentGranted", {
          task_id: "task-8",
          provider_id: "openai",
          scopes: "RedactedContext",
          granted_at: "1700000110",
        }),
      ],
    });
    expect(s.consentRequests).toHaveLength(0);
    expect(s.consents).toHaveLength(2);
    expect(s.consents[0].scopes).toEqual(["RedactedContext", "ScreenFrames"]);
    expect(s.consents[0].granted_at).toBe(1_700_000_100);

    s = storeReducer(s, {
      type: "events/received",
      events: [evt("ConsentRevoked", { task_id: "task-7", provider_id: "openai" })],
    });
    expect(s.consents).toHaveLength(1);
    expect(s.consents[0].task_id).toBe("task-8");

    // Direct revoke action (used by the per-task Revoke button).
    s = storeReducer(s, { type: "consents/revoked", task_id: "task-8", provider_id: "openai" });
    expect(s.consents).toHaveLength(0);
  });

  it("fetched consents replace the ledger and clear the error", () => {
    const initial = storeReducer(createInitialState(), { type: "consents/failed", error: "boom" });
    expect(initial.consentsError).toBe("boom");
    const s = storeReducer(initial, {
      type: "consents/fetched",
      consents: [{ task_id: "task-1", provider_id: "openai", scopes: ["Transcription"], granted_at: 1 }],
    });
    expect(s.consents).toHaveLength(1);
    expect(s.consentsError).toBeUndefined();
  });
});

describe("store: timeline ordering and unknown events", () => {
  it("preserves SSE event ordering and appends API-driven transitions afterwards", () => {
    const events: LevoEvent[] = [
      evt("TaskStarted", { run_id: RUN_ID, task_id: "task-1" }, 100),
      evt("ApprovalRequested", { run_id: RUN_ID, target_app: "Numbers", step_id: "step-1" }, 101),
      evt("TokenConsumed", { run_id: RUN_ID, step_id: "step-1" }, 102),
      evt("BudgetHit", { run_id: RUN_ID, limit: "cost_milli" }, 103),
      evt("RunEnded", { run_id: RUN_ID, reason: "goal met" }, 104),
    ];
    let s = storeReducer(createInitialState(), { type: "events/received", events });
    expect(s.timeline.map((e) => e.type)).toEqual([
      "TaskStarted",
      "ApprovalRequested",
      "TokenConsumed",
      "BudgetHit",
      "RunEnded",
    ]);
    expect(s.timeline.map((e) => e.id)).toEqual([1, 2, 3, 4, 5]);
    expect(s.timeline.map((e) => e.at)).toEqual([100, 101, 102, 103, 104]);

    // Later batches append in order after earlier entries.
    s = storeReducer(s, {
      type: "events/received",
      events: [evt("SubscriberDetached", { subscriber: "sse-2" }, 105)],
    });
    s = storeReducer(s, {
      type: "runs/commandFailed",
      runId: RUN_ID,
      command: "steer",
      error: "run ended",
    });
    expect(s.timeline.map((e) => e.type)).toEqual([
      "TaskStarted",
      "ApprovalRequested",
      "TokenConsumed",
      "BudgetHit",
      "RunEnded",
      "SubscriberDetached",
      "CommandFailed",
    ]);
    expect(s.timeline.map((e) => e.id)).toEqual([1, 2, 3, 4, 5, 6, 7]);
  });

  it("ignores unknown event types entirely", () => {
    const before: LevoState = pendingReviewState();
    const after = storeReducer(before, {
      type: "events/received",
      events: [
        evt("SomethingNew", { run_id: RUN_ID, target_app: "Numbers" }),
        evt("", { run_id: RUN_ID }),
        evt("totally-made-up", { run_id: RUN_ID, reason: "x" }),
      ],
    });
    expect(after).toBe(before);
    expect(after.timeline).toHaveLength(before.timeline.length);
    expect(after.reviewState.phase).toBe("pending");
  });

  it("preserves order of mixed known and unknown events in one batch", () => {
    const s = storeReducer(createInitialState(), {
      type: "events/received",
      events: [
        evt("TaskStarted", { run_id: RUN_ID }, 1),
        evt("UnknownOne", { run_id: RUN_ID }, 2),
        evt("ApprovalRequested", { run_id: RUN_ID, target_app: "Mail", step_id: "step-2" }, 3),
        evt("UnknownTwo", {}, 4),
        evt("RunEnded", { run_id: RUN_ID }, 5),
      ],
    });
    expect(s.timeline.map((e) => e.type)).toEqual(["TaskStarted", "ApprovalRequested", "RunEnded"]);
    expect(s.timeline.map((e) => e.at)).toEqual([1, 3, 5]);
  });

  it("humanizes event payloads", () => {
    expect(
      humanizeEvent(evt("ApprovalRequested", { run_id: "r", target_app: "Numbers", step_id: "step-3" })),
    ).toBe("ApprovalRequested — Numbers · step-3");
    expect(
      humanizeEvent(
        evt("ApprovalRequested", {
          run_id: "r",
          target_app: "Numbers",
          step_id: "step-3",
          action_digest: "abc123",
        }),
      ),
    ).toBe("ApprovalRequested — Numbers · step-3");
    expect(
      humanizeEvent(evt("ApprovalDenied", { run_id: "r", target_app: "Mail", reason: "user denied" })),
    ).toBe("ApprovalDenied — Mail · user denied");
    expect(humanizeEvent(evt("TokenConsumed", { run_id: "r", action_id: "a1" }))).toBe(
      "TokenConsumed — action id: a1",
    );
    expect(humanizeEvent(evt("ProviderFailed", { run_id: "r", provider_id: "openai", error: "timeout" }))).toBe(
      "ProviderFailed — provider id: openai · error: timeout",
    );
    expect(humanizeEvent(evt("SubscriberDetached", { run_id: "r" }))).toBe("SubscriberDetached");
  });

  it("RunEnded and RunCancelled clear pending reviews and set terminal states", () => {
    const pending = pendingReviewState();
    const ended = storeReducer(pending, {
      type: "events/received",
      events: [evt("RunEnded", { run_id: RUN_ID })],
    });
    expect(ended.runs[RUN_ID].state).toBe("Ended");
    expect(ended.runs[RUN_ID].review).toBeUndefined();
    expect(ended.reviewState.phase).toBe("none");

    const cancelled = storeReducer(pending, {
      type: "events/received",
      events: [evt("RunCancelled", { run_id: RUN_ID })],
    });
    expect(cancelled.runs[RUN_ID].state).toBe("Cancelled");
    expect(cancelled.runs[RUN_ID].review).toBeUndefined();
  });

  it("cancel command success clears review and stops the run", () => {
    const pending = pendingReviewState();
    const s = storeReducer(pending, {
      type: "runs/commandSucceeded",
      runId: RUN_ID,
      command: "cancel",
      status: "cancelled",
    });
    expect(s.runs[RUN_ID].state).toBe("Cancelled");
    expect(s.reviewState.phase).toBe("none");
    expect(s.timeline[s.timeline.length - 1].text).toContain("Run cancelled");
  });
});

describe("store: tasks, memory, connection", () => {
  it("fetches tasks and applies activation results without auto-advancing others", () => {
    const initial: LevoState = createInitialState();
    let s = storeReducer(initial, {
      type: "tasks/fetched",
      tasks: [
        { id: "t1", goal: "Active task", state: "Active" },
        { id: "t2", goal: "Queued task", state: "Queued" },
        { id: "t3", goal: "Queued task 2", state: "Queued" },
      ],
    });
    s = storeReducer(s, { type: "tasks/activateSucceeded", taskId: "t2", state: "Active" });
    expect(s.tasks.find((t) => t.id === "t2")?.state).toBe("Active");
    expect(s.tasks.find((t) => t.id === "t3")?.state).toBe("Queued");
    expect(s.timeline[s.timeline.length - 1].text).toContain("Task t2");

    s = storeReducer(s, { type: "tasks/activateFailed", error: "task already active: t1" });
    expect(s.tasksError).toBe("task already active: t1");
    expect(s.timeline[s.timeline.length - 1].kind).toBe("error");
  });

  it("saves and deletes memory entries keyed by scope + task + key", () => {
    let s = storeReducer(createInitialState(), {
      type: "memory/fetched",
      entries: [
        { key: "invoice_total", scope: "Task", task_id: "task-7", value: "4820", updated_at: 1 },
        { key: "style", scope: "User", value: "EUR", updated_at: 2 },
      ],
    });
    s = storeReducer(s, {
      type: "memory/saved",
      entry: { key: "invoice_total", scope: "Task", task_id: "task-7", value: "5000", updated_at: 3 },
    });
    expect(s.memory.find((m) => m.key === "invoice_total")?.value).toBe("5000");
    expect(s.memory).toHaveLength(2);

    // Same key under a different task does not collide.
    s = storeReducer(s, {
      type: "memory/saved",
      entry: { key: "invoice_total", scope: "Task", task_id: "task-8", value: "12", updated_at: 4 },
    });
    expect(s.memory.filter((m) => m.key === "invoice_total")).toHaveLength(2);

    s = storeReducer(s, { type: "memory/deleted", scope: "Task", key: "invoice_total", task_id: "task-7" });
    expect(s.memory.filter((m) => m.key === "invoice_total")).toHaveLength(1);
    expect(s.memory.find((m) => m.key === "invoice_total")?.task_id).toBe("task-8");

    s = storeReducer(s, { type: "memory/deleted", scope: "User", key: "style" });
    expect(s.memory.some((m) => m.scope === "User")).toBe(false);
  });

  it("tracks connection state and clears errors", () => {
    let s = storeReducer(createInitialState(), {
      type: "connection/set",
      baseUrl: "http://127.0.0.1:4321",
      token: "tok",
      status: "connecting",
    });
    expect(s.connection.baseUrl).toBe("http://127.0.0.1:4321");
    expect(s.connection.token).toBe("tok");
    expect(s.connection.status).toBe("connecting");

    s = storeReducer(s, { type: "connection/set", status: "error", error: "unauthorized" });
    expect(s.connection.error).toBe("unauthorized");
    s = storeReducer(s, { type: "connection/set", status: "connected" });
    expect(s.connection.status).toBe("connected");
    expect(s.connection.error).toBeUndefined();
    expect(s.connection.baseUrl).toBe("http://127.0.0.1:4321");
  });

  it("exposes a pure StoreAction type usable with reduce", () => {
    const actions: StoreAction[] = [
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
      { type: "clock/tick", nowMs: RECEIVED_AT + 1_000 },
    ];
    const s = actions.reduce(storeReducer, createInitialState());
    expect(s.reviewState.phase).toBe("pending");
  });
});

describe("default connection", () => {
  it("uses the local serve port rather than the stale 7777 default", () => {
    expect(createInitialState().connection.baseUrl).toBe("http://127.0.0.1:8787");
  });
});

describe("model result lifecycle", () => {
  it("records the model result in the timeline and run record", () => {
    const state = storeReducer(createInitialState(), {
      type: "runs/fetched",
      run: makeRun({ state: "Running", review: undefined }),
      receivedAt: RECEIVED_AT,
    });
    const next = storeReducer(state, {
      type: "runs/stepSucceeded",
      runId: RUN_ID,
      result: { outcomes: [], done: true, paused: false, paused_for_review: false, result: "Water is wet." },
    });
    expect(next.runs[RUN_ID].result).toBe("Water is wet.");
    expect(next.timeline.some((e) => e.type === "ModelResult" && e.text === "Water is wet.")).toBe(true);
  });
});
