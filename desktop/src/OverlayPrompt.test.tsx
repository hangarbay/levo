import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { OverlayPrompt } from "./components/OverlayPrompt";

function renderPrompt(overrides: Record<string, unknown> = {}) {
  const props = {
    value: "",
    onChange: vi.fn(),
    onSubmit: vi.fn(),
    mode: "run" as const,
    privacyLabel: "Cloud",
    includeScreen: false,
    onIncludeScreen: vi.fn(),
    screenSupported: true,
    statusLabel: "Ready",
    statusTone: "ready" as const,
    onOpenDetails: vi.fn(),
    onOpenSetup: vi.fn(),
    onVoiceDraft: vi.fn(),
    onVoiceFinal: vi.fn(),
    ...overrides,
  };
  render(<OverlayPrompt {...props} />);
  return props;
}

describe("OverlayPrompt", () => {
  it("is the compact composer and submits on Enter", () => {
    const props = renderPrompt({ value: "Is water wet?", mode: "run" });
    expect(screen.getByTestId("overlay-card")).toBeInTheDocument();
    expect(screen.getByTestId("overlay-input")).toHaveValue("Is water wet?");
    expect(screen.getByTestId("overlay-input")).toHaveAttribute("placeholder", "Control computer");
    expect(screen.queryByTestId("command-bar")).not.toBeInTheDocument();
    fireEvent.keyDown(screen.getByTestId("overlay-input"), { key: "Enter" });
    expect(props.onSubmit).toHaveBeenCalledTimes(1);
  });

  it("shows stop for a live run and details behind an explicit control", () => {
    const onStop = vi.fn();
    const onOpenDetails = vi.fn();
    renderPrompt({ onStop, onOpenDetails, statusLabel: "Running", statusTone: "working" });
    expect(screen.getByTestId("overlay-stop")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("overlay-stop"));
    expect(onStop).toHaveBeenCalled();
    expect(screen.queryByText("Timeline")).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId("overlay-details"));
    expect(onOpenDetails).toHaveBeenCalled();
  });

  it("keeps consent and review controls available", () => {
    const onGrantConsent = vi.fn();
    const onDenyConsent = vi.fn();
    renderPrompt({
      consentRequest: { task_id: "task-1", provider_id: "chatgpt", scopes: ["RedactedContext", "ScreenFrames"], requested_at: 1 },
      onGrantConsent,
      onDenyConsent,
      reviewNode: <button type="button">Approve</button>,
      statusLabel: "Paused — review",
      statusTone: "working",
    });
    expect(screen.getByTestId("overlay-consent")).toBeInTheDocument();
    expect(screen.getByText("screen frames")).toBeInTheDocument();
    expect(screen.getByText("Approve")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("overlay-consent-grant"));
    expect(onGrantConsent).toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("overlay-consent-deny"));
    expect(onDenyConsent).toHaveBeenCalled();
  });

  it("offers the Screen toggle only when the provider supports frames", () => {
    const onIncludeScreen = vi.fn();
    const { rerender } = render(
      <OverlayPrompt
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="run"
        privacyLabel="Cloud"
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
        screenSupported
        statusLabel="Ready"
        onOpenDetails={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByTestId("overlay-screen").querySelector("input")!);
    expect(onIncludeScreen).toHaveBeenCalledWith(true);
    rerender(
      <OverlayPrompt
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="run"
        privacyLabel="On-device"
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
        screenSupported={false}
        statusLabel="Ready"
        onOpenDetails={vi.fn()}
      />,
    );
    expect(screen.queryByTestId("overlay-screen")).not.toBeInTheDocument();
  });
});
