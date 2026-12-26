import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "./api";
import type { MemoryEntry } from "./api";
import { MemoryPanel } from "./components/MemoryPanel";
import type { MemoryPanelClient } from "./components/MemoryPanel";

const ENTRIES: MemoryEntry[] = [
  {
    key: "invoice_total",
    scope: "Task",
    task_id: "task-7",
    value: "4820",
    updated_at: 1_700_000_000,
  },
  {
    key: "spreadsheet_style",
    scope: "User",
    value: "EUR",
    updated_at: 1_700_000_060,
  },
];

function makeClient(overrides: Partial<MemoryPanelClient> = {}): MemoryPanelClient {
  return {
    putMemory: vi.fn(async () => ({ ok: true as const })),
    deleteMemory: vi.fn(async () => ({ ok: true as const })),
    exportMemory: vi.fn(async () => ENTRIES),
    ...overrides,
  };
}

describe("MemoryPanel", () => {
  it("lists entries with scope badge and origin task id visible", () => {
    render(<MemoryPanel entries={ENTRIES} client={makeClient()} dispatch={vi.fn()} />);

    const taskRow = screen.getByTestId("memory-task-invoice_total");
    expect(taskRow).toHaveTextContent("invoice_total");
    expect(taskRow).toHaveTextContent("4820");
    expect(withinTestId(taskRow, "memory-scope")).toBe("Task");
    expect(withinTestId(taskRow, "memory-origin")).toBe("origin task task-7");

    const userRow = screen.getByTestId("memory-user-spreadsheet_style");
    expect(userRow).toHaveTextContent("spreadsheet_style");
    expect(userRow).toHaveTextContent("EUR");
    expect(withinTestId(userRow, "memory-scope")).toBe("User");
    expect(withinTestId(userRow, "memory-origin")).toBe("no origin task");

    // Both scope badges are present in the list.
    const scopes = screen.getAllByTestId("memory-scope").map((el) => el.textContent);
    expect(scopes).toEqual(["Task", "User"]);
  });

  it("edits a value inline with a textarea and saves through putMemory", async () => {
    const user = userEvent.setup();
    const putMemory = vi.fn(async () => ({ ok: true as const }));
    const dispatch = vi.fn();
    render(<MemoryPanel entries={ENTRIES} client={{ ...makeClient(), putMemory }} dispatch={dispatch} />);

    expect(screen.queryByTestId("memory-textarea-invoice_total")).not.toBeInTheDocument();
    await user.click(screen.getByTestId("memory-edit-invoice_total"));

    const textarea = screen.getByTestId("memory-textarea-invoice_total");
    expect(textarea.tagName).toBe("TEXTAREA");
    expect(textarea).toHaveValue("4820");

    await user.clear(textarea);
    await user.type(textarea, "5000");
    await user.click(screen.getByTestId("memory-save-invoice_total"));

    await waitFor(() =>
      expect(putMemory).toHaveBeenCalledWith({
        key: "invoice_total",
        scope: "Task",
        task_id: "task-7",
        value: "5000",
        user_approved: undefined,
      }),
    );
    await waitFor(() => {
      const saved = dispatch.mock.calls
        .map((c) => c[0])
        .find((a) => a && a.type === "memory/saved");
      expect(saved).toBeDefined();
      expect(saved.entry).toMatchObject({
        key: "invoice_total",
        scope: "Task",
        task_id: "task-7",
        value: "5000",
      });
    });
    // Edit mode closes; the reducer applies the saved value to the entries prop.
    expect(screen.queryByTestId("memory-textarea-invoice_total")).not.toBeInTheDocument();
  });

  it("marks User-scope edits as user approved", async () => {
    const user = userEvent.setup();
    const putMemory = vi.fn(async () => ({ ok: true as const }));
    render(
      <MemoryPanel entries={ENTRIES} client={{ ...makeClient(), putMemory }} dispatch={vi.fn()} />,
    );
    await user.click(screen.getByTestId("memory-edit-spreadsheet_style"));
    const textarea = screen.getByTestId("memory-textarea-spreadsheet_style");
    await user.clear(textarea);
    await user.type(textarea, "USD");
    await user.click(screen.getByTestId("memory-save-spreadsheet_style"));
    await waitFor(() =>
      expect(putMemory).toHaveBeenCalledWith({
        key: "spreadsheet_style",
        scope: "User",
        task_id: undefined,
        value: "USD",
        user_approved: true,
      }),
    );
  });

  it("cancels editing without saving", async () => {
    const user = userEvent.setup();
    const putMemory = vi.fn(async () => ({ ok: true as const }));
    render(
      <MemoryPanel entries={ENTRIES} client={{ ...makeClient(), putMemory }} dispatch={vi.fn()} />,
    );
    await user.click(screen.getByTestId("memory-edit-invoice_total"));
    await user.type(screen.getByTestId("memory-textarea-invoice_total"), " extra");
    await user.click(screen.getByTestId("memory-cancel-invoice_total"));
    expect(screen.queryByTestId("memory-textarea-invoice_total")).not.toBeInTheDocument();
    expect(putMemory).not.toHaveBeenCalled();
    expect(screen.getByTestId("memory-value-invoice_total")).toHaveTextContent("4820");
  });

  it("deletes an entry through deleteMemory with its scope and origin task", async () => {
    const user = userEvent.setup();
    const deleteMemory = vi.fn(async () => ({ ok: true as const }));
    const dispatch = vi.fn();
    render(
      <MemoryPanel entries={ENTRIES} client={{ ...makeClient(), deleteMemory }} dispatch={dispatch} />,
    );

    await user.click(screen.getByTestId("memory-delete-invoice_total"));
    await waitFor(() =>
      expect(deleteMemory).toHaveBeenCalledWith({
        scope: "Task",
        key: "invoice_total",
        task_id: "task-7",
      }),
    );
    expect(dispatch).toHaveBeenCalledWith({
      type: "memory/deleted",
      scope: "Task",
      key: "invoice_total",
      task_id: "task-7",
    });

    await user.click(screen.getByTestId("memory-delete-spreadsheet_style"));
    await waitFor(() =>
      expect(deleteMemory).toHaveBeenCalledWith({
        scope: "User",
        key: "spreadsheet_style",
        task_id: undefined,
      }),
    );
  });

  it("offers Export memory and downloads /api/memory/export as levo-memory.json", async () => {
    const user = userEvent.setup();
    const exported = [
      ...ENTRIES,
      { key: "extra", scope: "User" as const, value: "x", updated_at: 1 },
    ];
    const exportMemory = vi.fn(async () => exported);
    const download = vi.fn();
    render(
      <MemoryPanel
        entries={ENTRIES}
        client={{ ...makeClient(), exportMemory }}
        dispatch={vi.fn()}
        download={download}
      />,
    );

    const button = screen.getByTestId("memory-export");
    expect(button).toHaveTextContent("Export memory");
    await user.click(button);

    await waitFor(() => expect(exportMemory).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(download).toHaveBeenCalledWith("levo-memory.json", exported));
  });

  it("shows an error when delete fails and does not dispatch a delete", async () => {
    const user = userEvent.setup();
    const message = "memory: entry cannot be deleted now";
    const deleteMemory = vi.fn(async () => {
      throw new ApiError(409, message, { error: message });
    });
    const dispatch = vi.fn();
    render(
      <MemoryPanel entries={ENTRIES} client={{ ...makeClient(), deleteMemory }} dispatch={dispatch} />,
    );
    await user.click(screen.getByTestId("memory-delete-invoice_total"));
    expect(await screen.findByTestId("memory-error")).toHaveTextContent(message);
    expect(dispatch).toHaveBeenCalledWith({ type: "memory/failed", error: message });
    expect(dispatch).not.toHaveBeenCalledWith(expect.objectContaining({ type: "memory/deleted" }));
  });

  it("shows an error when export fails", async () => {
    const user = userEvent.setup();
    const exportMemory = vi.fn(async () => {
      throw new ApiError(500, "HTTP 500");
    });
    const download = vi.fn();
    render(
      <MemoryPanel
        entries={ENTRIES}
        client={{ ...makeClient(), exportMemory }}
        dispatch={vi.fn()}
        download={download}
      />,
    );
    await user.click(screen.getByTestId("memory-export"));
    expect(await screen.findByTestId("memory-error")).toHaveTextContent("HTTP 500");
    expect(download).not.toHaveBeenCalled();
  });

  it("shows an empty state", () => {
    render(<MemoryPanel entries={[]} client={makeClient()} dispatch={vi.fn()} />);
    expect(screen.getByText("No memory entries yet.")).toBeInTheDocument();
  });
});

function withinTestId(root: HTMLElement, testId: string): string {
  const els = root.querySelectorAll(`[data-testid="${testId}"]`);
  return Array.from(els)
    .map((el) => el.textContent ?? "")
    .join("");
}
