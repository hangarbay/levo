import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "./api";
import type { TaskItem } from "./api";
import { TaskList } from "./components/TaskList";
import type { TaskListClient } from "./components/TaskList";

const TASKS: TaskItem[] = [
  { id: "task-1", goal: "Reconcile expenses", state: "Active" },
  { id: "task-2", goal: "File receipts", state: "Queued" },
  { id: "task-3", goal: "Send invoices", state: "Queued" },
  { id: "task-4", goal: "Archive Q3", state: "Done" },
  { id: "task-5", goal: "Broken import", state: "Failed" },
  { id: "task-6", goal: "Cancelled cleanup", state: "Cancelled" },
];

function makeClient(overrides: Partial<TaskListClient> = {}): TaskListClient {
  return {
    activateTask: vi.fn(async () => ({ state: "Active" as const })),
    ...overrides,
  };
}

describe("TaskList", () => {
  it("shows Active, Queued, and Done (with Failed and Cancelled) groups", () => {
    render(<TaskList tasks={TASKS} client={makeClient()} dispatch={vi.fn()} />);

    const active = screen.getByTestId("task-group-active");
    expect(active).toHaveTextContent("Reconcile expenses");
    expect(active).toHaveTextContent("task-1");
    expect(active).not.toHaveTextContent("File receipts");

    const queued = screen.getByTestId("task-group-queued");
    expect(queued).toHaveTextContent("File receipts");
    expect(queued).toHaveTextContent("Send invoices");

    const done = screen.getByTestId("task-group-done");
    expect(done).toHaveTextContent("Archive Q3");
    expect(done).toHaveTextContent("Done");
    expect(done).toHaveTextContent("Broken import");
    expect(done).toHaveTextContent("Failed");
    expect(done).toHaveTextContent("Cancelled cleanup");
    expect(done).toHaveTextContent("Cancelled");

    // Every task is rendered somewhere.
    for (const task of TASKS) {
      expect(screen.getByTestId(`task-${task.id}`)).toBeInTheDocument();
    }
  });

  it("offers Activate only on queued task rows and calls activateTask with that task id", async () => {
    const user = userEvent.setup();
    const activateTask = vi.fn(async () => ({ state: "Active" as const }));
    const dispatch = vi.fn();
    render(<TaskList tasks={TASKS} client={{ activateTask }} dispatch={dispatch} />);

    expect(screen.getByTestId("task-activate-task-2")).toBeInTheDocument();
    expect(screen.getByTestId("task-activate-task-3")).toBeInTheDocument();
    expect(screen.queryByTestId("task-activate-task-1")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-activate-task-4")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-activate-task-5")).not.toBeInTheDocument();
    expect(screen.queryByTestId("task-activate-task-6")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("task-activate-task-2"));
    await waitFor(() => expect(activateTask).toHaveBeenCalledWith("task-2"));
    expect(activateTask).toHaveBeenCalledTimes(1);
    await waitFor(() =>
      expect(dispatch).toHaveBeenCalledWith({
        type: "tasks/activateSucceeded",
        taskId: "task-2",
        state: "Active",
      }),
    );
    // No auto-advance: the other queued task was never touched.
    expect(activateTask).not.toHaveBeenCalledWith("task-3");
  });

  it("shows the 409 error when another task is already active", async () => {
    const user = userEvent.setup();
    const message = "task-list: TaskAlreadyActive: task-1 is already active";
    const activateTask = vi.fn(async () => {
      throw new ApiError(409, message, { error: message });
    });
    const dispatch = vi.fn();
    render(<TaskList tasks={TASKS} client={{ activateTask }} dispatch={dispatch} />);

    await user.click(screen.getByTestId("task-activate-task-3"));
    expect(await screen.findByTestId("tasks-error")).toHaveTextContent(message);
    expect(screen.getByTestId("tasks-error")).toHaveAttribute("role", "alert");
    expect(dispatch).toHaveBeenCalledWith({ type: "tasks/activateFailed", error: message });
    expect(dispatch).not.toHaveBeenCalledWith(expect.objectContaining({ type: "tasks/activateSucceeded" }));
  });

  it("renders an error supplied from the store", () => {
    render(
      <TaskList
        tasks={TASKS}
        error="task-list: TaskAlreadyActive: task-1 is already active"
        client={makeClient()}
        dispatch={vi.fn()}
      />,
    );
    expect(screen.getByTestId("tasks-error")).toHaveTextContent("TaskAlreadyActive");
  });

  it("shows an empty state and the no-auto-advance note", () => {
    render(<TaskList tasks={[]} client={makeClient()} dispatch={vi.fn()} />);
    expect(screen.getByText("No tasks yet.")).toBeInTheDocument();
    expect(screen.getByText(/No auto-advance/i)).toBeInTheDocument();
  });
});
