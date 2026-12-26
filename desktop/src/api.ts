// Typed client for the Levo token-protected JSON API + SSE event stream.
// Every command the desktop shell issues goes through this module — surfaces
// never touch providers, the executor, or adapters directly.

export type RunState =
  | "Running"
  | "AwaitingReview"
  | "BudgetPaused"
  | "NeedsReview"
  | "Ended"
  | "Cancelled";

export type ReviewKind = "approve" | "renew" | "deny";

export interface RunBudget {
  steps: number;
  max_steps: number;
  retries: number;
  max_retries: number;
  cost_milli: number;
  cost_limit_milli: number;
  elapsed_seconds: number;
  wall_clock_seconds: number;
  exceeded_limit?: string | boolean | null;
}

export interface ReviewView {
  action_id: string;
  kind: string;
  class: string;
  app: string;
  element_id?: string;
  arguments: Record<string, string>;
  /** ALWAYS the full proposed content — the API never truncates it. */
  content: string;
  /** Unix seconds when the pending review token expires. */
  expires_at: number;
}

export interface RunView {
  run_id: string;
  state: RunState;
  /** The server's current unix seconds at response time. */
  now: number;
  budget: RunBudget;
  review?: ReviewView;
}

export interface StepResult {
  outcomes: string[];
  done: boolean;
  paused: boolean;
  paused_for_review: boolean;
  note?: string;
  /** The model's textual result when it returned no further actions. */
  result?: string;
}

export type TaskState = "Active" | "Queued" | "Done" | "Failed" | "Cancelled";

export interface TaskItem {
  id: string;
  goal: string;
  state: TaskState;
}

export type MemoryScope = "Task" | "User";

export interface MemoryEntry {
  key: string;
  scope: MemoryScope;
  /** Task-scope entries carry the origin task id; User entries have none. */
  task_id?: string;
  value: string;
  updated_at: number;
}

export interface MemoryWrite {
  key: string;
  scope: MemoryScope;
  task_id?: string;
  value: string;
  user_approved?: boolean;
}

export interface MemoryDeleteQuery {
  scope: MemoryScope;
  key: string;
  task_id?: string;
}

export interface ConsentEntry {
  task_id: string;
  provider_id: string;
  scopes: string[];
  granted_at: number;
}

export interface LevoEvent {
  type: string;
  /** Unix seconds when the server emitted the event. */
  at: number;
  payload: Record<string, string>;
}

export type ProviderKind = "openai" | "chatgpt" | "anthropic" | "openai-compatible" | "local";

export interface ModelStatus {
  provider_kind: ProviderKind;
  provider_id: string;
  model_id: string;
  base_url: string;
  auth_mode: string;
  has_credential: boolean;
  consent_required: boolean;
  supports_screen: boolean;
  reachable: boolean;
  error?: string;
}

export interface ChatGPTLoginStart {
  login_id: string;
  auth_url: string;
}

export interface ChatGPTLoginState {
  status: "pending" | "completed" | "failed";
  auth_url?: string;
  error?: string;
}

export interface ModelConfig {
  provider_kind: ProviderKind;
  provider_id?: string;
  model_id: string;
  base_url: string;
  api_key?: string;
  supports_vision?: boolean;
}

export interface StartRunInput {
  goal: string;
  task_id?: string;
  zone?: "local" | "cloud";
  max_steps?: number;
  screen_frames?: boolean;
}

/** Error carrying the HTTP status and the parsed body (409s include step fields). */
export class ApiError extends Error {
  readonly status: number;
  readonly body: Record<string, unknown>;

  constructor(status: number, message: string, body: Record<string, unknown> = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.body = body;
  }
}

export type ConnectionStatus = "connecting" | "open" | "reconnecting" | "closed";

/** Minimal EventSource surface the client needs; injectable for tests. */
export interface EventSourceLike {
  onopen: ((ev: unknown) => void) | null;
  onmessage: ((ev: { data: string }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
  close(): void;
}

export type EventSourceFactory = (url: string) => EventSourceLike;

export interface LevoClientOptions {
  baseUrl: string;
  token: string;
  fetchImpl?: typeof fetch;
  eventSourceFactory?: EventSourceFactory;
  setTimeoutImpl?: (fn: () => void, ms: number) => unknown;
  clearTimeoutImpl?: (id: unknown) => void;
  reconnectDelayMs?: (attempt: number) => number;
  onEvent?: (evt: LevoEvent) => void;
  onConnection?: (status: ConnectionStatus) => void;
  onParseError?: (err: unknown) => void;
}

export interface LevoApi {
  startRun(input: StartRunInput): Promise<{ run_id: string }>;
  getRun(runId: string): Promise<RunView>;
  stepRun(runId: string): Promise<StepResult>;
  review(runId: string, kind: ReviewKind): Promise<StepResult>;
  handoff(runId: string): Promise<{ status: string }>;
  cancel(runId: string): Promise<{ status: string }>;
  resume(runId: string, maxSteps?: number): Promise<{ status: string }>;
  steer(runId: string, note: string): Promise<{ status: string }>;
  getTasks(): Promise<TaskItem[]>;
  getModel(): Promise<ModelStatus>;
  configureModel(config: ModelConfig): Promise<ModelStatus>;
  setWindowMode(mode: "overlay" | "composer" | "expanded" | "details"): Promise<{ mode: string }>;
  startChatGPTLogin(input: { provider_id?: string; model_id: string }): Promise<ChatGPTLoginStart>;
  getChatGPTLogin(loginId: string): Promise<ChatGPTLoginState>;
  getPermissions(): Promise<Record<string, string>>;
  requestPermission(permission: string): Promise<{ state: string }>;
  activateTask(taskId: string): Promise<{ state: TaskState }>;
  getMemory(): Promise<MemoryEntry[]>;
  putMemory(entry: MemoryWrite): Promise<{ ok: true }>;
  deleteMemory(query: MemoryDeleteQuery): Promise<{ ok: true }>;
  exportMemory(): Promise<MemoryEntry[]>;
  getConsents(): Promise<ConsentEntry[]>;
  grantConsent(input: { task_id: string; provider_id: string; scopes: string[] }): Promise<{ ok: true }>;
  revokeConsent(input: { task_id: string; provider_id: string }): Promise<{ ok: true }>;
  connectEvents(): void;
  disconnectEvents(): void;
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

function defaultReconnectDelayMs(attempt: number): number {
  return Math.min(10_000, 500 * Math.pow(2, Math.max(0, attempt - 1)));
}

export class LevoClient implements LevoApi {
  private readonly baseUrl: string;
  private readonly token: string;
  private readonly fetchImpl: typeof fetch;
  private readonly eventSourceFactory: EventSourceFactory;
  private readonly setTimeoutImpl: (fn: () => void, ms: number) => unknown;
  private readonly clearTimeoutImpl: (id: unknown) => void;
  private readonly reconnectDelayMs: (attempt: number) => number;
  private readonly onEvent?: (evt: LevoEvent) => void;
  private readonly onConnection?: (status: ConnectionStatus) => void;
  private readonly onParseError?: (err: unknown) => void;

  private es: EventSourceLike | null = null;
  private reconnectTimer: unknown = null;
  private attempt = 0;
  private manuallyClosed = true;

  constructor(options: LevoClientOptions) {
    if (!options.baseUrl) throw new Error("LevoClient: baseUrl is required");
    if (!options.token) throw new Error("LevoClient: token is required");
    this.baseUrl = options.baseUrl.replace(/\/+$/, "");
    this.token = options.token;
    this.fetchImpl = options.fetchImpl ?? ((input, init) => globalThis.fetch(input, init));
    this.eventSourceFactory =
      options.eventSourceFactory ?? ((url: string) => new EventSource(url) as unknown as EventSourceLike);
    this.setTimeoutImpl = options.setTimeoutImpl ?? ((fn, ms) => setTimeout(fn, ms));
    this.clearTimeoutImpl = options.clearTimeoutImpl ?? ((id) => clearTimeout(id as never));
    this.reconnectDelayMs = options.reconnectDelayMs ?? defaultReconnectDelayMs;
    this.onEvent = options.onEvent;
    this.onConnection = options.onConnection;
    this.onParseError = options.onParseError;
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const url = this.baseUrl + path;
    const headers: Record<string, string> = {
      "X-Levo-Token": this.token,
      Accept: "application/json",
    };
    const init: RequestInit = { method, headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    const res = await this.fetchImpl(url, init);
    const text = await res.text();
    let parsed: unknown;
    if (text) {
      try {
        parsed = JSON.parse(text);
      } catch {
        parsed = undefined;
      }
    }
    if (!res.ok) {
      const obj = isRecord(parsed) ? parsed : {};
      const message = typeof obj.error === "string" && obj.error !== "" ? obj.error : `HTTP ${res.status}`;
      throw new ApiError(res.status, message, obj);
    }
    return parsed as T;
  }

  // ---- runs -------------------------------------------------------------

  startRun(input: StartRunInput): Promise<{ run_id: string }> {
    return this.request("POST", "/api/runs", input);
  }

  getRun(runId: string): Promise<RunView> {
    return this.request("GET", `/api/runs/${encodeURIComponent(runId)}`);
  }

  stepRun(runId: string): Promise<StepResult> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/step`);
  }

  review(runId: string, kind: ReviewKind): Promise<StepResult> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/review`, { kind });
  }

  handoff(runId: string): Promise<{ status: string }> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/handoff`);
  }

  cancel(runId: string): Promise<{ status: string }> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/cancel`);
  }

  resume(runId: string, maxSteps?: number): Promise<{ status: string }> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/resume`, { max_steps: maxSteps });
  }

  steer(runId: string, note: string): Promise<{ status: string }> {
    return this.request("POST", `/api/runs/${encodeURIComponent(runId)}/steer`, { note });
  }

  // ---- tasks ------------------------------------------------------------

  async getTasks(): Promise<TaskItem[]> {
    const res = await this.request<{ tasks: TaskItem[] }>("GET", "/api/tasks");
    return res?.tasks ?? [];
  }

  async getModel(): Promise<ModelStatus> {
    return (await this.request<ModelStatus | undefined>("GET", "/api/model")) ?? {
      provider_kind: "local",
      provider_id: "",
      model_id: "",
      base_url: "",
      auth_mode: "LocalSocket",
      has_credential: false,
      consent_required: false,
      supports_screen: false,
      reachable: false,
    };
  }

  configureModel(config: ModelConfig): Promise<ModelStatus> {
    return this.request("POST", "/api/model", config);
  }

  async setWindowMode(mode: "overlay" | "composer" | "expanded" | "details"): Promise<{ mode: string }> {
    return (await this.request<{ mode: string }>("POST", `/api/window/${mode}`)) ?? { mode };
  }

  startChatGPTLogin(input: { provider_id?: string; model_id: string }): Promise<ChatGPTLoginStart> {
    return this.request("POST", "/api/model/chatgpt/login", input);
  }

  getChatGPTLogin(loginId: string): Promise<ChatGPTLoginState> {
    return this.request("GET", `/api/model/chatgpt/login/${encodeURIComponent(loginId)}`);
  }

  async getPermissions(): Promise<Record<string, string>> {
    const res = await this.request<{ permissions: Record<string, string> }>("GET", "/api/permissions");
    return res?.permissions ?? {};
  }

  requestPermission(permission: string): Promise<{ state: string }> {
    return this.request("POST", `/api/permissions/${encodeURIComponent(permission)}/request`);
  }

  activateTask(taskId: string): Promise<{ state: TaskState }> {
    return this.request("POST", `/api/tasks/${encodeURIComponent(taskId)}/activate`);
  }

  // ---- memory -----------------------------------------------------------

  async getMemory(): Promise<MemoryEntry[]> {
    const res = await this.request<{ entries: MemoryEntry[] }>("GET", "/api/memory");
    return res?.entries ?? [];
  }

  putMemory(entry: MemoryWrite): Promise<{ ok: true }> {
    return this.request("POST", "/api/memory", entry);
  }

  deleteMemory(query: MemoryDeleteQuery): Promise<{ ok: true }> {
    const params = new URLSearchParams();
    params.set("scope", query.scope);
    params.set("key", query.key);
    if (query.task_id) params.set("task_id", query.task_id);
    return this.request("DELETE", `/api/memory?${params.toString()}`);
  }

  async exportMemory(): Promise<MemoryEntry[]> {
    const res = await this.request<{ entries: MemoryEntry[] }>("GET", "/api/memory/export");
    return res?.entries ?? [];
  }

  // ---- consents ---------------------------------------------------------

  async getConsents(): Promise<ConsentEntry[]> {
    const res = await this.request<{ consents: ConsentEntry[] }>("GET", "/api/consents");
    return res?.consents ?? [];
  }

  grantConsent(input: { task_id: string; provider_id: string; scopes: string[] }): Promise<{ ok: true }> {
    return this.request("POST", "/api/consents/grant", input);
  }

  revokeConsent(input: { task_id: string; provider_id: string }): Promise<{ ok: true }> {
    return this.request("POST", "/api/consents/revoke", input);
  }

  // ---- SSE --------------------------------------------------------------

  connectEvents(): void {
    this.disconnectEvents();
    this.manuallyClosed = false;
    this.attempt = 0;
    this.openEvents();
  }

  disconnectEvents(): void {
    this.manuallyClosed = true;
    if (this.reconnectTimer !== null) {
      this.clearTimeoutImpl(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.es) {
      try {
        this.es.close();
      } catch {
        // ignore close errors from fake event sources
      }
      this.es = null;
      this.onConnection?.("closed");
    }
  }

  private openEvents(): void {
    this.onConnection?.("connecting");
    const url = `${this.baseUrl}/api/events?token=${encodeURIComponent(this.token)}`;
    let es: EventSourceLike;
    try {
      es = this.eventSourceFactory(url);
    } catch (err) {
      this.onParseError?.(err);
      this.scheduleReconnect();
      return;
    }
    this.es = es;
    es.onopen = () => {
      if (this.es !== es) return;
      this.attempt = 0;
      this.onConnection?.("open");
    };
    es.onmessage = (msg) => {
      if (this.es !== es) return;
      let evt: unknown;
      try {
        evt = JSON.parse(msg.data);
      } catch (err) {
        this.onParseError?.(err);
        return;
      }
      if (isRecord(evt) && typeof evt.type === "string") {
        const at = typeof evt.at === "number" ? evt.at : 0;
        const payload = isRecord(evt.payload)
          ? Object.fromEntries(Object.entries(evt.payload).map(([k, v]) => [k, String(v)]))
          : {};
        this.onEvent?.({ type: evt.type, at, payload });
      } else {
        this.onParseError?.(new Error("malformed event payload"));
      }
    };
    es.onerror = () => {
      if (this.es !== es) return;
      this.onConnection?.("reconnecting");
      try {
        es.close();
      } catch {
        // ignore
      }
      this.es = null;
      this.scheduleReconnect();
    };
  }

  private scheduleReconnect(): void {
    if (this.manuallyClosed) return;
    this.attempt += 1;
    const delay = this.reconnectDelayMs(this.attempt);
    this.reconnectTimer = this.setTimeoutImpl(() => {
      this.reconnectTimer = null;
      if (!this.manuallyClosed) this.openEvents();
    }, delay);
  }
}

/** Extracts a human-readable message from any thrown value. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error) return err.message;
  if (typeof err === "string") return err;
  return "unknown error";
}
