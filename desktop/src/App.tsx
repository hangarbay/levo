import { useCallback, useEffect, useReducer, useRef, useState } from "react";
import { errorMessage, LevoClient } from "./api";
import type { LevoEvent } from "./api";
import { AppShell } from "./components/AppShell";
import { BudgetLine } from "./components/BudgetLine";
import { CommandBar } from "./components/CommandBar";
import type { RunZone } from "./components/CommandBar";
import { ConnectionBar } from "./components/ConnectionBar";
import { ConsentLedger } from "./components/ConsentLedger";
import { MemoryPanel } from "./components/MemoryPanel";
import { OverlayPrompt } from "./components/OverlayPrompt";
import { ModelSetup } from "./components/ModelSetup";
import { PermissionSetup } from "./components/PermissionSetup";
import { ReviewCard } from "./components/ReviewCard";
import { SetupWizard } from "./components/SetupWizard";
import { TaskList } from "./components/TaskList";
import { Timeline } from "./components/Timeline";
import { createInitialState, runBadgeLabel, storeReducer } from "./store";
import { desktopBootstrap } from "./bootstrap";

/** Server event types that should trigger a fresh run fetch. */
const RUN_REFRESH_EVENTS = new Set([
  "TaskStarted",
  "ApprovalRequested",
  "ApprovalGranted",
  "ApprovalDenied",
  "ApprovalExpired",
  "BudgetHit",
  "RunEnded",
  "RunCancelled",
  "Interrupted",
  "ProviderFailed",
]);

const TASK_REFRESH_EVENTS = new Set(["TaskStarted", "RunEnded", "RunCancelled"]);
const CONSENT_REFRESH_EVENTS = new Set(["ConsentRequested", "ConsentGranted", "ConsentRevoked"]);

export default function App() {
  const [state, dispatch] = useReducer(storeReducer, undefined, () => createInitialState());
  const [client, setClient] = useState<LevoClient | null>(null);
  const clientRef = useRef<LevoClient | null>(null);
  const autoConnectTried = useRef(false);
  const [view, setView] = useState<"overlay" | "details">(() => {
    if (typeof window === "undefined") return "overlay";
    return new URLSearchParams(window.location.search).get("view") === "details" ? "details" : "overlay";
  });

  const refreshRun = useCallback(async (c: LevoClient, runId: string) => {
    try {
      const run = await c.getRun(runId);
      dispatch({ type: "runs/fetched", run, receivedAt: Date.now() });
    } catch (err) {
      dispatch({ type: "runs/stepFailed", runId, error: errorMessage(err) });
    }
  }, []);

  const refreshTasks = useCallback(async (c: LevoClient) => {
    try {
      const tasks = await c.getTasks();
      dispatch({ type: "tasks/fetched", tasks });
    } catch (err) {
      dispatch({ type: "tasks/failed", error: errorMessage(err) });
    }
  }, []);

  const refreshConsents = useCallback(async (c: LevoClient) => {
    try {
      const consents = await c.getConsents();
      dispatch({ type: "consents/fetched", consents });
    } catch (err) {
      dispatch({ type: "consents/failed", error: errorMessage(err) });
    }
  }, []);

  const handleEvent = useCallback(
    (c: LevoClient, evt: LevoEvent) => {
      dispatch({ type: "events/received", events: [evt] });
      const runId = evt.payload?.run_id;
      if (RUN_REFRESH_EVENTS.has(evt.type) && runId) void refreshRun(c, runId);
      if (TASK_REFRESH_EVENTS.has(evt.type)) void refreshTasks(c);
      if (CONSENT_REFRESH_EVENTS.has(evt.type)) {
        void refreshConsents(c);
        retryPendingStartRef.current?.(c, evt);
      }
    },
    [refreshConsents, refreshRun, refreshTasks],
  );

  // Clock ticks keep the review countdown drift-corrected against the server.
  useEffect(() => {
    dispatch({ type: "clock/tick", nowMs: Date.now() });
    const interval = window.setInterval(() => {
      dispatch({ type: "clock/tick", nowMs: Date.now() });
    }, 250);
    return () => window.clearInterval(interval);
  }, []);

  const handleConnect = useCallback(
    async (baseUrl: string, token: string) => {
      clientRef.current?.disconnectEvents();
      let next!: LevoClient;
      next = new LevoClient({
        baseUrl,
        token,
        onEvent: (evt) => handleEvent(next, evt),
        onConnection: (status) => {
          dispatch({
            type: "connection/set",
            status: status === "open" ? "connected" : status === "reconnecting" ? "reconnecting" : "connecting",
          });
        },
      });
      clientRef.current = next;
      setClient(next);
      dispatch({ type: "connection/set", baseUrl, token, status: "connecting" });
      try {
        // Validate the connection with a task fetch before opening the stream.
        const tasks = await next.getTasks();
        dispatch({ type: "tasks/fetched", tasks });
      } catch (err) {
        next.disconnectEvents();
        setClient(null);
        dispatch({ type: "connection/set", status: "error", error: errorMessage(err) });
        return;
      }
      // Memory and consent panels are best-effort so a partially available
      // server still yields a usable shell; errors render inside each panel.
      const [memoryRes, consentsRes, permissionsRes, modelRes] = await Promise.allSettled([
        next.getMemory(),
        next.getConsents(),
        next.getPermissions(),
        next.getModel(),
      ]);
      if (memoryRes.status === "fulfilled") {
        dispatch({ type: "memory/fetched", entries: memoryRes.value });
      } else {
        dispatch({ type: "memory/failed", error: errorMessage(memoryRes.reason) });
      }
      if (consentsRes.status === "fulfilled") {
        dispatch({ type: "consents/fetched", consents: consentsRes.value });
      } else {
        dispatch({ type: "consents/failed", error: errorMessage(consentsRes.reason) });
      }
      if (permissionsRes.status === "fulfilled") {
        dispatch({ type: "permissions/fetched", permissions: permissionsRes.value });
      } else {
        dispatch({ type: "permissions/failed", error: errorMessage(permissionsRes.reason) });
      }
      if (modelRes.status === "fulfilled") {
        dispatch({ type: "model/fetched", model: modelRes.value });
      } else {
        dispatch({ type: "model/failed", error: errorMessage(modelRes.reason) });
      }
      next.connectEvents();
      dispatch({ type: "connection/set", status: "connected" });
    },
    [handleEvent],
  );

  const handleDisconnect = useCallback(() => {
    clientRef.current?.disconnectEvents();
    clientRef.current = null;
    setClient(null);
    dispatch({ type: "connection/set", status: "disconnected" });
  }, []);

  // `levo desktop` serves this shell from the local API origin and hands over
  // the per-launch token in the URL fragment; connect without user input.
  useEffect(() => {
    if (autoConnectTried.current) return;
    autoConnectTried.current = true;
    const boot = desktopBootstrap();
    if (!boot) return;
    if (window.history?.replaceState) {
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
    }
    dispatch({
      type: "connection/set",
      baseUrl: boot.baseUrl,
      token: boot.token,
      status: "connecting",
    });
    void handleConnect(boot.baseUrl, boot.token);
  }, [handleConnect]);

  const connected = state.connection.status === "connected";
  const modelReady = state.model?.reachable === true;
  const permissions = state.permissions ?? {};
  const permissionsReady =
    permissions["accessibility"] === "granted" && permissions["screen-recording"] === "granted";
  const setupReady = connected && modelReady && permissionsReady;
  const [wizardOpen, setWizardOpen] = useState(() => desktopBootstrap() === null);
  const [runBusy, setRunBusy] = useState<string | null>(null);
  const [prompt, setPrompt] = useState("");
  const wizardAutoChecked = useRef(false);

  useEffect(() => {
    if (wizardAutoChecked.current) return;
    if (state.connection.status === "connected" || state.connection.status === "error") {
      wizardAutoChecked.current = true;
      if (!setupReady) setWizardOpen(true);
    }
  }, [state.connection.status, setupReady]);

  const activeRun = state.activeRunId ? state.runs[state.activeRunId] : null;
  const activeRunLive =
    activeRun !== null && activeRun.state !== "Ended" && activeRun.state !== "Cancelled";
  const commandMode = !client || !setupReady ? "disabled" : activeRunLive ? "steer" : "run";
  const reviewVisible = Boolean(
    client && activeRun && (state.reviewState.phase !== "none" || activeRun.review),
  );
  const consentRequest = state.consentRequests[0] ?? null;
  const overlayExpanded = wizardOpen || reviewVisible || consentRequest !== null;
  const promptLong = prompt.includes("\n") || prompt.length > 90;
  const overlayStatus = !client
    ? "Connect"
    : !setupReady
      ? "Setup needed"
      : activeRunLive
        ? runBadgeLabel(state.reviewState.phase, activeRun?.state)
        : activeRun?.result
          ? "Result ready"
          : "Ready";
  const overlayStatusTone = !client
    ? "idle"
    : !setupReady
      ? "error"
      : activeRunLive || runBusy !== null
        ? "working"
        : "ready";
  const setWindowMode = useCallback(
    async (mode: "overlay" | "composer" | "expanded" | "details") => {
      try {
        await clientRef.current?.setWindowMode(mode);
        return null;
      } catch (err) {
        return err instanceof Error ? err : new Error(String(err));
      }
    },
    [],
  );
  // On native windows, the backend shows/hides the matching window. In the
  // browser fallback, fall back to switching the same document's view.
  const openDetails = useCallback(async () => {
    if (await setWindowMode("details")) setView("details");
  }, [setWindowMode]);
  const showOverlay = useCallback(async () => {
    if (await setWindowMode("overlay")) setView("overlay");
  }, [setWindowMode]);
  useEffect(() => {
    if (view !== "overlay") return;
    void setWindowMode(overlayExpanded ? "expanded" : promptLong ? "composer" : "overlay");
  }, [view, overlayExpanded, promptLong, setWindowMode, client]);
  const submitCommand = () => {
    const text = prompt.trim();
    if (text === "") return;
    if (commandMode === "steer") {
      void steerRun(text);
    } else if (commandMode === "run") {
      void startRun(text);
    }
  };

  // ---- run controls (start / step / steer) -------------------------------

  const [runZone, setRunZone] = useState<RunZone>("local");
  const [includeScreen, setIncludeScreen] = useState(false);
  useEffect(() => {
    setRunZone(state.model?.consent_required ? "cloud" : "local");
  }, [state.model?.provider_kind, state.model?.consent_required]);
  useEffect(() => {
    if (state.model?.supports_screen) setIncludeScreen(true);
  }, [state.model?.supports_screen]);
  const pendingCloudTaskRef = useRef<{ goal: string; taskId: string } | null>(null);
  type PendingStart = { goal: string; taskId: string; zone: RunZone; includeScreen: boolean; providerId?: string };
  const pendingStartRef = useRef<PendingStart | null>(null);
  const retryPendingStartRef = useRef<((c: LevoClient, evt: LevoEvent) => void) | null>(null);

  const runUntilPause = async (c: LevoClient, runId: string) => {
    // SkyDive-style behavior: a submitted prompt runs automatically until the
    // model says it is done or Levo pauses for review/budget/error.
    for (let i = 0; i < 64; i++) {
      if (clientRef.current !== c) return;
      try {
        const result = await c.stepRun(runId);
        dispatch({ type: "runs/stepSucceeded", runId, result });
        await refreshRun(c, runId);
        if (result.done || result.paused) return;
      } catch (err) {
        dispatch({ type: "runs/stepFailed", runId, error: errorMessage(err) });
        return;
      }
    }
  };

  const submitRun = async (goalText: string, opts?: { taskId?: string; zone?: RunZone; includeScreen?: boolean }) => {
    if (!client || !goalText.trim() || runBusy) return;
    const zone = opts?.zone ?? runZone;
    const wantScreen = opts?.includeScreen ?? includeScreen;
    setRunBusy("start");
    let taskID = opts?.taskId;
    if (zone === "cloud" && !taskID) {
      // Per-task consent: reuse the pending task id until this cloud run
      // starts, so granting consent and clicking Run again targets the same
      // task. Nothing is sent until the user grants consent.
      if (pendingCloudTaskRef.current?.goal === goalText) {
        taskID = pendingCloudTaskRef.current.taskId;
      } else {
        taskID = window.crypto?.randomUUID?.() ?? `cloud-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
        pendingCloudTaskRef.current = { goal: goalText, taskId: taskID };
      }
    }
    try {
      const res = await client.startRun({
        goal: goalText.trim(),
        zone,
        ...(zone === "cloud" ? { task_id: taskID } : {}),
        screen_frames: wantScreen,
      });
      pendingCloudTaskRef.current = null;
      pendingStartRef.current = null;
      dispatch({ type: "runs/started", runId: res.run_id });
      setPrompt("");
      await refreshRun(client, res.run_id);
      await runUntilPause(client, res.run_id);
    } catch (err) {
      const message = errorMessage(err);
      if (zone === "cloud" && /consent required/i.test(message) && taskID) {
        pendingStartRef.current = {
          goal: goalText.trim(), taskId: taskID, zone, includeScreen: wantScreen,
          providerId: state.model?.provider_id,
        };
      } else {
        pendingCloudTaskRef.current = null;
        pendingStartRef.current = null;
      }
      dispatch({ type: "runs/commandFailed", runId: "", command: "start", error: message });
    } finally {
      setRunBusy(null);
    }
  };

  const startRun = (goalText: string) => submitRun(goalText);

  // After the user grants the per-task consent for the refused Cloud start,
  // resume the exact pending submission without requiring another click.
  retryPendingStartRef.current = (_c, evt) => {
    const pending = pendingStartRef.current;
    if (!pending || evt.type !== "ConsentGranted") return;
    if (evt.payload?.task_id !== pending.taskId) return;
    if (pending.providerId && evt.payload?.provider_id && evt.payload.provider_id !== pending.providerId) return;
    pendingStartRef.current = null;
    void submitRun(pending.goal, {
      taskId: pending.taskId, zone: pending.zone, includeScreen: pending.includeScreen,
    });
  };

  const stepRun = async () => {
    if (!client || !state.activeRunId || runBusy) return;
    const runId = state.activeRunId;
    setRunBusy("step");
    try {
      const result = await client.stepRun(runId);
      dispatch({ type: "runs/stepSucceeded", runId, result });
      await refreshRun(client, runId);
    } catch (err) {
      dispatch({ type: "runs/stepFailed", runId, error: errorMessage(err) });
    } finally {
      setRunBusy(null);
    }
  };

  const steerRun = async (note: string) => {
    if (!client || !state.activeRunId || !note.trim() || runBusy) return;
    const runId = state.activeRunId;
    setRunBusy("steer");
    try {
      const res = await client.steer(runId, note.trim());
      dispatch({ type: "runs/commandSucceeded", runId, command: "steer", status: res.status });
      setPrompt("");
    } catch (err) {
      dispatch({ type: "runs/commandFailed", runId, command: "steer", error: errorMessage(err) });
    } finally {
      setRunBusy(null);
    }
  };

  const runHandoff = async () => {
    if (!client || !state.activeRunId || runBusy) return;
    const runId = state.activeRunId;
    setRunBusy("handoff");
    try {
      const res = await client.handoff(runId);
      dispatch({ type: "runs/commandSucceeded", runId, command: "handoff", status: res.status });
    } catch (err) {
      dispatch({ type: "runs/commandFailed", runId, command: "handoff", error: errorMessage(err) });
    } finally {
      setRunBusy(null);
    }
  };

  const runStop = async () => {
    if (!client || !state.activeRunId || runBusy) return;
    const runId = state.activeRunId;
    setRunBusy("cancel");
    try {
      const res = await client.cancel(runId);
      dispatch({ type: "runs/commandSucceeded", runId, command: "cancel", status: res.status });
    } catch (err) {
      dispatch({ type: "runs/commandFailed", runId, command: "cancel", error: errorMessage(err) });
    } finally {
      setRunBusy(null);
    }
  };

  const nowMs = state.nowMs > 0 ? state.nowMs : Date.now();
  const liveMessage =
    state.reviewState.phase === "pending"
      ? "Paused — review. Approval required."
      : state.reviewState.phase === "expired"
        ? "Paused — review expired. Nothing was approved."
        : state.connection.status === "connected"
          ? "Connected."
          : "";

  const grantOverlayConsent = async (request: typeof consentRequest) => {
    if (!client || !request) return;
    try {
      await client.grantConsent({
        task_id: request.task_id, provider_id: request.provider_id, scopes: request.scopes,
      });
      dispatch({
        type: "consents/granted", task_id: request.task_id, provider_id: request.provider_id,
        scopes: request.scopes, at: Math.floor(Date.now() / 1000),
      });
    } catch (err) {
      dispatch({ type: "consents/failed", error: errorMessage(err) });
    }
  };

  const denyOverlayConsent = (request: typeof consentRequest) => {
    if (!request) return;
    dispatch({
      type: "consentRequest/denied", task_id: request.task_id, provider_id: request.provider_id,
    });
  };

  const reviewNode =
    client && activeRun && reviewVisible ? (
      <ReviewCard client={client} run={activeRun} reviewState={state.reviewState} dispatch={dispatch} nowMs={nowMs} />
    ) : null;

  const runPanel = (
    <>
      {!client && <p className="muted">Connect to the Levo server to start and review runs.</p>}
      {client && activeRun && (
        <div className="run-controls" data-testid="run-controls">
          <span className={`badge badge-run`} data-testid="run-state-badge">
            {runBadgeLabel(state.reviewState.phase, activeRun.state)}
          </span>
          <code className="run-id">{activeRun.runId}</code>
          <button type="button" className="btn small" data-testid="run-step" onClick={() => void stepRun()} disabled={runBusy !== null}>
            Step
          </button>
          {activeRunLive && (
            <>
              <button
                type="button"
                className="btn small"
                data-testid="run-handoff"
                onClick={() => void runHandoff()}
                disabled={runBusy !== null}
                title="Take over manually; invalidates unconsumed tokens"
              >
                Hand off
              </button>
              <button
                type="button"
                className="btn small danger-ghost"
                data-testid="run-stop"
                onClick={() => void runStop()}
                disabled={runBusy !== null}
                title="Stop the run; invalidates unconsumed tokens"
              >
                Stop
              </button>
            </>
          )}
        </div>
      )}
      {client && activeRun?.result && (
        <div className="review-card run-result" data-testid="run-result">
          <b>Result</b>
          <pre>{activeRun.result}</pre>
        </div>
      )}
      {client && activeRun && <ReviewCard client={client} run={activeRun} reviewState={state.reviewState} dispatch={dispatch} nowMs={nowMs} />}
      {client && !activeRun && (
        <div className="review-card review-card-empty" data-testid="review-card">
          <p className="muted">No active run.</p>
        </div>
      )}
      {client && activeRun && (
        <BudgetLine runId={activeRun.runId} budget={activeRun.budget} client={client} dispatch={dispatch} />
      )}
    </>
  );

  const timelinePanel = <Timeline entries={state.timeline} />;

  const tasksPanel = client ? (
    <TaskList tasks={state.tasks} error={state.tasksError} client={client} dispatch={dispatch} />
  ) : (
    <p className="muted">Tasks appear once connected.</p>
  );

  const consentsPanel = client ? (
    <ConsentLedger
      consents={state.consents}
      requests={state.consentRequests}
      error={state.consentsError}
      client={client}
      dispatch={dispatch}
    />
  ) : (
    <p className="muted">Consents appear once connected.</p>
  );

  const memoryPanel = client ? (
    <MemoryPanel entries={state.memory} error={state.memoryError} client={client} dispatch={dispatch} />
  ) : (
    <p className="muted">Memory appears once connected.</p>
  );

  const connectionNode = (
    <ConnectionBar
      status={state.connection.status}
      error={state.connection.error}
      defaultBaseUrl={state.connection.baseUrl}
      defaultToken={state.connection.token}
      onConnect={(baseUrl, token) => void handleConnect(baseUrl, token)}
      onDisconnect={handleDisconnect}
    />
  );

  const modelPanel = client ? (
    <ModelSetup model={state.model} error={state.modelError} client={client} dispatch={dispatch} />
  ) : (
    <p className="muted">Connect to Levo first to configure a model.</p>
  );

  const permissionPanel = client ? (
    <PermissionSetup
      permissions={state.permissions ?? {}}
      permissionsError={state.permissionsError}
      permissionRequests={state.permissionRequests}
      client={client}
      dispatch={dispatch}
    />
  ) : (
    <p className="muted">Connect to Levo first to check permissions.</p>
  );

  const commandBar = (
    <CommandBar
      value={prompt}
      onChange={setPrompt}
      onSubmit={submitCommand}
      mode={commandMode}
      privacyLabel={runZone === "cloud" ? "Cloud" : "On-device"}
      includeScreen={includeScreen}
      onIncludeScreen={setIncludeScreen}
      screenSupported={state.model?.supports_screen === true}
      busy={runBusy !== null}
      setupReady={setupReady}
      onOpenSetup={() => setWizardOpen(true)}
    />
  );

  const overlayPrompt = (
    <OverlayPrompt
      value={prompt}
      onChange={setPrompt}
      onSubmit={submitCommand}
      onStop={activeRunLive ? () => void runStop() : undefined}
      mode={commandMode}
      privacyLabel={runZone === "cloud" ? "Cloud" : "On-device"}
      includeScreen={includeScreen}
      onIncludeScreen={setIncludeScreen}
      screenSupported={state.model?.supports_screen === true}
      busy={runBusy !== null}
      setupReady={setupReady}
      statusLabel={overlayStatus}
      statusTone={overlayStatusTone as "idle" | "working" | "error" | "ready"}
      statusDetail={activeRun ? `run ${activeRun.runId.slice(-6)}` : undefined}
      error={state.connection.error ?? state.modelError ?? state.tasksError}
      result={activeRun?.result}
      reviewNode={reviewNode}
      consentRequest={consentRequest}
      onGrantConsent={grantOverlayConsent}
      onDenyConsent={denyOverlayConsent}
      onOpenDetails={openDetails}
      onOpenSetup={() => setWizardOpen(true)}
      onVoiceDraft={setPrompt}
      onVoiceFinal={(text) => {
        setPrompt(text);
        if (commandMode !== "disabled") submitCommand();
      }}
    />
  );

  if (view === "overlay") {
    return (
      <>
        {overlayPrompt}
        <SetupWizard
          open={wizardOpen}
          onClose={() => setWizardOpen(false)}
          connectionStatus={state.connection.status}
          connected={connected}
          modelReady={modelReady}
          permissionsReady={permissionsReady}
          connectionNode={connectionNode}
          modelNode={modelPanel}
          permissionNode={permissionPanel}
        />
      </>
    );
  }

  return (
    <>
      <AppShell
        commandBar={commandBar}
        onOpenSetup={() => setWizardOpen(true)}
        onShowOverlay={showOverlay}
        setupReady={setupReady}
        runPanel={runPanel}
        timelinePanel={timelinePanel}
        tasksPanel={tasksPanel}
        consentsPanel={consentsPanel}
        memoryPanel={memoryPanel}
        connectionStatus={state.connection.status}
        liveMessage={liveMessage}
      />
      <SetupWizard
        open={wizardOpen}
        onClose={() => setWizardOpen(false)}
        connectionStatus={state.connection.status}
        connected={connected}
        modelReady={modelReady}
        permissionsReady={permissionsReady}
        connectionNode={connectionNode}
        modelNode={modelPanel}
        permissionNode={permissionPanel}
      />
    </>
  );
}
