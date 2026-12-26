import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "./api";
import { BudgetLine, exceededLimitLabel } from "./components/BudgetLine";
import type { BudgetLineClient } from "./components/BudgetLine";
import { RUN_ID, makeBudget } from "./test/fixtures";

function makeClient(overrides: Partial<BudgetLineClient> = {}): BudgetLineClient {
  return {
    resume: vi.fn(async () => ({ status: "resumed" })),
    ...overrides,
  };
}

describe("BudgetLine", () => {
  it("shows the budget line naming steps, time, and cost", () => {
    render(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget()}
        client={makeClient()}
        dispatch={vi.fn()}
      />,
    );
    const readout = screen.getByTestId("budget-readout");
    expect(readout.textContent).toBe("steps 3/20 · time 45s/600s · cost 5/1000m");
    expect(readout).toHaveTextContent(/steps/);
    expect(readout).toHaveTextContent(/time/);
    expect(readout).toHaveTextContent(/cost/);
    // No exceeded limit => no Resume affordance.
    expect(screen.queryByTestId("budget-exceeded")).not.toBeInTheDocument();
    expect(screen.queryByTestId("budget-resume")).not.toBeInTheDocument();
  });

  it("updates when the budget prop changes", () => {
    const { rerender } = render(
      <BudgetLine runId={RUN_ID} budget={makeBudget()} client={makeClient()} dispatch={vi.fn()} />,
    );
    rerender(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ steps: 9, elapsed_seconds: 300, cost_milli: 420 })}
        client={makeClient()}
        dispatch={vi.fn()}
      />,
    );
    expect(screen.getByTestId("budget-readout").textContent).toBe(
      "steps 9/20 · time 300s/600s · cost 420/1000m",
    );
  });

  it("shows which limit was exceeded and offers Resume with an editable max-steps adjustment", async () => {
    const user = userEvent.setup();
    const resume = vi.fn(async () => ({ status: "resumed" }));
    const dispatch = vi.fn();
    render(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ steps: 20, max_steps: 20, exceeded_limit: "max_steps" })}
        client={{ resume }}
        dispatch={dispatch}
      />,
    );

    const exceeded = screen.getByTestId("budget-exceeded");
    expect(exceeded).toHaveTextContent("Limit exceeded: steps");

    const input = screen.getByTestId("budget-max-steps") as HTMLInputElement;
    expect(input.value).toBe("30");
    await user.clear(input);
    await user.type(input, "45");
    expect(input.value).toBe("45");

    await user.click(screen.getByTestId("budget-resume"));
    await waitFor(() => expect(resume).toHaveBeenCalledWith(RUN_ID, 45));
    await waitFor(() =>
      expect(dispatch).toHaveBeenCalledWith({
        type: "runs/resumeSucceeded",
        runId: RUN_ID,
        status: "resumed",
      }),
    );
  });

  it("surfaces the ErrAdjustmentRequired 409 error text from resume", async () => {
    const user = userEvent.setup();
    const message = "run-control: ErrAdjustmentRequired: adjustment does not cover the exceeded limit";
    const resume = vi.fn(async () => {
      throw new ApiError(409, message, { error: message });
    });
    const dispatch = vi.fn();
    render(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ steps: 20, max_steps: 20, exceeded_limit: "max_steps" })}
        client={{ resume }}
        dispatch={dispatch}
      />,
    );

    await user.click(screen.getByTestId("budget-resume"));
    expect(await screen.findByTestId("budget-error")).toHaveTextContent(message);
    expect(dispatch).toHaveBeenCalledWith({
      type: "runs/commandFailed",
      runId: RUN_ID,
      command: "resume",
      error: message,
    });
    expect(dispatch).not.toHaveBeenCalledWith(expect.objectContaining({ type: "runs/resumeSucceeded" }));
  });

  it("rejects a non-positive max-steps adjustment without calling the API", async () => {
    const user = userEvent.setup();
    const resume = vi.fn(async () => ({ status: "resumed" }));
    render(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ steps: 20, max_steps: 20, exceeded_limit: "max_steps" })}
        client={{ resume }}
        dispatch={vi.fn()}
      />,
    );
    const input = screen.getByTestId("budget-max-steps");
    await user.clear(input);
    await user.type(input, "0");
    await user.click(screen.getByTestId("budget-resume"));
    expect(await screen.findByTestId("budget-error")).toHaveTextContent(
      "Enter a positive max-steps budget to resume.",
    );
    expect(resume).not.toHaveBeenCalled();
  });

  it("names time and cost limits when those are exceeded", () => {
    expect(exceededLimitLabel(makeBudget({ exceeded_limit: "wall_clock_seconds" }))).toBe("time");
    const { rerender } = render(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ elapsed_seconds: 600, wall_clock_seconds: 600, exceeded_limit: "wall_clock_seconds" })}
        client={makeClient()}
        dispatch={vi.fn()}
      />,
    );
    expect(screen.getByTestId("budget-exceeded")).toHaveTextContent("Limit exceeded: time");

    rerender(
      <BudgetLine
        runId={RUN_ID}
        budget={makeBudget({ cost_milli: 1000, cost_limit_milli: 1000, exceeded_limit: "cost_milli" })}
        client={makeClient()}
        dispatch={vi.fn()}
      />,
    );
    expect(screen.getByTestId("budget-exceeded")).toHaveTextContent("Limit exceeded: cost");
  });

  it("handles a missing budget gracefully", () => {
    render(<BudgetLine runId={RUN_ID} budget={undefined} client={makeClient()} dispatch={vi.fn()} />);
    expect(screen.getByTestId("budget-line")).toHaveTextContent("No budget reported");
    expect(screen.queryByTestId("budget-resume")).not.toBeInTheDocument();
  });
});
