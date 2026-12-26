// Framework-agnostic reducer store for the desktop shell. Pure functions
// only: every time-dependent input (fetch receipt time, the current clock)
// arrives inside the action, which keeps expiry transitions injectable and
// unit-testable without real timers.
//
// State shape: { connection, runs, tasks, memory, consents, timeline,
// reviewState, ... } as required by the desktop surface.

import type {
  ConsentEntry,
  LevoEvent,
  MemoryEntry,
  MemoryScope,
  ModelStatus,
  ReviewKind,
  ReviewView,
  RunBudget,
  RunState,
  RunView,
  StepResult,
  TaskItem,
  TaskState,
} from "./api";

// ---------------------------------------------------------------------------
// state
// ---------------------------------------------------------------------------

export type ConnectionStatus = "disconnected" | "connecting" | "connected" | "reconnecting" | "error";

export interface ConnectionState {
  baseUrl: string;
  token: string;
  status: ConnectionStatus;
  error?: string;
}

export type ReviewPhase =
  | "none"
  | "pending"
  | "expired"
  | "stale"
  | "denied"
  | "approved"
  | "renewing";

export interface ReviewClock {
  /** Server unix seconds captured with the review. */
  serverNow: number;
  /** Client ms clock at fetch receipt, for drift correction. */
  receivedAt: number;
}

export interface RunRecord {
  runId: string;
  state: RunState;
  budget?: RunBudget;
  /** Server unix seconds at the last run fetch. */
  now?: number;
  /** Client ms clock at the last run fetch. */
  receivedAt?: number;
  review?: ReviewView;
  reviewClock?: ReviewClock;
  reviewPhase?: ReviewPhase;
  reviewMessage?: string;
  lastError?: string;
  needsReviewFetch?: boolean;
  /** Last model result text for the active run (cleared on a new step). */
  result?: string;
}

export interface ReviewState {
  phase: ReviewPhase;
  runId?: string;
  review?: ReviewView;
  actionId?: string;
  expiresAt?: number;
  serverNow?: number;
  receivedAt?: number;
  message?: string;
}

export type TimelineKind = "event" | "state" | "command" | "error";

export interface TimelineEntry {
  id: number;
  /** Unix seconds from the event, or 0 for local entries (no clock shown). */
  at: number;
  kind: TimelineKind;
  type: string;
  text: string;
  payload?: Record<string, string>;
  runId?: string;
}

export interface ConsentRequest {
  task_id: string;
  provider_id: string;
  scopes: string[];
  requested_at?: number;
}

export interface LevoState {
  connection: ConnectionState;
  permissions?: Record<string, string>;
  permissionsError?: string;
  permissionRequests?: Record<string, string>;
  activeRunId: string | null;
  runs: Record<string, RunRecord>;
  tasks: TaskItem[];
  tasksError?: string;
  memory: MemoryEntry[];
  memoryError?: string;
  consents: ConsentEntry[];
  consentsError?: string;
  consentRequests: ConsentRequest[];
  model?: ModelStatus;
  modelError?: string;
  timeline: TimelineEntry[];
  reviewState: ReviewState;
  /** Client ms clock from the latest clock/tick action. */
  nowMs: number;
  nextId: number;
}

// ---------------------------------------------------------------------------
// actions
// ---------------------------------------------------------------------------

export type StoreAction =
  | { type: "connection/set"; status: ConnectionStatus; baseUrl?: string; token?: string; error?: string }
  | { type: "runs/started"; runId: string; at?: number }
  | { type: "runs/fetched"; run: RunView; receivedAt: number }
  | { type: "runs/stepSucceeded"; runId: string; result: StepResult; at?: number }
  | { type: "runs/stepFailed"; runId: string; error: string; at?: number }
  | { type: "runs/reviewSucceeded"; runId: string; kind: ReviewKind; result: StepResult; at?: number }
  | {
      type: "runs/reviewFailed";
      runId: string;
      kind: ReviewKind;
      error: string;
      result?: Partial<StepResult>;
      at?: number;
    }
  | { type: "runs/resumeSucceeded"; runId: string; status: string; at?: number }
  | { type: "runs/commandSucceeded"; runId: string; command: "handoff" | "cancel" | "steer"; status: string; at?: number }
  | { type: "runs/commandFailed"; runId: string; command: string; error: string; at?: number }
  | { type: "events/received"; events: LevoEvent[] }
  | { type: "clock/tick"; nowMs: number }
  | { type: "tasks/fetched"; tasks: TaskItem[] }
  | { type: "tasks/failed"; error: string }
  | { type: "permissions/fetched"; permissions: Record<string, string> }
  | { type: "permissions/failed"; error: string }
  | { type: "permission/requested"; permission: string; state: string }
  | { type: "permission/requestFailed"; permission: string; error: string }
  | { type: "tasks/activateSucceeded"; taskId: string; state: TaskState; at?: number }
  | { type: "tasks/activateFailed"; error: string; at?: number }
  | { type: "memory/fetched"; entries: MemoryEntry[] }
  | { type: "memory/failed"; error: string }
  | { type: "memory/saved"; entry: MemoryEntry; at?: number }
  | { type: "memory/deleted"; scope: MemoryScope; key: string; task_id?: string; at?: number }
  | { type: "consents/fetched"; consents: ConsentEntry[] }
  | { type: "consents/failed"; error: string }
  | { type: "consents/granted"; task_id: string; provider_id: string; scopes: string[]; at?: number }
  | { type: "consents/revoked"; task_id: string; provider_id: string; at?: number }
  | { type: "consentRequest/denied"; task_id: string; provider_id: string; at?: number }
  | { type: "model/fetched"; model: ModelStatus }
  | { type: "model/failed"; error: string }
  | { type: "consentRequest/dismissed"; task_id: string; provider_id: string };

// ---------------------------------------------------------------------------
// known events
// ---------------------------------------------------------------------------

export const KNOWN_EVENT_TYPES: ReadonlySet<string> = new Set([
  "TaskStarted",
  "ApprovalRequested",
  "ApprovalGranted",
  "ApprovalDenied",
  "ApprovalExpired",
  "TokenConsumed",
  "ConsentRequested",
  "ConsentGranted",
  "ConsentRevoked",
  "RunEnded",
  "RunCancelled",
  "BudgetHit",
  "Interrupted",
  "ProviderFailed",
  "SubscriberDetached",
]);

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

export const DEFAULT_BASE_URL = "http://127.0.0.1:8787";

export function createInitialState(overrides: Partial<LevoState> = {}): LevoState {
  return {
    connection: { baseUrl: DEFAULT_BASE_URL, token: "", status: "disconnected" },
    permissions: {},
    permissionRequests: {},
    activeRunId: null,
    runs: {},
    tasks: [],
    memory: [],
    consents: [],
    consentRequests: [],
    timeline: [],
    reviewState: { phase: "none" },
    nowMs: 0,
    nextId: 1,
    ...overrides,
  };
}

function addTimeline(state: LevoState, entry: Omit<TimelineEntry, "id">): LevoState {
  const timelineEntry: TimelineEntry = { ...entry, id: state.nextId };
  return { ...state, timeline: [...state.timeline, timelineEntry], nextId: state.nextId + 1 };
}

function finalize(state: LevoState): LevoState {
  return { ...state, reviewState: deriveReviewState(state) };
}

function ensureRun(runs: Record<string, RunRecord>, runId: string): RunRecord {
  return runs[runId] ?? { runId, state: "Running" as RunState };
}

/** Maps a step result onto the run state, keeping terminal states sticky. */
function stateAfterStep(prev: RunState, result: StepResult): RunState {
  if (prev === "Ended" || prev === "Cancelled") return prev;
  if (result.done) return "Ended";
  if (result.paused_for_review) return "AwaitingReview";
  if (result.paused) {
    return prev === "BudgetPaused" || prev === "NeedsReview" ? prev : "NeedsReview";
  }
  return "Running";
}

export function parseScopes(value: unknown): string[] {
  if (Array.isArray(value)) return value.map((v) => String(v)).filter((v) => v !== "");
  if (typeof value !== "string") return [];
  return value
    .split(/[\s,;+]+/)
    .map((s) => s.trim())
    .filter((s) => s !== "");
}

function payloadScopes(payload: Record<string, string>): string[] {
  return parseScopes(payload.scopes ?? payload.scope);
}

function upsertConsent(consents: ConsentEntry[], entry: ConsentEntry): ConsentEntry[] {
  const idx = consents.findIndex(
    (c) => c.task_id === entry.task_id && c.provider_id === entry.provider_id,
  );
  if (idx >= 0) {
    return consents.map((c, i) => (i === idx ? entry : c));
  }
  return [...consents, entry];
}

/** Humanized event text, e.g. "ApprovalRequested — Numbers · step-3". */
export function humanizeEvent(evt: LevoEvent): string {
  const p: Record<string, string> = evt.payload ?? {};
  const primary: string[] = [];
  if (p.target_app) primary.push(p.target_app);
  if (p.step_id) primary.push(p.step_id);

  let summary: string;
  if (primary.length > 0) {
    const extras = [p.reason, p.error].filter((v): v is string => Boolean(v));
    summary = [...primary, ...extras].join(" · ");
  } else {
    const notableKeys = [
      "task_id",
      "provider_id",
      "reason",
      "error",
      "limit",
      "exceeded_limit",
      "budget",
      "action_id",
      "key",
      "scope",
      "subscriber",
      "message",
    ];
    const extras: string[] = [];
    for (const key of notableKeys) {
      const value = p[key];
      if (value) extras.push(`${key.replace(/_/g, " ")}: ${value}`);
    }
    for (const [key, value] of Object.entries(p)) {
      if (key === "run_id" || notableKeys.includes(key)) continue;
      if (value) extras.push(`${key.replace(/_/g, " ")}: ${value}`);
    }
    summary = extras.join(" · ");
  }
  return summary ? `${evt.type} — ${summary}` : evt.type;
}

/** Countdown for a pending review, drift-corrected against the server clock. */
export function reviewRemainingMs(
  reviewState: Pick<ReviewState, "expiresAt" | "serverNow" | "receivedAt">,
  nowMs: number,
): number {
  const { expiresAt, serverNow, receivedAt } = reviewState;
  if (expiresAt === undefined || serverNow === undefined || receivedAt === undefined) return 0;
  const elapsedClientMs = nowMs - receivedAt;
  const estimatedServerMs = serverNow * 1000 + elapsedClientMs;
  return expiresAt * 1000 - estimatedServerMs;
}

/** Badge text for the run state; a pending review always reads as paused. */
export function runBadgeLabel(phase: ReviewPhase, rawState?: RunState): string {
  switch (phase) {
    case "pending":
      return "Paused — review";
    case "renewing":
      return "Paused — refreshing review";
    case "expired":
      return "Paused — review expired";
    case "stale":
      return "Paused — review stale";
    case "denied":
      return "Review denied";
    case "approved":
      return "Review approved";
    default:
      return rawState ?? "Idle";
  }
}

function deriveReviewState(state: LevoState): ReviewState {
  let runId = state.activeRunId;
  if (!runId) {
    const withReview = Object.values(state.runs).find(
      (r) => r.reviewPhase !== undefined && r.reviewPhase !== "none",
    );
    runId = withReview?.runId ?? null;
  }
  if (!runId) return { phase: "none" };
  const run = state.runs[runId];
  if (!run) return { phase: "none", runId };
  const phase = run.reviewPhase ?? (run.review ? "pending" : "none");
  return {
    phase,
    runId,
    review: run.review,
    actionId: run.review?.action_id,
    expiresAt: run.review?.expires_at,
    serverNow: run.reviewClock?.serverNow ?? run.now,
    receivedAt: run.reviewClock?.receivedAt ?? run.receivedAt,
    message: run.reviewMessage,
  };
}

// ---------------------------------------------------------------------------
// event application
// ---------------------------------------------------------------------------

function applyEvent(state: LevoState, evt: LevoEvent): LevoState {
  if (!evt || typeof evt.type !== "string" || !KNOWN_EVENT_TYPES.has(evt.type)) return state;
  const payload: Record<string, string> = evt.payload ?? {};
  const runId = payload.run_id ?? "";
  const at = typeof evt.at === "number" ? evt.at : 0;

  let next = addTimeline(state, {
    at,
    kind: "event",
    type: evt.type,
    text: humanizeEvent(evt),
    payload,
    runId: runId || undefined,
  });

  const patchRun = (id: string, updater: (run: RunRecord) => RunRecord): void => {
    const prev = next.runs[id] ?? ensureRun(next.runs, id);
    next = { ...next, runs: { ...next.runs, [id]: updater(prev) } };
  };

  switch (evt.type) {
    case "TaskStarted": {
      if (runId) {
        patchRun(runId, (r) => ({
          ...r,
          state: r.state === "Ended" || r.state === "Cancelled" ? r.state : "Running",
        }));
        if (!next.activeRunId) next = { ...next, activeRunId: runId };
      }
      break;
    }
    case "ApprovalRequested": {
      if (runId) {
        patchRun(runId, (r) => {
          const actionId = payload.action_id;
          const replacedReview = Boolean(r.review && actionId && r.review.action_id !== actionId);
          if (replacedReview) {
            return {
              ...r,
              state: "AwaitingReview",
              review: undefined,
              reviewClock: undefined,
              reviewPhase: "pending",
              needsReviewFetch: true,
              reviewMessage: undefined,
            };
          }
          return {
            ...r,
            state: "AwaitingReview",
            needsReviewFetch: true,
            reviewPhase:
              r.reviewPhase === "pending" || r.reviewPhase === undefined || !r.review
                ? "pending"
                : r.reviewPhase,
          };
        });
        if (!next.activeRunId) next = { ...next, activeRunId: runId };
      }
      break;
    }
    case "ApprovalGranted": {
      if (runId) {
        patchRun(runId, (r) => {
          // An expired review is never rendered as approved, even if a late
          // ApprovalGranted event arrives.
          if (r.reviewPhase === "expired") return r;
          if (r.reviewPhase === "approved" || r.reviewPhase === "denied") return r;
          if (!r.review && (r.reviewPhase === undefined || r.reviewPhase === "none")) return r;
          return {
            ...r,
            state: r.state === "Ended" || r.state === "Cancelled" ? r.state : "Running",
            review: undefined,
            reviewClock: undefined,
            reviewPhase: "approved",
            needsReviewFetch: false,
            reviewMessage: undefined,
          };
        });
      }
      break;
    }
    case "ApprovalDenied": {
      if (runId) {
        patchRun(runId, (r) => {
          if (r.reviewPhase === "expired") {
            return { ...r, review: undefined, reviewClock: undefined, needsReviewFetch: false };
          }
          if (!r.review && (r.reviewPhase === undefined || r.reviewPhase === "none" || r.reviewPhase === "approved")) {
            return r;
          }
          return {
            ...r,
            review: undefined,
            reviewClock: undefined,
            reviewPhase: "denied",
            needsReviewFetch: false,
          };
        });
      }
      break;
    }
    case "ApprovalExpired": {
      if (runId) {
        patchRun(runId, (r) => {
          if (r.reviewPhase === "approved" || r.reviewPhase === "denied") return r;
          return {
            ...r,
            state: r.state === "Running" ? "AwaitingReview" : r.state,
            reviewPhase: "expired",
            needsReviewFetch: false,
            reviewMessage: r.reviewMessage ?? "Review window expired — nothing was approved",
          };
        });
      }
      break;
    }
    case "TokenConsumed": {
      break;
    }
    case "ConsentRequested": {
      const taskId = payload.task_id ?? "";
      const provider = payload.provider_id ?? "";
      if (provider) {
        const exists = next.consentRequests.some(
          (r) => r.task_id === taskId && r.provider_id === provider,
        );
        if (!exists) {
          next = {
            ...next,
            consentRequests: [
              ...next.consentRequests,
              { task_id: taskId, provider_id: provider, scopes: payloadScopes(payload), requested_at: at },
            ],
          };
        }
      }
      break;
    }
    case "ConsentGranted": {
      const taskId = payload.task_id ?? "";
      const provider = payload.provider_id ?? "";
      if (taskId && provider) {
        const request = next.consentRequests.find(
          (r) => r.task_id === taskId && r.provider_id === provider,
        );
        const scopes = payloadScopes(payload);
        const entry: ConsentEntry = {
          task_id: taskId,
          provider_id: provider,
          scopes: scopes.length > 0 ? scopes : request?.scopes ?? [],
          granted_at: Number.parseInt(payload.granted_at ?? "", 10) || at,
        };
        next = {
          ...next,
          consentRequests: next.consentRequests.filter(
            (r) => !(r.task_id === taskId && r.provider_id === provider),
          ),
          consents: upsertConsent(next.consents, entry),
        };
      }
      break;
    }
    case "ConsentRevoked": {
      const taskId = payload.task_id ?? "";
      const provider = payload.provider_id ?? "";
      if (taskId && provider) {
        next = {
          ...next,
          consents: next.consents.filter(
            (c) => !(c.task_id === taskId && c.provider_id === provider),
          ),
        };
      }
      break;
    }
    case "RunEnded": {
      if (runId) {
        patchRun(runId, (r) => ({
          ...r,
          state: "Ended",
          review: undefined,
          reviewClock: undefined,
          reviewPhase: "none",
          needsReviewFetch: false,
        }));
      }
      break;
    }
    case "RunCancelled": {
      if (runId) {
        patchRun(runId, (r) => ({
          ...r,
          state: "Cancelled",
          review: undefined,
          reviewClock: undefined,
          reviewPhase: "none",
          needsReviewFetch: false,
        }));
      }
      break;
    }
    case "BudgetHit": {
      if (runId) {
        const limit =
          payload.limit ?? payload.exceeded_limit ?? payload.budget ?? payload.reason ?? "";
        patchRun(runId, (r) => ({
          ...r,
          state: "BudgetPaused",
          budget: r.budget
            ? { ...r.budget, exceeded_limit: r.budget.exceeded_limit || limit || "budget" }
            : undefined,
          lastError: limit || undefined,
        }));
      }
      break;
    }
    case "Interrupted": {
      if (runId) {
        const reason = payload.reason ?? payload.error ?? "";
        patchRun(runId, (r) => ({ ...r, lastError: reason || r.lastError }));
      }
      break;
    }
    case "ProviderFailed": {
      if (runId) {
        const err = payload.error ?? payload.reason ?? "";
        patchRun(runId, (r) => ({ ...r, lastError: err || r.lastError }));
      }
      break;
    }
    case "SubscriberDetached": {
      break;
    }
    default:
      break;
  }

  return finalize(next);
}

// ---------------------------------------------------------------------------
// reducer
// ---------------------------------------------------------------------------

export function storeReducer(state: LevoState, action: StoreAction): LevoState {
  switch (action.type) {
    case "connection/set": {
      const connection: ConnectionState = {
        ...state.connection,
        status: action.status,
        error: action.error,
      };
      if (action.baseUrl !== undefined) connection.baseUrl = action.baseUrl;
      if (action.token !== undefined) connection.token = action.token;
      if (action.error === undefined) delete connection.error;
      return finalize({ ...state, connection });
    }

    case "runs/started": {
      const run: RunRecord = {
        runId: action.runId,
        state: "Running",
        receivedAt: undefined,
      };
      return finalize(
        addTimeline(
          {
            ...state,
            runs: { ...state.runs, [action.runId]: run },
            activeRunId: action.runId,
          },
          { at: action.at ?? 0, kind: "command", type: "RunStarted", text: "Run started", runId: action.runId },
        ),
      );
    }

    case "runs/fetched": {
      const view = action.run;
      const prev = state.runs[view.run_id];
      const next: RunRecord = {
        ...(prev ?? { runId: view.run_id, state: view.state }),
        state: view.state,
        budget: view.budget,
        now: view.now,
        receivedAt: action.receivedAt,
        needsReviewFetch: false,
      };
      if (view.review) {
        // A review whose window is already over must never be presented as
        // pending; mark it expired immediately.
        const alreadyExpired = view.review.expires_at <= view.now;
        const wasExpired = prev?.reviewPhase === "expired" && prev.review?.action_id === view.review.action_id;
        next.review = view.review;
        next.reviewClock = { serverNow: view.now, receivedAt: action.receivedAt };
        next.reviewPhase = alreadyExpired ? "expired" : "pending";
        next.reviewMessage = alreadyExpired
          ? "Review window expired — nothing was approved"
          : undefined;
        if (alreadyExpired && !wasExpired) {
          return finalize(
            addTimeline({ ...state, runs: { ...state.runs, [view.run_id]: next }, activeRunId: state.activeRunId ?? view.run_id }, {
              at: view.now,
              kind: "event",
              type: "ApprovalExpired",
              text: "ApprovalExpired — review window closed before a decision",
              runId: view.run_id,
            }),
          );
        }
      } else {
        next.review = undefined;
        next.reviewClock = undefined;
        if (
          next.reviewPhase === "pending" ||
          next.reviewPhase === "expired" ||
          next.reviewPhase === "stale" ||
          next.reviewPhase === "renewing"
        ) {
          next.reviewPhase = "none";
        }
        next.reviewMessage = undefined;
      }
      return finalize({
        ...state,
        runs: { ...state.runs, [view.run_id]: next },
        activeRunId: state.activeRunId ?? view.run_id,
      });
    }

    case "runs/stepSucceeded": {
      let next: LevoState = { ...state };
      let runs = next.runs;
      const prev = ensureRun(runs, action.runId);
      const updated: RunRecord = {
        ...prev,
        state: stateAfterStep(prev.state, action.result),
        result: action.result.result,
      };
      runs = { ...runs, [action.runId]: updated };
      next = { ...next, runs };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "state",
        type: "StepSucceeded",
        text:
          action.result.outcomes.length > 0
            ? `Step outcomes: ${action.result.outcomes.join(", ")}`
            : "Step complete",
        runId: action.runId,
      });
      if (action.result.result) {
        next = addTimeline(next, {
          at: action.at ?? 0,
          kind: "state",
          type: "ModelResult",
          text: action.result.result,
          runId: action.runId,
        });
      }
      if (action.result.note) {
        next = addTimeline(next, {
          at: action.at ?? 0,
          kind: "state",
          type: "StepNote",
          text: action.result.note,
          runId: action.runId,
        });
      }
      return finalize(next);
    }

    case "runs/stepFailed": {
      return finalize(
        addTimeline({ ...state }, {
          at: action.at ?? 0,
          kind: "error",
          type: "StepFailed",
          text: action.error,
          runId: action.runId || undefined,
        }),
      );
    }

    case "runs/reviewSucceeded": {
      let next: LevoState = { ...state };
      const prev = ensureRun(next.runs, action.runId);
      let updated: RunRecord;
      if (action.kind === "renew") {
        // The old token/content must never be reused: clear it and wait for a
        // fresh run fetch that carries the renewed review content.
        updated = {
          ...prev,
          state: stateAfterStep(prev.state, action.result),
          review: undefined,
          reviewClock: undefined,
          reviewPhase: "renewing",
          reviewMessage: undefined,
          needsReviewFetch: true,
        };
      } else {
        updated = {
          ...prev,
          state: stateAfterStep(prev.state, action.result),
          review: undefined,
          reviewClock: undefined,
          reviewPhase: action.kind === "approve" ? "approved" : "denied",
          reviewMessage: action.kind === "approve" ? "Review approved" : "Review denied",
          needsReviewFetch: false,
        };
      }
      next = { ...next, runs: { ...next.runs, [action.runId]: updated } };
      const label = action.kind === "approve" ? "Review approved" : action.kind === "deny" ? "Review denied" : "Review renewal requested — re-observing current content";
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: `Review${action.kind.charAt(0).toUpperCase()}${action.kind.slice(1)}`,
        text: label,
        runId: action.runId,
      });
      return finalize(next);
    }

    case "runs/reviewFailed": {
      let next: LevoState = { ...state };
      const prev = ensureRun(next.runs, action.runId);
      let phase = prev.reviewPhase ?? "pending";
      if (/expired/i.test(action.error)) {
        phase = "expired";
      } else if (/drift|stale|changed|mismatch/i.test(action.error)) {
        // Stale (drift): the run moved on since the approval was granted.
        phase = "stale";
      }
      const updated: RunRecord = {
        ...prev,
        reviewPhase: phase,
        reviewMessage: action.error,
      };
      if (action.result) {
        updated.state = stateAfterStep(prev.state, {
          outcomes: action.result.outcomes ?? [],
          done: action.result.done ?? false,
          paused: action.result.paused ?? false,
          paused_for_review: action.result.paused_for_review ?? false,
          note: action.result.note,
        });
      }
      next = { ...next, runs: { ...next.runs, [action.runId]: updated } };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "error",
        type: "ReviewRejected",
        text: action.error,
        runId: action.runId,
      });
      return finalize(next);
    }

    case "runs/resumeSucceeded": {
      let next: LevoState = { ...state };
      const prev = ensureRun(next.runs, action.runId);
      next = {
        ...next,
        runs: {
          ...next.runs,
          [action.runId]: {
            ...prev,
            state: prev.state === "Ended" || prev.state === "Cancelled" ? prev.state : "Running",
            budget: prev.budget ? { ...prev.budget, exceeded_limit: false } : undefined,
          },
        },
      };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: "RunResumed",
        text: action.status || "Run resumed",
        runId: action.runId,
      });
      return finalize(next);
    }

    case "runs/commandSucceeded": {
      let next: LevoState = { ...state };
      if (action.command === "cancel") {
        const prev = ensureRun(next.runs, action.runId);
        next = {
          ...next,
          runs: {
            ...next.runs,
            [action.runId]: {
              ...prev,
              state: "Cancelled",
              review: undefined,
              reviewClock: undefined,
              reviewPhase: "none",
              needsReviewFetch: false,
            },
          },
        };
      }
      const text =
        action.command === "handoff"
          ? "Handed off to the user"
          : action.command === "cancel"
            ? "Run cancelled"
            : "Steered";
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: action.command,
        text: `${text} — ${action.status}`,
        runId: action.runId,
      });
      return finalize(next);
    }

    case "runs/commandFailed": {
      return finalize(
        addTimeline({ ...state }, {
          at: action.at ?? 0,
          kind: "error",
          type: "CommandFailed",
          text: `${action.command}: ${action.error}`,
          runId: action.runId || undefined,
        }),
      );
    }

    case "events/received": {
      let next = state;
      for (const evt of action.events) {
        next = applyEvent(next, evt);
      }
      return next;
    }

    case "clock/tick": {
      let next: LevoState = { ...state, nowMs: action.nowMs };
      for (const [runId, run] of Object.entries(next.runs)) {
        if (!run.review || run.reviewPhase !== "pending" || !run.reviewClock) continue;
        const remaining = reviewRemainingMs(
          {
            expiresAt: run.review.expires_at,
            serverNow: run.reviewClock.serverNow,
            receivedAt: run.reviewClock.receivedAt,
          },
          action.nowMs,
        );
        if (remaining <= 0) {
          next = {
            ...next,
            runs: {
              ...next.runs,
              [runId]: {
                ...run,
                reviewPhase: "expired",
                reviewMessage: "Review window expired — nothing was approved",
              },
            },
          };
          next = addTimeline(next, {
            at: run.review.expires_at,
            kind: "event",
            type: "ApprovalExpired",
            text: "ApprovalExpired — review window closed before a decision",
            runId,
          });
        }
      }
      return finalize(next);
    }

    case "tasks/fetched": {
      return finalize({ ...state, tasks: action.tasks, tasksError: undefined });
    }

    case "model/fetched": {
      return { ...state, model: action.model, modelError: undefined };
    }

    case "model/failed": {
      return { ...state, modelError: action.error };
    }

    case "permissions/fetched": {
      return { ...state, permissions: { ...action.permissions }, permissionsError: undefined };
    }

    case "permissions/failed": {
      return { ...state, permissionsError: action.error };
    }

    case "permission/requested": {
      return {
        ...state,
        permissions: { ...state.permissions, [action.permission]: action.state },
        permissionRequests: { ...state.permissionRequests, [action.permission]: action.state },
      };
    }

    case "permission/requestFailed": {
      return { ...state, permissionRequests: { ...state.permissionRequests, [action.permission]: action.error } };
    }

    case "tasks/failed": {
      return { ...state, tasksError: action.error };
    }

    case "tasks/activateSucceeded": {
      let next: LevoState = { ...state, tasksError: undefined };
      const tasks = next.tasks.map((t) =>
        t.id === action.taskId ? { ...t, state: action.state } : t,
      );
      next = { ...next, tasks };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: "TaskActivated",
        text: `Task ${action.taskId} is now ${action.state}`,
      });
      return finalize(next);
    }

    case "tasks/activateFailed": {
      return {
        ...state,
        tasksError: action.error,
        timeline: [
          ...state.timeline,
          {
            id: state.nextId,
            at: action.at ?? 0,
            kind: "error" as TimelineKind,
            type: "TaskActivateFailed",
            text: action.error,
          },
        ],
        nextId: state.nextId + 1,
      };
    }

    case "memory/fetched": {
      return { ...state, memory: action.entries, memoryError: undefined };
    }

    case "memory/failed": {
      return { ...state, memoryError: action.error };
    }

    case "memory/saved": {
      const entry = action.entry;
      const idx = state.memory.findIndex(
        (m) => m.key === entry.key && m.scope === entry.scope && (m.task_id ?? "") === (entry.task_id ?? ""),
      );
      const memory = idx >= 0 ? state.memory.map((m, i) => (i === idx ? entry : m)) : [...state.memory, entry];
      return finalize(
        addTimeline({ ...state, memory, memoryError: undefined }, {
          at: action.at ?? 0,
          kind: "command",
          type: "MemorySaved",
          text: `Memory saved: ${entry.key} (${entry.scope})`,
        }),
      );
    }

    case "memory/deleted": {
      const memory = state.memory.filter(
        (m) =>
          !(
            m.key === action.key &&
            m.scope === action.scope &&
            (m.task_id ?? "") === (action.task_id ?? "")
          ),
      );
      return finalize(
        addTimeline({ ...state, memory, memoryError: undefined }, {
          at: action.at ?? 0,
          kind: "command",
          type: "MemoryDeleted",
          text: `Memory deleted: ${action.key} (${action.scope})`,
        }),
      );
    }

    case "consents/fetched": {
      return { ...state, consents: action.consents, consentsError: undefined };
    }

    case "consents/failed": {
      return { ...state, consentsError: action.error };
    }

    case "consents/granted": {
      const entry: ConsentEntry = {
        task_id: action.task_id,
        provider_id: action.provider_id,
        scopes: action.scopes,
        granted_at: action.at ?? 0,
      };
      let next: LevoState = {
        ...state,
        consents: upsertConsent(state.consents, entry),
        consentsError: undefined,
        consentRequests: state.consentRequests.filter(
          (r) => !(r.task_id === action.task_id && r.provider_id === action.provider_id),
        ),
      };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: "ConsentGranted",
        text: `Consent granted — ${action.provider_id} · ${action.scopes.join(", ") || "no scopes"}`,
      });
      return finalize(next);
    }

    case "consents/revoked": {
      let next: LevoState = {
        ...state,
        consents: state.consents.filter(
          (c) => !(c.task_id === action.task_id && c.provider_id === action.provider_id),
        ),
        consentsError: undefined,
      };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: "ConsentRevoked",
        text: `Consent revoked — ${action.provider_id} · task ${action.task_id}`,
      });
      return finalize(next);
    }

    case "consentRequest/denied": {
      let next: LevoState = {
        ...state,
        consentRequests: state.consentRequests.filter(
          (r) => !(r.task_id === action.task_id && r.provider_id === action.provider_id),
        ),
      };
      next = addTimeline(next, {
        at: action.at ?? 0,
        kind: "command",
        type: "ConsentDenied",
        text: `Consent denied — ${action.provider_id} · task ${action.task_id}`,
      });
      return finalize(next);
    }

    case "consentRequest/dismissed": {
      return {
        ...state,
        consentRequests: state.consentRequests.filter(
          (r) => !(r.task_id === action.task_id && r.provider_id === action.provider_id),
        ),
      };
    }

    default:
      return state;
  }
}
