import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "./api";
import type { ConsentEntry, LevoEvent } from "./api";
import { ConsentLedger, describeScope } from "./components/ConsentLedger";
import type { ConsentLedgerClient } from "./components/ConsentLedger";
import { createInitialState, storeReducer } from "./store";
import type { ConsentRequest } from "./store";

const CONSENTS: ConsentEntry[] = [
  { task_id: "task-7", provider_id: "openai", scopes: ["RedactedContext"], granted_at: 1_700_000_000 },
  {
    task_id: "task-7",
    provider_id: "anthropic",
    scopes: ["ScreenFrames"],
    granted_at: 1_700_000_010,
  },
  {
    task_id: "task-8",
    provider_id: "openai",
    scopes: ["FileContents", "Transcription"],
    granted_at: 1_700_000_020,
  },
];

function makeClient(overrides: Partial<ConsentLedgerClient> = {}): ConsentLedgerClient {
  return {
    grantConsent: vi.fn(async () => ({ ok: true as const })),
    revokeConsent: vi.fn(async () => ({ ok: true as const })),
    ...overrides,
  };
}

const REQUEST: ConsentRequest = {
  task_id: "task-9",
  provider_id: "openai",
  scopes: ["RedactedContext", "ScreenFrames", "FileContents", "Transcription"],
};

function stateWithConsentRequest(): { requests: ConsentRequest[] } {
  const events: LevoEvent[] = [
    {
      type: "ConsentRequested",
      at: 1_700_000_100,
      payload: {
        run_id: "run-1",
        task_id: "task-9",
        provider_id: "openai",
        scopes: "RedactedContext,ScreenFrames,FileContents,Transcription",
      },
    },
  ];
  const state = storeReducer(createInitialState(), { type: "events/received", events });
  return { requests: state.consentRequests };
}

describe("ConsentLedger: ledger entries and per-task revoke", () => {
  it("lists consents with task, provider, and scopes, with a Revoke button per entry", () => {
    render(<ConsentLedger consents={CONSENTS} requests={[]} client={makeClient()} dispatch={vi.fn()} />);

    const row1 = screen.getByTestId("consent-task-7-openai");
    expect(row1).toHaveTextContent("openai");
    expect(row1).toHaveTextContent("task-7");
    expect(row1).toHaveTextContent("redacted context");

    const row2 = screen.getByTestId("consent-task-7-anthropic");
    expect(row2).toHaveTextContent("anthropic");
    expect(row2).toHaveTextContent("screen frames");

    const row3 = screen.getByTestId("consent-task-8-openai");
    expect(row3).toHaveTextContent("task-8");
    expect(row3).toHaveTextContent("file contents");
    expect(row3).toHaveTextContent("transcription");

    // One Revoke button per ledger entry.
    const revokeButtons = screen.getAllByRole("button", { name: "Revoke" });
    expect(revokeButtons).toHaveLength(3);
  });

  it("revokes only the selected task+provider pair", async () => {
    const user = userEvent.setup();
    const revokeConsent = vi.fn(async () => ({ ok: true as const }));
    const dispatch = vi.fn();
    render(
      <ConsentLedger
        consents={CONSENTS}
        requests={[]}
        client={{ ...makeClient(), revokeConsent }}
        dispatch={dispatch}
      />,
    );

    const row = screen.getByTestId("consent-task-7-openai");
    await user.click(within(row).getByRole("button", { name: "Revoke" }));

    await waitFor(() =>
      expect(revokeConsent).toHaveBeenCalledWith({ task_id: "task-7", provider_id: "openai" }),
    );
    expect(revokeConsent).toHaveBeenCalledTimes(1);
    expect(dispatch).toHaveBeenCalledWith({
      type: "consents/revoked",
      task_id: "task-7",
      provider_id: "openai",
    });
  });

  it("keeps task-8's openai consent separate from task-7's openai consent", async () => {
    const user = userEvent.setup();
    const revokeConsent = vi.fn(async () => ({ ok: true as const }));
    render(
      <ConsentLedger
        consents={CONSENTS}
        requests={[]}
        client={{ ...makeClient(), revokeConsent }}
        dispatch={vi.fn()}
      />,
    );
    const row = screen.getByTestId("consent-task-8-openai");
    await user.click(within(row).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(revokeConsent).toHaveBeenCalledWith({ task_id: "task-8", provider_id: "openai" }),
    );
    expect(revokeConsent).not.toHaveBeenCalledWith({ task_id: "task-7", provider_id: "openai" });
  });

  it("shows an error when revoke fails", async () => {
    const user = userEvent.setup();
    const message = "consent: revoke rejected";
    const revokeConsent = vi.fn(async () => {
      throw new ApiError(409, message, { error: message });
    });
    const dispatch = vi.fn();
    render(
      <ConsentLedger
        consents={CONSENTS}
        requests={[]}
        client={{ ...makeClient(), revokeConsent }}
        dispatch={dispatch}
      />,
    );
    const row = screen.getByTestId("consent-task-7-openai");
    await user.click(within(row).getByRole("button", { name: "Revoke" }));
    expect(await screen.findByTestId("consents-error")).toHaveTextContent(message);
    expect(dispatch).toHaveBeenCalledWith({ type: "consents/failed", error: message });
    expect(dispatch).not.toHaveBeenCalledWith(expect.objectContaining({ type: "consents/revoked" }));
  });
});

describe("ConsentLedger: consent request card", () => {
  it("shows a prominent consent card naming WHAT would leave and TO WHICH provider", () => {
    const { requests } = stateWithConsentRequest();
    render(
      <ConsentLedger consents={[]} requests={requests} client={makeClient()} dispatch={vi.fn()} />,
    );

    const card = screen.getByTestId("consent-request");
    expect(card).toHaveTextContent("Consent requested");
    // Provider and task are named.
    expect(card).toHaveTextContent("openai");
    expect(card).toHaveTextContent("task-9");
    expect(card).toHaveTextContent(/leave this device/i);

    // Every scope is spelled out in human terms, plus its raw name.
    expect(card).toHaveTextContent("redacted context");
    expect(card).toHaveTextContent("RedactedContext");
    expect(card).toHaveTextContent("screen frames");
    expect(card).toHaveTextContent("ScreenFrames");
    expect(card).toHaveTextContent("file contents");
    expect(card).toHaveTextContent("FileContents");
    expect(card).toHaveTextContent("transcription");
    expect(card).toHaveTextContent("Transcription");
    expect(card).toHaveTextContent(/screenshots of your screen/i);
    expect(card).toHaveTextContent(/speech transcription/i);

    expect(within(card).getByRole("button", { name: "Grant" })).toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Deny" })).toBeInTheDocument();
  });

  it("Grant calls grantConsent with the task, provider, and scopes and updates the ledger", async () => {
    const user = userEvent.setup();
    const grantConsent = vi.fn(async () => ({ ok: true as const }));
    const dispatch = vi.fn();
    render(
      <ConsentLedger
        consents={[]}
        requests={[REQUEST]}
        client={{ ...makeClient(), grantConsent }}
        dispatch={dispatch}
      />,
    );

    await user.click(screen.getByTestId("consent-grant"));
    await waitFor(() =>
      expect(grantConsent).toHaveBeenCalledWith({
        task_id: "task-9",
        provider_id: "openai",
        scopes: ["RedactedContext", "ScreenFrames", "FileContents", "Transcription"],
      }),
    );
    await waitFor(() =>
      expect(dispatch).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "consents/granted",
          task_id: "task-9",
          provider_id: "openai",
          scopes: ["RedactedContext", "ScreenFrames", "FileContents", "Transcription"],
        }),
      ),
    );
  });

  it("Deny removes the request through the reducer without granting", async () => {
    const user = userEvent.setup();
    const grantConsent = vi.fn(async () => ({ ok: true as const }));
    const dispatch = vi.fn();
    render(
      <ConsentLedger
        consents={[]}
        requests={[REQUEST]}
        client={{ ...makeClient(), grantConsent }}
        dispatch={dispatch}
      />,
    );

    await user.click(screen.getByTestId("consent-deny"));
    expect(grantConsent).not.toHaveBeenCalled();
    expect(dispatch).toHaveBeenCalledWith({
      type: "consentRequest/denied",
      task_id: "task-9",
      provider_id: "openai",
    });

    // Feeding that action through the store clears the request and adds no consent.
    const state = storeReducer(
      createInitialState({ consentRequests: [REQUEST] }),
      { type: "consentRequest/denied", task_id: "task-9", provider_id: "openai" },
    );
    expect(state.consentRequests).toHaveLength(0);
    expect(state.consents).toHaveLength(0);
  });

  it("describes each consent scope clearly", () => {
    expect(describeScope("RedactedContext").label).toBe("redacted context");
    expect(describeScope("ScreenFrames").label).toBe("screen frames");
    expect(describeScope("FileContents").label).toBe("file contents");
    expect(describeScope("Transcription").label).toBe("transcription");
    expect(describeScope("something_else").label).toBe("something_else");
  });

  it("shows an error when grant fails and kept the request in place", async () => {
    const user = userEvent.setup();
    const message = "consent: grant rejected";
    const grantConsent = vi.fn(async () => {
      throw new ApiError(409, message, { error: message });
    });
    const dispatch = vi.fn();
    render(
      <ConsentLedger
        consents={[]}
        requests={[REQUEST]}
        client={{ ...makeClient(), grantConsent }}
        dispatch={dispatch}
      />,
    );
    await user.click(screen.getByTestId("consent-grant"));
    expect(await screen.findByTestId("consents-error")).toHaveTextContent(message);
    expect(dispatch).not.toHaveBeenCalledWith(expect.objectContaining({ type: "consents/granted" }));
    expect(screen.getByTestId("consent-request")).toBeInTheDocument();
  });

  it("shows an empty ledger state", () => {
    render(<ConsentLedger consents={[]} requests={[]} client={makeClient()} dispatch={vi.fn()} />);
    expect(screen.getByText("No consents granted.")).toBeInTheDocument();
  });
});
