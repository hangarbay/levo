import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { CommandBar } from "./components/CommandBar";

describe("CommandBar", () => {
  it("is the single floating prompt and submits a run", () => {
    const onSubmit = vi.fn();
    render(
      <CommandBar
        value="reconcile the sheet"
        onChange={vi.fn()}
        onSubmit={onSubmit}
        mode="run"
        privacyLabel="On-device"
        includeScreen={false}
        onIncludeScreen={vi.fn()}
        screenSupported={false}
      />,
    );
    expect(screen.getAllByRole("textbox")).toHaveLength(1);
    expect(screen.getByTestId("command-input")).toHaveValue("reconcile the sheet");
    expect(screen.getByTestId("command-input")).toHaveAttribute("placeholder", "Ask Levo to do something…");
    expect(screen.getByTestId("command-privacy")).toHaveTextContent("On-device");
    expect(screen.queryByTestId("command-zone")).not.toBeInTheDocument();
    fireEvent.submit(screen.getByTestId("command-bar"));
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it("switches to steer mode for a live run", () => {
    render(
      <CommandBar
        value="make it shorter"
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="steer"
        privacyLabel="On-device"
        includeScreen={false}
        onIncludeScreen={vi.fn()}
        screenSupported={false}
      />,
    );
    expect(screen.queryByTestId("command-zone")).not.toBeInTheDocument();
    expect(screen.queryByTestId("command-privacy")).not.toBeInTheDocument();
    expect(screen.getByTestId("command-submit")).toHaveTextContent("Steer");
    expect(screen.getByTestId("command-input")).toHaveAttribute("placeholder", "Steer the current run…");
  });

  it("disables the input until setup is ready and offers Setup", () => {
    const onOpenSetup = vi.fn();
    render(
      <CommandBar
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="disabled"
        privacyLabel="On-device"
        includeScreen={false}
        onIncludeScreen={vi.fn()}
        screenSupported={false}
        setupReady={false}
        onOpenSetup={onOpenSetup}
      />,
    );
    expect(screen.getByTestId("command-input")).toBeDisabled();
    expect(screen.getByTestId("command-input")).toHaveAttribute("placeholder", "Finish setup to start a run");
    fireEvent.click(screen.getByTestId("command-setup"));
    expect(onOpenSetup).toHaveBeenCalled();
  });

  it("offers an explicit Screen toggle only when the provider supports it", () => {
    const onIncludeScreen = vi.fn();
    const { rerender } = render(
      <CommandBar
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="run"
        privacyLabel="Cloud"
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
        screenSupported
      />,
    );
    fireEvent.click(screen.getByTestId("command-screen").querySelector("input")!);
    expect(onIncludeScreen).toHaveBeenCalledWith(true);
    rerender(
      <CommandBar
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="run"
        privacyLabel="Cloud"
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
        screenSupported={false}
      />,
    );
    expect(screen.queryByTestId("command-screen")).not.toBeInTheDocument();
  });
});
