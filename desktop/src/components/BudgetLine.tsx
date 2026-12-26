import { useMemo, useState } from "react";
import type { Dispatch, FormEvent } from "react";
import { ApiError, errorMessage } from "../api";
import type { RunBudget } from "../api";
import type { StoreAction } from "../store";

export interface BudgetLineClient {
  resume(runId: string, maxSteps?: number): Promise<{ status: string }>;
}

export interface BudgetLineProps {
  runId: string;
  budget?: RunBudget;
  client: BudgetLineClient;
  dispatch: Dispatch<StoreAction>;
}

/**
 * Names the exceeded limit in human terms: steps, time, or cost.
 * Returns null when no limit is exceeded.
 */
export function exceededLimitLabel(budget?: RunBudget): string | null {
  if (!budget) return null;
  const raw = budget.exceeded_limit;
  if (raw === undefined || raw === null || raw === false || raw === "") return null;
  if (typeof raw === "string") {
    const lower = raw.toLowerCase();
    if (lower.includes("step")) return "steps";
    if (lower.includes("time") || lower.includes("wall") || lower.includes("clock")) return "time";
    if (lower.includes("cost") || lower.includes("milli")) return "cost";
    return raw;
  }
  // true / boolean: infer from usage counters.
  if (budget.steps >= budget.max_steps) return "steps";
  if (budget.elapsed_seconds >= budget.wall_clock_seconds) return "time";
  if (budget.cost_milli >= budget.cost_limit_milli) return "cost";
  return "budget";
}

export function formatBudget(budget: RunBudget): string {
  return `steps ${budget.steps}/${budget.max_steps} · time ${budget.elapsed_seconds}s/${budget.wall_clock_seconds}s · cost ${budget.cost_milli}/${budget.cost_limit_milli}m`;
}

export function BudgetLine({ runId, budget, client, dispatch }: BudgetLineProps) {
  const exceeded = exceededLimitLabel(budget);
  const defaultMaxSteps = useMemo(() => {
    if (!budget) return 20;
    return Math.max(budget.max_steps, budget.steps) + 10;
  }, [budget]);
  const [maxSteps, setMaxSteps] = useState<string>(String(defaultMaxSteps));
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState<string | undefined>(undefined);

  if (!budget) {
    return (
      <div className="budget-line budget-line-empty" data-testid="budget-line">
        <span className="muted">No budget reported for this run yet.</span>
      </div>
    );
  }

  const onResume = async (event?: FormEvent) => {
    event?.preventDefault();
    if (busy) return;
    const parsed = Number.parseInt(maxSteps, 10);
    if (!Number.isFinite(parsed) || parsed <= 0) {
      setLocalError("Enter a positive max-steps budget to resume.");
      return;
    }
    setBusy(true);
    setLocalError(undefined);
    try {
      const res = await client.resume(runId, parsed);
      dispatch({ type: "runs/resumeSucceeded", runId, status: res?.status ?? "resumed" });
    } catch (err) {
      // Surfaces ErrAdjustmentRequired and similar 409s verbatim.
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "runs/commandFailed", runId, command: "resume", error: message });
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="budget-line" data-testid="budget-line">
      <div className="budget-readout" data-testid="budget-readout">
        {formatBudget(budget)}
      </div>
      {budget.retries > 0 && (
        <span className="budget-retries">
          retries {budget.retries}/{budget.max_retries}
        </span>
      )}
      {exceeded && (
        <div className="budget-exceeded" data-testid="budget-exceeded">
          <p className="budget-exceeded-text" role="status">
            Limit exceeded: <strong>{exceeded}</strong>. The run is paused until the budget is adjusted.
          </p>
          <form className="budget-resume-form" noValidate onSubmit={(e) => void onResume(e)}>
            <label className="budget-resume-label" htmlFor="budget-max-steps">
              Max steps
            </label>
            <input
              id="budget-max-steps"
              className="input budget-input"
              data-testid="budget-max-steps"
              type="number"
              min={1}
              step={1}
              value={maxSteps}
              onChange={(e) => setMaxSteps(e.target.value)}
              disabled={busy}
            />
            <button
              type="submit"
              className="btn primary"
              data-testid="budget-resume"
              disabled={busy}
            >
              Resume
            </button>
          </form>
          {localError && (
            <p className="inline-error" role="alert" data-testid="budget-error">
              {localError}
            </p>
          )}
        </div>
      )}
    </div>
  );
}
