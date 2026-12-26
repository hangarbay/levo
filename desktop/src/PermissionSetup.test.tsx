import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PermissionSetup } from "./components/PermissionSetup";
import type { LevoApi } from "./api";

function fakeClient(): LevoApi {
  return {
    getPermissions: vi.fn(async () => ({ accessibility: "denied", "screen-recording": "granted", microphone: "not-determined" })),
    requestPermission: vi.fn(async () => ({ state: "denied" })),
  } as unknown as LevoApi;
}

describe("PermissionSetup", () => {
  it("shows macOS permission states and opens Settings on request", async () => {
    const client = fakeClient();
    const dispatch = vi.fn();
    render(
      <PermissionSetup permissions={{ accessibility: "denied", "screen-recording": "granted" }} client={client} dispatch={dispatch} />,
    );
    expect(screen.getByText("Mac permissions")).toBeInTheDocument();
    expect(screen.getByTestId("permission-state-accessibility")).toHaveTextContent("denied");
    expect(screen.getByTestId("permission-state-screen-recording")).toHaveTextContent("granted");
    fireEvent.click(screen.getAllByRole("button", { name: "Open Settings" })[0]);
    expect(client.requestPermission).toHaveBeenCalledWith("accessibility");
  });

  it("shows request failures without hiding existing states", async () => {
    const client = fakeClient();
    (client.requestPermission as ReturnType<typeof vi.fn>).mockRejectedValueOnce(new Error("permission unavailable"));
    render(<PermissionSetup permissions={{ accessibility: "denied" }} client={client} dispatch={vi.fn()} />);
    fireEvent.click(screen.getAllByRole("button", { name: "Open Settings" })[0]);
    expect(await screen.findByRole("alert")).toHaveTextContent("permission unavailable");
    expect(screen.getByTestId("permission-state-accessibility")).toHaveTextContent("denied");
  });
});
