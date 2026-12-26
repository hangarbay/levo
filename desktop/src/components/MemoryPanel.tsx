import { useState } from "react";
import type { Dispatch } from "react";
import { ApiError, errorMessage } from "../api";
import type { MemoryEntry, MemoryScope } from "../api";
import type { StoreAction } from "../store";

export interface MemoryPanelClient {
  putMemory(entry: {
    key: string;
    scope: MemoryScope;
    task_id?: string;
    value: string;
    user_approved?: boolean;
  }): Promise<{ ok: true }>;
  deleteMemory(query: { scope: MemoryScope; key: string; task_id?: string }): Promise<{ ok: true }>;
  exportMemory(): Promise<MemoryEntry[]>;
}

export type MemoryDownload = (filename: string, data: unknown) => void;

export interface MemoryPanelProps {
  entries: MemoryEntry[];
  error?: string;
  client: MemoryPanelClient;
  dispatch: Dispatch<StoreAction>;
  /** Injectable for tests; defaults to a Blob + anchor download. */
  download?: MemoryDownload;
}

export function downloadJson(filename: string, data: unknown): void {
  const blob = new Blob([JSON.stringify(data, null, 2)], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

function memoryId(entry: MemoryEntry): string {
  return `${entry.scope}:${entry.task_id ?? ""}:${entry.key}`;
}

export function MemoryPanel({ entries, error, client, dispatch, download = downloadJson }: MemoryPanelProps) {
  const [editingId, setEditingId] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  const [busyId, setBusyId] = useState<string | null>(null);
  const [localError, setLocalError] = useState<string | undefined>(undefined);
  const shownError = localError ?? error;

  const startEdit = (entry: MemoryEntry) => {
    setEditingId(memoryId(entry));
    setDraft(entry.value);
    setLocalError(undefined);
  };

  const save = async (entry: MemoryEntry) => {
    const id = memoryId(entry);
    setBusyId(id);
    setLocalError(undefined);
    try {
      await client.putMemory({
        key: entry.key,
        scope: entry.scope,
        task_id: entry.task_id,
        value: draft,
        user_approved: entry.scope === "User" ? true : undefined,
      });
      dispatch({
        type: "memory/saved",
        entry: { ...entry, value: draft, updated_at: Math.floor(Date.now() / 1000) },
      });
      setEditingId(null);
    } catch (err) {
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "memory/failed", error: message });
    } finally {
      setBusyId(null);
    }
  };

  const remove = async (entry: MemoryEntry) => {
    const id = memoryId(entry);
    setBusyId(id);
    setLocalError(undefined);
    try {
      await client.deleteMemory({
        scope: entry.scope,
        key: entry.key,
        task_id: entry.task_id,
      });
      dispatch({ type: "memory/deleted", scope: entry.scope, key: entry.key, task_id: entry.task_id });
    } catch (err) {
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "memory/failed", error: message });
    } finally {
      setBusyId(null);
    }
  };

  const exportMemory = async () => {
    setBusyId("export");
    setLocalError(undefined);
    try {
      const data = await client.exportMemory();
      download("levo-memory.json", data);
    } catch (err) {
      const message = err instanceof ApiError ? err.message : errorMessage(err);
      setLocalError(message);
      dispatch({ type: "memory/failed", error: message });
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div className="memory-panel" data-testid="memory-panel">
      <div className="panel-head-row">
        <h2 className="panel-title">Memory</h2>
        <button
          type="button"
          className="btn small"
          data-testid="memory-export"
          onClick={() => void exportMemory()}
          disabled={busyId !== null}
          title="Export every memory entry as levo-memory.json"
        >
          Export memory
        </button>
      </div>
      {shownError && (
        <p className="inline-error" role="alert" data-testid="memory-error">
          {shownError}
        </p>
      )}
      {entries.length === 0 ? (
        <p className="muted">No memory entries yet.</p>
      ) : (
        <ul className="memory-rows">
          {entries.map((entry) => {
            const id = memoryId(entry);
            const editing = editingId === id;
            return (
              <li className="memory-row" key={id} data-testid={`memory-${entry.scope.toLowerCase()}-${entry.key}`}>
                <div className="memory-head">
                  <code className="memory-key">{entry.key}</code>
                  <span className={`badge badge-scope-${entry.scope.toLowerCase()}`} data-testid="memory-scope">
                    {entry.scope}
                  </span>
                  <span className="memory-origin" data-testid="memory-origin">
                    {entry.task_id ? `origin task ${entry.task_id}` : "no origin task"}
                  </span>
                </div>
                {editing ? (
                  <div className="memory-edit">
                    <textarea
                      className="textarea"
                      aria-label={`Edit value for ${entry.key}`}
                      data-testid={`memory-textarea-${entry.key}`}
                      value={draft}
                      onChange={(e) => setDraft(e.target.value)}
                      rows={3}
                    />
                    <div className="memory-edit-actions">
                      <button
                        type="button"
                        className="btn small primary"
                        data-testid={`memory-save-${entry.key}`}
                        onClick={() => void save(entry)}
                        disabled={busyId !== null}
                      >
                        Save
                      </button>
                      <button
                        type="button"
                        className="btn small"
                        data-testid={`memory-cancel-${entry.key}`}
                        onClick={() => setEditingId(null)}
                        disabled={busyId !== null}
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="memory-value" data-testid={`memory-value-${entry.key}`}>
                    {entry.value}
                  </div>
                )}
                <div className="memory-actions">
                  {!editing && (
                    <button
                      type="button"
                      className="btn small"
                      data-testid={`memory-edit-${entry.key}`}
                      onClick={() => startEdit(entry)}
                      disabled={busyId !== null}
                    >
                      Edit
                    </button>
                  )}
                  <button
                    type="button"
                    className="btn small danger-ghost"
                    data-testid={`memory-delete-${entry.key}`}
                    onClick={() => void remove(entry)}
                    disabled={busyId !== null}
                  >
                    Delete
                  </button>
                  {entry.updated_at > 0 && (
                    <span className="memory-updated">
                      updated {new Date(entry.updated_at * 1000).toLocaleString()}
                    </span>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
