import { useReducer } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "./api";
import type { RunView, StepResult } from "./api";
import { ReviewCard } from "./components/ReviewCard";
import type { ReviewCardClient } from "./components/ReviewCard";
import { storeReducer } from "./store";
import type { LevoState } from "./store";
import {
  FULL_BODY,
  FULL_CONTENT,
  RECEIVED_AT,
  RUN_ID,
  SERVER_NOW,
  applyActions,
  deferred,
  makeReview,
  makeRun,
  pendingReviewState,
} from "./test/fixtures";

function Harness({
  client,
  initial,
  nowMsOverride,
}: {
  client: ReviewCardClient;
  initial: LevoState;
  nowMsOverride?: number;
}) {
  const [state, dispatch] = useReducer(storeReducer, initial);
  const run = state.activeRunId ? state.runs[state.activeRunId] ?? null : null;
  return (
    <ReviewCard
      client={client}
      run={run}
      reviewState={state.reviewState}
      dispatch={dispatch}
      nowMs={nowMsOverride ?? state.nowMs}
    />
  );
}

const OK_STEP: StepResult = {
  outcomes: [],
  done: false,
  paused: false,
  paused_for_review: false,
  note: "ok",
};

function makeClient(overrides: Partial<ReviewCardClient> = {}): ReviewCardClient {
  return {
    review: vi.fn(async () => OK_STEP),
    getRun: vi.fn(async () => makeRun()),
    handoff: vi.fn(async () => ({ status: "handed off" })),
    cancel: vi.fn(async () => ({ status: "cancelled" })),
    ...overrides,
  };
}

describe("ReviewCard: complete content", () => {
  it("renders the full Send action: both recipients, subject, attachment, all three body lines, remaining args, and the full content pre", () => {
    render(<Harness client={makeClient()} initial={pendingReviewState()} />);

    // Pending badge never reads Running.
    const badge = screen.getByTestId("review-badge");
    expect(badge).toHaveTextContent("Paused — review");
    expect(badge).not.toHaveTextContent("Running");

    // Recipients: both shown completely.
    const recipients = screen.getByTestId("review-recipients");
    expect(recipients).toHaveTextContent("alice@example.com");
    expect(recipients).toHaveTextContent("bob@example.com");

    // Subject shown completely.
    expect(screen.getByTestId("review-subject")).toHaveTextContent(
      "Invoice 4820 — Q4 reconciliation",
    );

    // Every attachment shown.
    const attachments = screen.getByTestId("review-attachments");
    expect(attachments).toHaveTextContent("invoice-4820.pdf");
    expect(attachments).toHaveTextContent("receipts.zip");

    // Full three-line body, not collapsed or shortened.
    const body = screen.getByTestId("review-body-text");
    const lines = FULL_BODY.split("\n");
    expect(lines).toHaveLength(3);
    expect(body.textContent).toBe(FULL_BODY);
    for (const line of lines) {
      expect(body.textContent).toContain(line);
    }

    // Remaining (non-well-known) arguments stay visible too.
    expect(screen.getByTestId("review-arg-cc")).toHaveTextContent("carol@example.com");

    // Full content <pre> equals the complete proposed content, byte for byte.
    const content = screen.getByTestId("review-content");
    expect(content.tagName).toBe("PRE");
    expect(content.textContent).toBe(FULL_CONTENT);
    expect(content.textContent?.length).toBeGreaterThan(120);

    // No truncation or ellipsis markers anywhere in the card.
    const card = screen.getByTestId("review-card");
    expect(card.textContent).not.toContain("…");
    expect(card.textContent).not.toContain("...");
    expect(card.textContent).toContain(FULL_CONTENT);
    expect(screen.getByTestId("review-status")).toHaveTextContent(/expires in 0:25/);
  });

  it("documents the keyboard order in an aria description on the card", () => {
    render(<Harness client={makeClient()} initial={pendingReviewState()} />);
    const card = screen.getByTestId("review-card");
    const descId = card.getAttribute("aria-describedby");
    expect(descId).toBeTruthy();
    const desc = document.getElementById(descId as string);
    expect(desc).not.toBeNull();
    expect(desc?.textContent).toMatch(/header, recipients, subject, attachments, body, then buttons/i);
    expect(desc?.textContent).toMatch(/Enter to approve/i);
    expect(desc?.textContent).toMatch(/Escape to deny/i);
    expect(desc?.textContent).toMatch(/screen reader order matches/i);
    expect(desc).toHaveClass("sr-only");
  });

  it("puts screens in the same order for DOM and screen readers: header, recipients, subject, attachments, body, buttons", () => {
    render(<Harness client={makeClient()} initial={pendingReviewState()} />);
    const card = screen.getByTestId("review-card");
    const order = [
      "review-header",
      "review-recipients",
      "review-subject",
      "review-attachments",
      "review-body",
      "review-approve",
      "review-renew",
      "review-deny",
      "review-handoff",
      "review-stop",
    ];
    const found = Array.from(
      card.querySelectorAll(
        order.map((id) => `[data-testid="${id}"]`).join(", "),
      ),
    ).map((el) => el.getAttribute("data-testid"));
    expect(found).toEqual(order);
  });
});

describe("ReviewCard: keyboard", () => {
  it("tabs through header → recipients → subject → attachments → body → buttons in order", async () => {
    const user = userEvent.setup();
    render(<Harness client={makeClient()} initial={pendingReviewState()} />);

    await user.tab();
    expect(screen.getByTestId("review-header")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-recipients")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-subject")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-attachments")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-body")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-approve")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-renew")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-deny")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-handoff")).toHaveFocus();
    await user.tab();
    expect(screen.getByTestId("review-stop")).toHaveFocus();
  });

  it("Enter approves, clears the review, and shows the approved state", async () => {
    const user = userEvent.setup();
    const client = makeClient();
    render(<Harness client={client} initial={pendingReviewState()} />);

    await user.tab(); // header
    await user.tab(); // recipients
    await user.keyboard("{Enter}");

    await waitFor(() => expect(client.review).toHaveBeenCalledWith(RUN_ID, "approve"));
    expect(await screen.findByText("Review approved. The action may proceed.")).toBeInTheDocument();
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Review approved");
    expect(screen.queryByTestId("review-content")).not.toBeInTheDocument();
    expect(screen.queryByTestId("review-approve")).not.toBeInTheDocument();
  });

  it("Enter on the focused Approve button approves once through the native button click", async () => {
    const user = userEvent.setup();
    const client = makeClient();
    render(<Harness client={client} initial={pendingReviewState()} />);

    screen.getByTestId("review-approve").focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(client.review).toHaveBeenCalledTimes(1));
    expect(client.review).toHaveBeenCalledWith(RUN_ID, "approve");
  });

  it("Escape denies the review", async () => {
    const user = userEvent.setup();
    const client = makeClient();
    render(<Harness client={client} initial={pendingReviewState()} />);

    await user.tab(); // header
    await user.tab(); // recipients
    await user.keyboard("{Escape}");

    await waitFor(() => expect(client.review).toHaveBeenCalledWith(RUN_ID, "deny"));
    expect(await screen.findByText("Review denied. The action was not run.")).toBeInTheDocument();
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Review denied");
  });

  it("Escape on a focused button still denies rather than activating that button", async () => {
    const user = userEvent.setup();
    const client = makeClient();
    render(<Harness client={client} initial={pendingReviewState()} />);

    screen.getByTestId("review-renew").focus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(client.review).toHaveBeenCalledWith(RUN_ID, "deny"));
    expect(client.review).not.toHaveBeenCalledWith(RUN_ID, "renew");
  });
});

describe("ReviewCard: expired, stale, and denied states", () => {
  it("renders the paused expired state when the countdown hits zero and never shows an approved UI", () => {
    const expired = applyActions([
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
      { type: "clock/tick", nowMs: RECEIVED_AT + 30_000 },
    ]);
    render(<Harness client={makeClient()} initial={expired} />);

    const badge = screen.getByTestId("review-badge");
    expect(badge).toHaveTextContent("Paused — review expired");
    expect(badge).not.toHaveTextContent("Running");

    const status = screen.getByTestId("review-status");
    expect(status).toHaveTextContent("Paused — review expired");
    expect(status).toHaveTextContent(/nothing was approved/i);
    expect(screen.getByTestId("review-countdown")).toHaveTextContent("0:00");

    // Approve is disabled; Renew stays available; no approved UI anywhere.
    expect(screen.getByTestId("review-approve")).toBeDisabled();
    expect(screen.getByTestId("review-renew")).toBeEnabled();
    expect(screen.queryByText(/Review approved/)).not.toBeInTheDocument();
    expect(screen.queryByText(/may proceed/)).not.toBeInTheDocument();
    expect(screen.getByTestId("review-card").className).toContain("phase-expired");

    // The proposed content remains visible for inspection, not hidden.
    expect(screen.getByTestId("review-content").textContent).toBe(FULL_CONTENT);
  });

  it("renders expired defensively when the pending countdown has passed even before a clock tick", () => {
    const state = pendingReviewState();
    render(
      <ReviewCard
        client={makeClient()}
        run={state.runs[RUN_ID]}
        reviewState={state.reviewState}
        dispatch={vi.fn()}
        nowMs={RECEIVED_AT + 30_000}
      />,
    );
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Paused — review expired");
    expect(screen.getByTestId("review-approve")).toBeDisabled();
    expect(screen.queryByText(/Review approved/)).not.toBeInTheDocument();
  });

  it("renders the stale (drift) state distinctly after a 409 drift error", async () => {
    const user = userEvent.setup();
    const error = "policy: target drifted since approval";
    const review = vi.fn(async () => {
      throw new ApiError(409, error, { error, paused: true, paused_for_review: true });
    });
    const client = makeClient({ review });
    render(<Harness client={client} initial={pendingReviewState()} />);

    await user.click(screen.getByTestId("review-approve"));
    expect(await screen.findByTestId("review-error")).toHaveTextContent(error);
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Paused — review stale");
    expect(screen.getByTestId("review-status")).toHaveTextContent(error);
    expect(screen.getByTestId("review-approve")).toBeDisabled();
    expect(screen.getByTestId("review-renew")).toBeEnabled();
    expect(screen.getByTestId("review-card").className).toContain("phase-stale");
    // Content stays visible so the user can inspect what was proposed.
    expect(screen.getByTestId("review-content").textContent).toBe(FULL_CONTENT);
  });

  it("stays paused (not expired) while a newly requested review is still being fetched", () => {
    const state = applyActions([
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
      {
        type: "events/received",
        events: [
          {
            type: "ApprovalRequested",
            at: SERVER_NOW,
            payload: { run_id: RUN_ID, action_id: "act-9", target_app: "Numbers", step_id: "step-3" },
          },
        ],
      },
      { type: "clock/tick", nowMs: RECEIVED_AT + 120_000 },
    ]);
    expect(state.reviewState.phase).toBe("pending");
    expect(state.reviewState.review).toBeUndefined();
    render(<Harness client={makeClient()} initial={state} />);
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Paused — review");
    expect(screen.getByTestId("review-badge")).not.toHaveTextContent("expired");
    expect(screen.queryByTestId("review-approve")).not.toBeInTheDocument();
  });

  it("renders the denied state distinctly", () => {
    const denied = applyActions([
      { type: "runs/fetched", run: makeRun(), receivedAt: RECEIVED_AT },
      {
        type: "runs/reviewSucceeded",
        runId: RUN_ID,
        kind: "deny",
        result: { outcomes: [], done: false, paused: true, paused_for_review: false, note: "denied" },
      },
    ]);
    render(<Harness client={makeClient()} initial={denied} />);
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Review denied");
    expect(screen.getByText("Review denied. The action was not run.")).toBeInTheDocument();
    expect(screen.queryByTestId("review-approve")).not.toBeInTheDocument();
  });
});

describe("ReviewCard: actions", () => {
  it("Renew issues a renew command, clears the old content, re-fetches the run, and presents the NEW content", async () => {
    const user = userEvent.setup();
    const freshRun: RunView = makeRun({
      now: SERVER_NOW + 5,
      review: makeReview({
        action_id: "act-2",
        arguments: {
          to: "new@example.com",
          subject: "Fresh subject",
          attachments: "fresh.pdf",
          body: "fresh body",
        },
        content: "Renewed: the current exact content",
        expires_at: SERVER_NOW + 65,
      }),
    });
    const pendingGetRun = deferred<RunView>();
    const reviewMock = vi.fn(async () => ({
      outcomes: [],
      done: false,
      paused: true,
      paused_for_review: true,
      note: "renewed",
    }));
    const getRunMock = vi.fn(() => pendingGetRun.promise);
    const client = makeClient({ review: reviewMock, getRun: getRunMock });

    render(<Harness client={client} initial={pendingReviewState()} />);
    expect(screen.getByTestId("review-content").textContent).toBe(FULL_CONTENT);

    await user.click(screen.getByTestId("review-renew"));
    await waitFor(() => expect(reviewMock).toHaveBeenCalledWith(RUN_ID, "renew"));
    expect(getRunMock).toHaveBeenCalledWith(RUN_ID);

    // While re-fetching, the old content/token is gone and the card is paused.
    await waitFor(() =>
      expect(screen.getByTestId("review-badge")).toHaveTextContent("Paused — refreshing review"),
    );
    expect(screen.queryByTestId("review-content")).not.toBeInTheDocument();
    expect(screen.queryByText(FULL_CONTENT)).not.toBeInTheDocument();

    pendingGetRun.resolve(freshRun);
    expect(await screen.findByText("Renewed: the current exact content")).toBeInTheDocument();
    expect(screen.getByTestId("review-recipients")).toHaveTextContent("new@example.com");
    expect(screen.getByTestId("review-subject")).toHaveTextContent("Fresh subject");
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Paused — review");
    expect(screen.queryByText(FULL_CONTENT)).not.toBeInTheDocument();
  });

  it("Hand off and Stop issue the handoff and cancel commands", async () => {
    const user = userEvent.setup();
    const client = makeClient();
    render(<Harness client={client} initial={pendingReviewState()} />);

    await user.click(screen.getByTestId("review-handoff"));
    await waitFor(() => expect(client.handoff).toHaveBeenCalledWith(RUN_ID));

    await user.click(screen.getByTestId("review-stop"));
    await waitFor(() => expect(client.cancel).toHaveBeenCalledWith(RUN_ID));

    // Stop cancels the run and clears the pending review.
    expect(await screen.findByText("No pending review.")).toBeInTheDocument();
    expect(screen.getByTestId("review-badge")).toHaveTextContent("Cancelled");
  });

  it("shows an inline error if the review command fails for a non-drift reason", async () => {
    const user = userEvent.setup();
    const review = vi.fn(async () => {
      throw new ApiError(409, "run is not awaiting review", { error: "run is not awaiting review" });
    });
    render(<Harness client={makeClient({ review })} initial={pendingReviewState()} />);
    await user.click(screen.getByTestId("review-approve"));
    expect(await screen.findByTestId("review-error")).toHaveTextContent("run is not awaiting review");
  });
});
