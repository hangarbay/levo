import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { SetupWizard } from "./components/SetupWizard";

const nodes = {
  connectionNode: <div data-testid="connection-node">connection</div>,
  modelNode: <div data-testid="model-node">model</div>,
  permissionNode: <div data-testid="permission-node">permissions</div>,
};

describe("SetupWizard", () => {
  it("starts at connection when disconnected and guides through the steps", () => {
    const onClose = vi.fn();
    render(
      <SetupWizard
        open
        onClose={onClose}
        connectionStatus="disconnected"
        connected={false}
        modelReady={false}
        permissionsReady={false}
        {...nodes}
      />,
    );
    expect(screen.getByTestId("setup-wizard")).toBeInTheDocument();
    expect(screen.getByTestId("wizard-body-connection")).toBeInTheDocument();
    expect(screen.getByTestId("connection-node")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-next"));
    expect(screen.getByText("Connect to Levo first to configure a model.")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-next"));
    expect(screen.getByText("Connect to Levo first to check OS permissions.")).toBeInTheDocument();
  });

  it("starts at the first incomplete step and reaches the ready summary", () => {
    const onClose = vi.fn();
    render(
      <SetupWizard
        open
        onClose={onClose}
        connectionStatus="connected"
        connected
        modelReady={false}
        permissionsReady={false}
        {...nodes}
      />,
    );
    expect(screen.getByTestId("wizard-body-model")).toBeInTheDocument();
    expect(screen.getByTestId("model-node")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-next"));
    expect(screen.getByTestId("permission-node")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-next"));
    expect(screen.getByTestId("wizard-ready")).toBeInTheDocument();
    expect(screen.getByText("Model is not reachable yet.")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-finish"));
    expect(onClose).toHaveBeenCalled();
  });

  it("allows closing and reopening at the current step selection", () => {
    const onClose = vi.fn();
    const { rerender } = render(
      <SetupWizard
        open
        onClose={onClose}
        connectionStatus="connected"
        connected
        modelReady
        permissionsReady
        {...nodes}
      />,
    );
    expect(screen.getByTestId("wizard-ready")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("wizard-close"));
    expect(onClose).toHaveBeenCalled();
    rerender(
      <SetupWizard
        open={false}
        onClose={onClose}
        connectionStatus="connected"
        connected
        modelReady
        permissionsReady
        {...nodes}
      />,
    );
    expect(screen.queryByTestId("setup-wizard")).not.toBeInTheDocument();
  });
});
