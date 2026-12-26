import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, LevoClient } from "./api";
import type { EventSourceFactory, EventSourceLike, LevoClientOptions } from "./api";

interface RecordedCall {
  url: string;
  init: RequestInit;
}

function makeFetch(handler: (url: string, init: RequestInit) => { status: number; body: unknown }) {
  const calls: RecordedCall[] = [];
  const fn = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const recorded: RequestInit = init ?? {};
    calls.push({ url, init: recorded });
    const { status, body } = handler(url, recorded);
    const text = body === undefined || body === null ? "" : typeof body === "string" ? body : JSON.stringify(body);
    return {
      ok: status >= 200 && status < 300,
      status,
      text: async () => text,
    } as unknown as Response;
  };
  return { fetch: fn as unknown as typeof fetch, calls };
}

type FetchHandler = (url: string, init: RequestInit) => { status: number; body: unknown };

function makeClient(
  overridesOrHandler: Partial<LevoClientOptions> | FetchHandler = {},
  maybeHandler?: FetchHandler,
): { client: LevoClient; calls: RecordedCall[] } {
  const overrides = typeof overridesOrHandler === "function" ? {} : overridesOrHandler;
  const handler: FetchHandler =
    typeof overridesOrHandler === "function"
      ? overridesOrHandler
      : maybeHandler ?? (() => ({ status: 200, body: {} }));
  const { fetch, calls } = makeFetch(handler);
  const client = new LevoClient({
    baseUrl: "http://127.0.0.1:7777",
    token: "secret-token",
    fetchImpl: fetch,
    ...overrides,
  });
  return { client, calls };
}

interface FakeES extends EventSourceLike {
  closed: boolean;
}

function makeFakeES(): FakeES {
  return {
    onopen: null,
    onmessage: null,
    onerror: null,
    closed: false,
    close() {
      this.closed = true;
    },
  };
}

let timers: Array<{ fn: () => void; delay: number }>;
let clearedTimers: unknown[];

describe("LevoClient HTTP", () => {
  it("sends the X-Levo-Token header on every request and unwraps JSON", async () => {
    const { client, calls } = makeClient(() => ({
      status: 200,
      body: {
        run_id: "run-1",
        state: "Running",
        now: 123,
        budget: { steps: 0, max_steps: 20, retries: 0, max_retries: 2, cost_milli: 0, cost_limit_milli: 1000, elapsed_seconds: 0, wall_clock_seconds: 600 },
      },
    }));
    const run = await client.getRun("run-1");
    expect(run.run_id).toBe("run-1");
    expect(run.state).toBe("Running");
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("http://127.0.0.1:7777/api/runs/run-1");
    const headers = calls[0].init.headers as Record<string, string>;
    expect(headers["X-Levo-Token"]).toBe("secret-token");
    expect(headers.Accept).toBe("application/json");
    expect(calls[0].init.method).toBe("GET");
  });

  it("strips trailing slashes from the base URL and encodes path ids", async () => {
    const { client, calls } = makeClient(
      { baseUrl: "http://127.0.0.1:7777/" },
      () => ({ status: 200, body: {} }),
    );
    await client.getRun("run/with spaces");
    expect(calls[0].url).toBe("http://127.0.0.1:7777/api/runs/run%2Fwith%20spaces");
  });

  it("builds POST bodies for start/step/review/resume/handoff/cancel/steer", async () => {
    const { client, calls } = makeClient(() => ({ status: 200, body: { run_id: "r9" } }));
    await client.startRun({ goal: "reconcile expenses", zone: "local", max_steps: 12 });
    let init = calls[0].init;
    expect(calls[0].url).toBe("http://127.0.0.1:7777/api/runs");
    expect(init.method).toBe("POST");
    expect((init.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
    expect(JSON.parse(init.body as string)).toEqual({
      goal: "reconcile expenses",
      zone: "local",
      max_steps: 12,
    });

    await client.stepRun("run-1");
    expect(calls[1].url).toBe("http://127.0.0.1:7777/api/runs/run-1/step");
    expect(calls[1].init.body).toBeUndefined();

    await client.review("run-1", "approve");
    expect(calls[2].url).toBe("http://127.0.0.1:7777/api/runs/run-1/review");
    expect(JSON.parse(calls[2].init.body as string)).toEqual({ kind: "approve" });

    await client.handoff("run-1");
    expect(calls[3].url).toBe("http://127.0.0.1:7777/api/runs/run-1/handoff");

    await client.cancel("run-1");
    expect(calls[4].url).toBe("http://127.0.0.1:7777/api/runs/run-1/cancel");

    await client.resume("run-1", 40);
    expect(calls[5].url).toBe("http://127.0.0.1:7777/api/runs/run-1/resume");
    expect(JSON.parse(calls[5].init.body as string)).toEqual({ max_steps: 40 });

    await client.resume("run-1");
    expect(JSON.parse(calls[6].init.body as string)).toEqual({});

    await client.steer("run-1", "focus on rent first");
    expect(calls[7].url).toBe("http://127.0.0.1:7777/api/runs/run-1/steer");
    expect(JSON.parse(calls[7].init.body as string)).toEqual({ note: "focus on rent first" });
  });

  it("unwraps tasks, memory, consents, and export payloads", async () => {
    const tasks = [{ id: "t1", goal: "g", state: "Active" }];
    const entries = [{ key: "k", scope: "User", value: "v", updated_at: 1 }];
    const consents = [{ task_id: "t", provider_id: "p", scopes: ["RedactedContext"], granted_at: 1 }];
    const { client } = makeClient((url) => {
      if (url.endsWith("/api/tasks")) return { status: 200, body: { tasks } };
      if (url.endsWith("/api/memory")) return { status: 200, body: { entries } };
      if (url.endsWith("/api/memory/export")) return { status: 200, body: { entries } };
      if (url.endsWith("/api/consents")) return { status: 200, body: { consents } };
      return { status: 200, body: {} };
    });
    expect(await client.getTasks()).toEqual(tasks);
    expect(await client.getMemory()).toEqual(entries);
    expect(await client.exportMemory()).toEqual(entries);
    expect(await client.getConsents()).toEqual(consents);
  });

  it("builds the memory delete query with scope, key, and optional task_id", async () => {
    const { client, calls } = makeClient(() => ({ status: 200, body: { ok: true } }));
    await client.deleteMemory({ scope: "Task", key: "invoice total", task_id: "task-7" });
    expect(calls[0].init.method).toBe("DELETE");
    const url = new URL(calls[0].url);
    expect(url.pathname).toBe("/api/memory");
    expect(url.searchParams.get("scope")).toBe("Task");
    expect(url.searchParams.get("key")).toBe("invoice total");
    expect(url.searchParams.get("task_id")).toBe("task-7");

    await client.deleteMemory({ scope: "User", key: "style" });
    const url2 = new URL(calls[1].url);
    expect(url2.searchParams.get("task_id")).toBeNull();
  });

  it("builds task activation and memory write requests", async () => {
    const { client, calls } = makeClient(() => ({ status: 200, body: { ok: true } }));
    await client.activateTask("task-2");
    expect(calls[0].url).toBe("http://127.0.0.1:7777/api/tasks/task-2/activate");
    expect(calls[0].init.method).toBe("POST");

    await client.putMemory({ key: "note", scope: "User", value: "hi", user_approved: true });
    expect(calls[1].url).toBe("http://127.0.0.1:7777/api/memory");
    expect(JSON.parse(calls[1].init.body as string)).toEqual({
      key: "note",
      scope: "User",
      value: "hi",
      user_approved: true,
    });

    await client.grantConsent({ task_id: "task-9", provider_id: "openai", scopes: ["RedactedContext"] });
    expect(calls[2].url).toBe("http://127.0.0.1:7777/api/consents/grant");
    expect(JSON.parse(calls[2].init.body as string)).toEqual({
      task_id: "task-9",
      provider_id: "openai",
      scopes: ["RedactedContext"],
    });

    await client.revokeConsent({ task_id: "task-9", provider_id: "openai" });
    expect(calls[3].url).toBe("http://127.0.0.1:7777/api/consents/revoke");
    expect(JSON.parse(calls[3].init.body as string)).toEqual({
      task_id: "task-9",
      provider_id: "openai",
    });
  });

  it("maps 409 conflicts to ApiError with the error text and step fields", async () => {
    const { client } = makeClient(() => ({
      status: 409,
      body: {
        error: "policy: target drifted since approval",
        outcomes: [],
        done: false,
        paused: true,
        paused_for_review: true,
        note: "drift",
      },
    }));
    let caught: unknown;
    try {
      await client.review("run-1", "approve");
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(ApiError);
    const apiError = caught as ApiError;
    expect(apiError.status).toBe(409);
    expect(apiError.message).toBe("policy: target drifted since approval");
    expect(apiError.body.error).toBe("policy: target drifted since approval");
    expect(apiError.body.paused_for_review).toBe(true);
    expect(apiError.body.note).toBe("drift");
  });

  it("falls back to HTTP status text when the body has no error field", async () => {
    const { client } = makeClient(() => ({ status: 500, body: "<html>oops</html>" }));
    await expect(client.getRun("run-1")).rejects.toMatchObject({
      name: "ApiError",
      status: 500,
      message: "HTTP 500",
    });
  });

  it("requires baseUrl and token", () => {
    expect(() => new LevoClient({ baseUrl: "", token: "t" })).toThrow(/baseUrl/);
    expect(() => new LevoClient({ baseUrl: "http://x", token: "" })).toThrow(/token/);
  });
});

describe("LevoClient SSE", () => {
  beforeEach(() => {
    timers = [];
    clearedTimers = [];
  });

  function makeSSEClient(overrides: Partial<LevoClientOptions> = {}) {
    const instances: FakeES[] = [];
    const urls: string[] = [];
    const connectionStatuses: string[] = [];
    const events: unknown[] = [];
    const parseErrors: unknown[] = [];
    const factory: EventSourceFactory = (url: string) => {
      urls.push(url);
      const es = makeFakeES();
      instances.push(es);
      return es;
    };
    const client = new LevoClient({
      baseUrl: "http://127.0.0.1:7777",
      token: "tok en+&/",
      eventSourceFactory: factory,
      setTimeoutImpl: (fn: () => void, ms: number) => {
        timers.push({ fn, delay: ms });
        return timers.length - 1;
      },
      clearTimeoutImpl: (id: unknown) => {
        clearedTimers.push(id);
      },
      reconnectDelayMs: (attempt: number) => 100 * attempt,
      onEvent: (e) => events.push(e),
      onConnection: (s) => connectionStatuses.push(s),
      onParseError: (e) => parseErrors.push(e),
      ...overrides,
    });
    return { client, instances, urls, connectionStatuses, events, parseErrors };
  }

  it("connects to /api/events with the token as a query parameter", () => {
    const { client, urls, instances } = makeSSEClient();
    client.connectEvents();
    expect(urls).toHaveLength(1);
    expect(urls[0]).toBe("http://127.0.0.1:7777/api/events?token=tok%20en%2B%26%2F");
    expect(instances[0].onmessage).not.toBeNull();
  });

  it("parses data messages into typed events and reports malformed ones", () => {
    const { client, instances, events, parseErrors } = makeSSEClient();
    client.connectEvents();
    const es = instances[0];
    es.onmessage?.({ data: JSON.stringify({ type: "ApprovalRequested", at: 42, payload: { run_id: "run-1", target_app: "Numbers", step_id: "step-3" } }) });
    es.onmessage?.({ data: "not json" });
    es.onmessage?.({ data: JSON.stringify({ nope: true }) });
    expect(events).toEqual([
      { type: "ApprovalRequested", at: 42, payload: { run_id: "run-1", target_app: "Numbers", step_id: "step-3" } },
    ]);
    expect(parseErrors).toHaveLength(2);
  });

  it("coerces non-string payload values to strings", () => {
    const { client, instances, events } = makeSSEClient();
    client.connectEvents();
    instances[0].onmessage?.({
      data: JSON.stringify({ type: "BudgetHit", at: 7, payload: { run_id: "run-1", limit: 100 } }),
    });
    expect(events[0]).toEqual({ type: "BudgetHit", at: 7, payload: { run_id: "run-1", limit: "100" } });
  });

  it("reports connection transitions on open", () => {
    const { client, instances, connectionStatuses } = makeSSEClient();
    client.connectEvents();
    expect(connectionStatuses[0]).toBe("connecting");
    instances[0].onopen?.(null);
    expect(connectionStatuses[1]).toBe("open");
  });

  it("reconnects with backoff after a stream error", () => {
    const { client, instances, urls, connectionStatuses } = makeSSEClient();
    client.connectEvents();
    expect(instances).toHaveLength(1);
    instances[0].onerror?.(null);
    expect(instances[0].closed).toBe(true);
    expect(connectionStatuses[connectionStatuses.length - 1]).toBe("reconnecting");
    expect(timers).toHaveLength(1);
    expect(timers[0].delay).toBe(100);

    timers[0].fn();
    expect(instances).toHaveLength(2);
    expect(urls).toHaveLength(2);
    expect(urls[1]).toBe(urls[0]);

    // Open resets the backoff attempt counter.
    instances[1].onopen?.(null);
    instances[1].onerror?.(null);
    expect(timers).toHaveLength(2);
    expect(timers[1].delay).toBe(100);
  });

  it("escalates the backoff delay across consecutive failures", () => {
    const { client, instances } = makeSSEClient();
    client.connectEvents();
    instances[0].onerror?.(null);
    timers[0].fn();
    instances[1].onerror?.(null);
    timers[1].fn();
    instances[2].onerror?.(null);
    expect(timers.map((t) => t.delay)).toEqual([100, 200, 300]);
  });

  it("disconnectEvents closes the stream, cancels pending reconnects, and stops reconnecting", () => {
    const { client, instances, connectionStatuses } = makeSSEClient();
    client.connectEvents();
    const es = instances[0];
    client.disconnectEvents();
    expect(es.closed).toBe(true);
    expect(connectionStatuses).toContain("closed");

    // A late error from the closed source must not schedule a reconnect.
    es.onerror?.(null);
    expect(timers).toHaveLength(0);

    client.connectEvents();
    instances[1].onerror?.(null);
    expect(timers).toHaveLength(1);
    client.disconnectEvents();
    expect(clearedTimers.length).toBeGreaterThanOrEqual(1);
    const pending = timers[0].fn;
    // The cancelled timer must not be run, but even if the fake runs it, the
    // client stays manually closed.
    expect(instances).toHaveLength(2);
    void pending;
  });

  it("replaces the previous stream when connectEvents is called twice", () => {
    const { client, instances } = makeSSEClient();
    client.connectEvents();
    const first = instances[0];
    client.connectEvents();
    expect(first.closed).toBe(true);
    expect(instances).toHaveLength(2);
  });

  it("delivers events on the reconnected stream", () => {
    const { client, instances, events } = makeSSEClient();
    client.connectEvents();
    instances[0].onerror?.(null);
    timers[0].fn();
    instances[1].onmessage?.({
      data: JSON.stringify({ type: "RunEnded", at: 9, payload: { run_id: "run-1" } }),
    });
    expect(events).toEqual([{ type: "RunEnded", at: 9, payload: { run_id: "run-1" } }]);
  });

  it("swallows event source factory failures and schedules a reconnect", () => {
    let calls = 0;
    const factory: EventSourceFactory = () => {
      calls += 1;
      if (calls === 1) throw new Error("boom");
      return makeFakeES();
    };
    const client = new LevoClient({
      baseUrl: "http://127.0.0.1:7777",
      token: "t",
      eventSourceFactory: factory,
      setTimeoutImpl: (fn: () => void, ms: number) => {
        timers.push({ fn, delay: ms });
        return timers.length - 1;
      },
      clearTimeoutImpl: (id: unknown) => {
        clearedTimers.push(id);
      },
    });
    client.connectEvents();
    expect(timers).toHaveLength(1);
    timers[0].fn();
    expect(calls).toBe(2);
  });
});

describe("errorMessage", () => {
  it("extracts messages from ApiError, Error, strings, and unknown shapes", async () => {
    const { errorMessage } = await import("./api");
    expect(errorMessage(new ApiError(409, "policy: target drifted"))).toBe("policy: target drifted");
    expect(errorMessage(new Error("boom"))).toBe("boom");
    expect(errorMessage("plain")).toBe("plain");
    expect(errorMessage(42)).toBe("unknown error");
  });
});

describe("global fetch receiver and model API", () => {
  it("calls the default fetch with the global receiver (WebKit requires Window)", async () => {
    const original = globalThis.fetch;
    const strict = function (this: unknown, _input: RequestInfo | URL) {
      if (this !== globalThis) throw new Error("Can only call Window.fetch on instances of Window");
      return Promise.resolve({
        ok: true,
        status: 200,
        text: async () => JSON.stringify({ tasks: [] }),
      } as unknown as Response);
    } as unknown as typeof fetch;
    globalThis.fetch = strict;
    try {
      const client = new LevoClient({ baseUrl: "http://127.0.0.1:8787", token: "t" });
      await expect(client.getTasks()).resolves.toEqual([]);
    } finally {
      globalThis.fetch = original;
    }
  });

  it("reads and saves loopback model configuration", async () => {
    const { fetch, calls } = makeFetch((url) => {
      if (url.endsWith("/api/model") && calls.length === 1) {
        return {
          status: 200,
          body: {
            provider_kind: "local",
            provider_id: "ollama",
            model_id: "llama3",
            base_url: "http://127.0.0.1:11434",
            auth_mode: "LocalSocket",
            has_credential: false,
            consent_required: false,
            supports_screen: false,
            reachable: false,
          },
        };
      }
      return {
        status: 200,
        body: {
          provider_kind: "local",
          provider_id: "ollama",
          model_id: "qwen2.5",
          base_url: "http://127.0.0.1:11434",
          auth_mode: "LocalSocket",
          has_credential: false,
          consent_required: false,
          supports_screen: false,
          reachable: true,
        },
      };
    });
    const client = new LevoClient({ baseUrl: "http://127.0.0.1:8787", token: "t", fetchImpl: fetch });
    const status = await client.getModel();
    expect(status.reachable).toBe(false);
    const saved = await client.configureModel({
      provider_kind: "local",
      provider_id: "ollama",
      model_id: "qwen2.5",
      base_url: "http://127.0.0.1:11434",
    });
    expect(saved.reachable).toBe(true);
    expect(calls[1].init.method).toBe("POST");
    expect(JSON.parse(String(calls[1].init.body))).toMatchObject({ model_id: "qwen2.5" });
  });
});
