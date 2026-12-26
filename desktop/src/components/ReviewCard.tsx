import { useCallback, useState } from "react";
import type { Dispatch, KeyboardEvent } from "react";
import { ApiError, errorMessage } from "../api";
import type { ReviewKind, ReviewView, RunState, RunView, StepResult } from "../api";
import { reviewRemainingMs, runBadgeLabel } from "../store";
import type { ReviewPhase, ReviewState, RunRecord, StoreAction } from "../store";

export interface ReviewCardClient {
  review(runId: string, kind: ReviewKind): Promise<StepResult>;
  getRun(runId: string): Promise<RunView>;
  handoff(runId: string): Promise<{ status: string }>;
  cancel(runId: string): Promise<{ status: string }>;
}

export interface ReviewCardProps {
  client: ReviewCardClient;
  run: RunRecord | null;
  reviewState: ReviewState;
  dispatch: Dispatch<StoreAction>;
  /** Client ms clock (App ticks it; tests pass it explicitly). */
  nowMs: number;
}

const KNOWN_ARG_KEYS = new Set(["to", "recipients", "subject", "attachments", "body", "text"]);

/** Formats a countdown from milliseconds as m:ss (never negative). */
export function formatCountdown(ms: number): string {
  const totalSeconds = Math.max(0, Math.ceil(ms / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${seconds.toString().padStart(2, "0")}`;
}

function joined(args: Record<string, string>, keys: string[]): string {
  return keys
    .map((k) => args[k])
    .filter((v): v is string => typeof v === "string" && v !== "")
    .join("\n");
}

function ActionHeader({
  review,
  phase,
  rawState,
}: {
  review: ReviewView | undefined;
  phase: ReviewPhase;
  rawState?: RunState;
}) {
  const badge = runBadgeLabel(phase, rawState);
  return (
    <div className="review-head" data-testid="review-head">
      <div>
        <div className="eyebrow">Review required</div>
        <h2 id="review-title" className="review-title">
          {review ? `${review.kind || "Action"} — ${review.app || "Unknown app"}` : "Review"}
        </h2>
      </div>
      <span className={`badge badge-${phase}`} data-testid="review-badge">
        {badge}
      </span>
    </div>
  );
}

/**
 * Renders the pending review with the COMPLETE proposed content.
 *
 * Keyboard / screen-reader order (documented via aria-describedby):
 * header → recipients → subject → attachments → body → buttons.
 * Enter approves, Escape denies.
 */
export function ReviewCard({ client, run, reviewState, dispatch, nowMs }: ReviewCardProps) {
  const [busy, setBusy] = useState<string | null>(null);
  const [localError, setLocalError] = useState<string | undefined>(undefined);

  const runId = reviewState.runId ?? run?.runId ?? "";
  const review = reviewState.review ?? run?.review;
  const remainingMs = reviewRemainingMs(reviewState, nowMs);
  const hasClock =
    reviewState.expiresAt !== undefined &&
    reviewState.serverNow !== undefined &&
    reviewState.receivedAt !== undefined;
  // Defensive: even if a clock tick has not reached the store yet, a review
  // whose countdown has run out renders as expired, never as pending/approved.
  // A pending review that is still being fetched (no clock yet) stays pending.
  const phase: ReviewPhase =
    reviewState.phase === "pending" && hasClock && remainingMs <= 0 ? "expired" : reviewState.phase;

  const actionable = phase === "pending";
  const canRenew = phase === "pending" || phase === "expired" || phase === "stale";
  const canDeny = phase === "pending" || phase === "expired" || phase === "stale";
  const snapshot: ReviewState = {
    ...reviewState,
    phase,
    review,
    runId: runId || reviewState.runId,
    expiresAt: review?.expires_at ?? reviewState.expiresAt,
    serverNow: reviewState.serverNow ?? run?.reviewClock?.serverNow ?? run?.now,
    receivedAt: reviewState.receivedAt ?? run?.reviewClock?.receivedAt ?? run?.receivedAt,
  };
  const liveRemaining = hasClock ? reviewRemainingMs(snapshot, nowMs) : 0;

  const submitReview = useCallback(
    async (kind: ReviewKind) => {
      if (!runId || busy) return;
      if (kind === "approve" && !actionable) return;
      if (kind === "deny" && !canDeny) return;
      if (kind === "renew" && !canRenew) return;
      setBusy(kind);
      setLocalError(undefined);
      try {
        const result = await client.review(runId, kind);
        dispatch({ type: "runs/reviewSucceeded", runId, kind, result });
        if (kind === "renew") {
          // Renew MUST re-observe: fetch the run again so the card presents
          // the new exact content for fresh approval, never the old token.
          try {
            const fresh = await client.getRun(runId);
            dispatch({ type: "runs/fetched", run: fresh, receivedAt: Date.now() });
          } catch (err) {
            dispatch({ type: "runs/stepFailed", runId, error: errorMessage(err) });
          }
        }
      } catch (err) {
        const message = errorMessage(err);
        const body = err instanceof ApiError ? (err.body as Partial<StepResult>) : undefined;
        setLocalError(message);
        dispatch({ type: "runs/reviewFailed", runId, kind, error: message, result: body });
      } finally {
        setBusy(null);
      }
    },
    [actionable, busy, canDeny, canRenew, client, dispatch, runId],
  );

  const runCommand = useCallback(
    async (command: "handoff" | "cancel") => {
      if (!runId || busy) return;
      setBusy(command);
      setLocalError(undefined);
      try {
        const res =
          command === "handoff" ? await client.handoff(runId) : await client.cancel(runId);
        dispatch({ type: "runs/commandSucceeded", runId, command, status: res?.status ?? command });
      } catch (err) {
        const message = errorMessage(err);
        setLocalError(message);
        dispatch({ type: "runs/commandFailed", runId, command, error: message });
      } finally {
        setBusy(null);
      }
    },
    [busy, client, dispatch, runId],
  );

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      if (canDeny) void submitReview("deny");
      return;
    }
    if (event.key === "Enter") {
      const target = event.target as HTMLElement | null;
      const tag = target?.tagName?.toUpperCase();
      // Let native buttons/inputs handle their own Enter activation so a
      // focused Renew/Stop button never doubles as Approve.
      if (
        tag === "BUTTON" ||
        tag === "A" ||
        tag === "INPUT" ||
        tag === "TEXTAREA" ||
        tag === "SELECT" ||
        target?.isContentEditable
      ) {
        return;
      }
      event.preventDefault();
      if (actionable) void submitReview("approve");
    }
  };

  const args: Record<string, string> = review?.arguments ?? {};
  const recipients = joined(args, ["to", "recipients"]);
  const subject = joined(args, ["subject"]);
  const attachments = joined(args, ["attachments"]);
  const body = joined(args, ["body", "text"]);
  const remainingArgs = Object.entries(args).filter(([key]) => !KNOWN_ARG_KEYS.has(key));

  const badgeForHeader = runBadgeLabel(phase, run?.state);

  // Nothing to render yet.
  if (!review && phase === "none") {
    return (
      <div className="review-card review-card-empty" data-testid="review-card">
        <ActionHeader review={undefined} phase="none" rawState={run?.state} />
        <p className="muted">No pending review.</p>
      </div>
    );
  }

  // Review already decided / renewing: no content card, just the outcome.
  if (!review) {
    return (
      <div className={`review-card review-card-${phase}`} data-testid="review-card">
        <ActionHeader review={undefined} phase={phase} rawState={run?.state} />
        <p className={`review-status review-status-${phase}`} role="status" aria-live="polite" data-testid="review-status">
          {phase === "approved" && "Review approved. The action may proceed."}
          {phase === "denied" && "Review denied. The action was not run."}
          {phase === "renewing" &&
            "Paused — refreshing review. Waiting for the current content for fresh approval."}
          {phase === "pending" &&
            "Paused — review. Loading the current review content for fresh approval."}
          {phase === "expired" &&
            "Paused — review expired. The review window closed; nothing was approved."}
          {phase === "stale" &&
            `Paused — review stale. ${reviewState.message ?? "The target drifted; renew to re-observe."}`}
        </p>
      </div>
    );
  }

  const isExpired = phase === "expired";
  const isStale = phase === "stale";
  const isPending = phase === "pending";

  let statusText: string;
  if (isPending && !hasClock) {
    statusText = "Paused — review. Waiting for the review window to open.";
  } else if (isPending) {
    statusText = `Waiting for your decision — expires in ${formatCountdown(liveRemaining)}`;
  } else if (isExpired) {
    statusText = "Paused — review expired. The review window closed; nothing was approved.";
  } else if (isStale) {
    statusText = `Paused — review stale. ${reviewState.message ?? "The target drifted since approval; renew to re-observe the current content."}`;
  } else {
    statusText = `${badgeForHeader}.`;
  }

  return (
    <article
      className={`review-card phase-${phase}`}
      data-testid="review-card"
      aria-labelledby="review-title"
      aria-describedby="review-keyboard-help"
      onKeyDown={onKeyDown}
    >
      <div
        className="review-header-block"
        tabIndex={0}
        role="group"
        aria-label="Review header"
        data-testid="review-header"
      >
        <ActionHeader review={review} phase={phase} rawState={run?.state} />
        <div className="review-meta">
          <span className="meta-chip">action {review.action_id}</span>
          <span className="meta-chip">class {review.class}</span>
          <span className="meta-chip">app {review.app}</span>
          {review.element_id && <span className="meta-chip">element {review.element_id}</span>}
        </div>
        <p id="review-keyboard-help" className="sr-only">
          Review keyboard order: header, recipients, subject, attachments, body, then buttons.
          Screen reader order matches. Press Enter to approve and Escape to deny.
        </p>
      </div>

      <p
        className={`review-status review-status-${phase}`}
        role="status"
        aria-live="polite"
        data-testid="review-status"
      >
        {statusText}
        {isPending && hasClock && (
          <>
            {" "}
            <span className="countdown" data-testid="review-countdown">
              {formatCountdown(liveRemaining)} remaining
            </span>
          </>
        )}
        {(isExpired || isStale) && (
          <>
            {" "}
            <span className="countdown" data-testid="review-countdown">
              0:00 remaining
            </span>
          </>
        )}
      </p>

      <div
        className="review-row"
        tabIndex={0}
        role="group"
        aria-label="Recipients"
        data-testid="review-recipients"
      >
        <span className="review-label">Recipients</span>
        <span className="review-value">{recipients || "none"}</span>
      </div>

      <div
        className="review-row"
        tabIndex={0}
        role="group"
        aria-label="Subject"
        data-testid="review-subject"
      >
        <span className="review-label">Subject</span>
        <span className="review-value">{subject || "none"}</span>
      </div>

      <div
        className="review-row"
        tabIndex={0}
        role="group"
        aria-label="Attachments"
        data-testid="review-attachments"
      >
        <span className="review-label">Attachments</span>
        <span className="review-value">{attachments || "none"}</span>
      </div>

      <div
        className="review-row review-row-body"
        tabIndex={0}
        role="group"
        aria-label="Body"
        data-testid="review-body"
      >
        <span className="review-label">Body</span>
        <div className="review-value review-body-text" data-testid="review-body-text">
          {body || "none"}
        </div>

        {remainingArgs.length > 0 && (
          <div className="review-remaining" data-testid="review-remaining">
            {remainingArgs.map(([key, value]) => (
              <div className="review-row review-row-extra" key={key} data-testid={`review-arg-${key}`}>
                <span className="review-label">{key}</span>
                <span className="review-value">{value}</span>
              </div>
            ))}
          </div>
        )}

        <div className="review-content">
          <span className="review-label">Proposed content</span>
          <pre className="review-content-pre" data-testid="review-content">
            {review.content}
          </pre>
        </div>
      </div>

      <div className="review-actions" role="group" aria-label="Review actions">
        <button
          type="button"
          className="btn primary"
          data-testid="review-approve"
          onClick={() => void submitReview("approve")}
          disabled={!isPending || busy !== null}
          title="Approve (Enter)"
        >
          Approve
        </button>
        <button
          type="button"
          className="btn"
          data-testid="review-renew"
          onClick={() => void submitReview("renew")}
          disabled={!canRenew || busy !== null}
          title="Re-observe the current content and request fresh approval"
        >
          Renew
        </button>
        <button
          type="button"
          className="btn danger"
          data-testid="review-deny"
          onClick={() => void submitReview("deny")}
          disabled={!canDeny || busy !== null}
          title="Deny (Escape)"
        >
          Deny
        </button>
        <button
          type="button"
          className="btn"
          data-testid="review-handoff"
          onClick={() => void runCommand("handoff")}
          disabled={busy !== null}
          title="Take over manually; invalidates unconsumed tokens"
        >
          Hand off
        </button>
        <button
          type="button"
          className="btn danger-ghost"
          data-testid="review-stop"
          onClick={() => void runCommand("cancel")}
          disabled={busy !== null}
          title="Stop: cancel the run"
        >
          Stop
        </button>
      </div>

      {localError && (
        <p className="inline-error" role="alert" data-testid="review-error">
          {localError}
        </p>
      )}
    </article>
  );
}
