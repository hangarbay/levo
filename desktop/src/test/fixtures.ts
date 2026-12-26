import type { ReviewView, RunBudget, RunView } from "../api";
import { createInitialState, storeReducer } from "../store";
import type { LevoState, StoreAction } from "../store";

export const SERVER_NOW = 1_700_000_000;
export const RECEIVED_AT = 5_000_000; // client ms clock when the run was fetched
export const RUN_ID = "run-1";

export function makeBudget(overrides: Partial<RunBudget> = {}): RunBudget {
  return {
    steps: 3,
    max_steps: 20,
    retries: 0,
    max_retries: 2,
    cost_milli: 5,
    cost_limit_milli: 1000,
    elapsed_seconds: 45,
    wall_clock_seconds: 600,
    exceeded_limit: "",
    ...overrides,
  };
}

export const FULL_BODY = [
  "Hi Alice,",
  "Please find the invoice attached and confirm the total by Friday.",
  "Thanks, Levo",
].join("\n");

export const FULL_CONTENT =
  "To: alice@example.com, bob@example.com\n" +
  "Subject: Invoice 4820 — Q4 reconciliation\n" +
  "Attachments: invoice-4820.pdf, receipts.zip\n\n" +
  FULL_BODY +
  "\n\nPrepared from the Numbers sheet Q4 with three line items: 1200.00, 2400.00, 1220.00.";

export function makeReview(overrides: Partial<ReviewView> = {}): ReviewView {
  return {
    action_id: "act-1",
    kind: "Send",
    class: "Email",
    app: "Numbers",
    element_id: "btn-send",
    arguments: {
      to: "alice@example.com, bob@example.com",
      subject: "Invoice 4820 — Q4 reconciliation",
      attachments: "invoice-4820.pdf, receipts.zip",
      body: FULL_BODY,
      cc: "carol@example.com",
    },
    content: FULL_CONTENT,
    expires_at: SERVER_NOW + 30,
    ...overrides,
  };
}

export function makeRun(overrides: Partial<RunView> = {}): RunView {
  return {
    run_id: RUN_ID,
    state: "AwaitingReview",
    now: SERVER_NOW,
    budget: makeBudget(),
    review: makeReview(),
    ...overrides,
  };
}

export function applyActions(
  actions: StoreAction[],
  initial: LevoState = createInitialState(),
): LevoState {
  return actions.reduce(storeReducer, initial);
}

/** State with a pending review fetched at RECEIVED_AT and clock at RECEIVED_AT + 5s. */
export function pendingReviewState(run: RunView = makeRun()): LevoState {
  return applyActions([
    { type: "runs/fetched", run, receivedAt: RECEIVED_AT },
    { type: "clock/tick", nowMs: RECEIVED_AT + 5_000 },
  ]);
}

export function deferred<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (err: unknown) => void } {
  let resolve!: (value: T) => void;
  let reject!: (err: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}
