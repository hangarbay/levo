import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { CommandBar } from "./components/CommandBar";

describe("CommandBar", () => {
  it("is the single top input and submits a run with a privacy zone", () => {
    const onSubmit = vi.fn();
    const onZoneChange = vi.fn();
    render(
      <CommandBar
        value="reconcile the sheet"
        onChange={vi.fn()}
        onSubmit={onSubmit}
        mode="run"
        zone="local"
        onZoneChange={onZoneChange}
        cloudEnabled
      />,
    );
    expect(screen.getAllByRole("textbox")).toHaveLength(1);
    expect(screen.getByTestId("command-input")).toHaveValue("reconcile the sheet");
    expect(screen.getByTestId("command-submit")).toHaveTextContent("Run");
    fireEvent.submit(screen.getByTestId("command-bar"));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    fireEvent.change(screen.getByTestId("command-zone"), { target: { value: "cloud" } });
    expect(onZoneChange).toHaveBeenCalledWith("cloud");
  });

  it("switches to steer mode for a live run without a zone selector", () => {
    render(
      <CommandBar
        value="make it shorter"
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="steer"
        zone="local"
        onZoneChange={vi.fn()}
        cloudEnabled
      />,
    );
    expect(screen.queryByTestId("command-zone")).not.toBeInTheDocument();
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
        zone="local"
        onZoneChange={vi.fn()}
        cloudEnabled={false}
        setupReady={false}
        onOpenSetup={onOpenSetup}
      />,
    );
    expect(screen.getByTestId("command-input")).toBeDisabled();
    expect(screen.getByTestId("command-input")).toHaveAttribute("placeholder", "Finish setup to start a run");
    fireEvent.click(screen.getByTestId("command-setup"));
    expect(onOpenSetup).toHaveBeenCalled();
  });
});

describe("CommandBar screen frame authorization", () => {
  it("offers an explicit Screen toggle only for Cloud runs", () => {
    const onIncludeScreen = vi.fn();
    const { rerender } = render(
      <CommandBar
        value=""
        onChange={vi.fn()}
        onSubmit={vi.fn()}
        mode="run"
        zone="cloud"
        onZoneChange={vi.fn()}
        cloudEnabled
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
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
        zone="local"
        onZoneChange={vi.fn()}
        cloudEnabled
        includeScreen={false}
        onIncludeScreen={onIncludeScreen}
      />,
    );
    expect(screen.queryByTestId("command-screen")).not.toBeInTheDocument();
  });
});
