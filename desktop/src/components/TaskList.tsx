import { useState } from "react";
import type { Dispatch } from "react";
import { ApiError, errorMessage } from "../api";
import type { TaskItem, TaskState } from "../api";
import type { StoreAction } from "../store";

export interface TaskListClient {
  activateTask(taskId: string): Promise<{ state: TaskState }>;
}

export interface TaskListProps {
  tasks: TaskItem[];
  error?: string;
  client: TaskListClient;
  dispatch: Dispatch<StoreAction>;
}

interface Group {
  key: string;
  title: string;
  states: TaskState[];
}

const GROUPS: Group[] = [
  { key: "active", title: "Active", states: ["Active"] },
  { key: "queued", title: "Queued", states: ["Queued"] },
  { key: "done", title: "Done", states: ["Done", "Failed", "Cancelled"] },
];

export function TaskList({ tasks, error, client, dispatch }: TaskListProps) {
  const [localError, setLocalError] = useState<string | undefined>(undefined);
  const [busyId, setBusyId] = useState<string | null>(null);

  const activate = async (taskId: string) => {
    if (busyId) return;
    setBusyId(taskId);
    setLocalError(undefined);
    try {
      const res = await client.activateTask(taskId);
      dispatch({
        type: "tasks/activateSucceeded",
        taskId,
        state: res?.state ?? "Active",
      });
    } catch (err) {
      // The 409 body names the already-active task; show it as-is.
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "tasks/activateFailed", error: message });
    } finally {
      setBusyId(null);
    }
  };

  const shownError = localError ?? error;

  return (
    <div className="task-list" data-testid="task-list">
      <h2 className="panel-title">Tasks</h2>
      {shownError && (
        <p className="inline-error" role="alert" data-testid="tasks-error">
          {shownError}
        </p>
      )}
      {tasks.length === 0 ? (
        <p className="muted">No tasks yet.</p>
      ) : (
        GROUPS.map((group) => {
          const items = tasks.filter((t) => group.states.includes(t.state));
          return (
            <section className="task-group" key={group.key} data-testid={`task-group-${group.key}`}>
              <h3 className="group-title">
                {group.title} <span className="count">{items.length}</span>
              </h3>
              {items.length === 0 ? (
                <p className="muted small">None</p>
              ) : (
                <ul className="task-rows">
                  {items.map((task) => (
                    <li
                      key={task.id}
                      className={`task-row task-state-${task.state.toLowerCase()}`}
                      data-testid={`task-${task.id}`}
                    >
                      <div className="task-main">
                        <span className="task-goal">{task.goal}</span>
                        <span className="task-sub">
                          <code>{task.id}</code>
                          <span className={`badge badge-task-${task.state.toLowerCase()}`}>
                            {task.state}
                          </span>
                        </span>
                      </div>
                      {task.state === "Queued" && (
                        <button
                          type="button"
                          className="btn small"
                          data-testid={`task-activate-${task.id}`}
                          onClick={() => void activate(task.id)}
                          disabled={busyId !== null}
                        >
                          Activate
                        </button>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </section>
          );
        })
      )}
      <p className="muted small task-note">No auto-advance: queued tasks wait for you to activate them.</p>
    </div>
  );
}
