import { hooks, isOverviewInteracting, state, uiFlags } from "./state.js";
import { setConnState, showToast } from "./dom.js";

export async function api(method, path, body = undefined) {
  const headers = { "X-Hub-UI": "1" };
  const opts = { method, headers, credentials: "same-origin" };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetch(path, opts);
  const text = await resp.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch { data = { error: text }; }
  }
  if (!resp.ok) {
    const err = new Error((data && data.error) || `HTTP ${resp.status}`);
    err.status = resp.status;
    throw err;
  }
  return data;
}

export function stopSSE() {
  if (state.sse) {
    state.sse.close();
    state.sse = null;
  }
  setConnState("", "Disconnected");
}

export function startSSE() {
  stopSSE();
  setConnState("warn", "Connecting…");
  const es = new EventSource("/api/events");
  state.sse = es;

  es.addEventListener("open", () => setConnState("live", "Live"));
  es.addEventListener("error", () => {
    setConnState("warn", "Reconnecting…");
    api("GET", "/api/session")
      .then((sess) => {
        if (!sess.authenticated) {
          state.session = sess;
          if (hooks.showLogin) hooks.showLogin(Boolean(sess.passwordConfigured));
        }
      })
      .catch(() => {});
  });

  es.addEventListener("snapshot", (ev) => {
    try {
      const snap = JSON.parse(ev.data);
      state.modules = snap.modules || [];
      state.loadErrors = snap.loadErrors || [];
      state.automations = snap.automations || { scenes: [], schedules: [], rules: [] };
      state.activeRuns = snap.activeRuns || [];
      state.ui = snap.ui || { modules: {} };
      setConnState("live", "Live");
      if (hooks.renderNav) hooks.renderNav();
      if (!state.tab.startsWith("app:") && !(state.tab === "automations" && state.editingAuto)) {
        if (hooks.renderView) hooks.renderView();
      }
    } catch { /* ignore malformed frame */ }
  });

  es.addEventListener("module_status", (ev) => {
    try {
      const modSnap = JSON.parse(ev.data);
      const idx = state.modules.findIndex((m) => m.config.id === modSnap.config.id);
      if (idx >= 0) state.modules[idx] = modSnap;
      else state.modules.push(modSnap);
      if (state.tab === "overview" || state.tab === "system" || (state.tab === "automations" && !state.editingAuto)) {
        if (hooks.renderView) hooks.renderView();
      }
    } catch { /* ignore */ }
  });

  es.addEventListener("state", (ev) => {
    try {
      const delta = JSON.parse(ev.data);
      const mod = state.modules.find((m) => m.config.id === delta.moduleId);
      if (!mod) return;
      mod.state = delta.state || mod.state;
      if (delta.history) mod.history = delta.history;
      mod.online = true;
      if (state.tab === "overview") {
        if (isOverviewInteracting()) uiFlags.pendingOverviewRender = true;
        else if (hooks.renderView) hooks.renderView();
      }
    } catch { /* ignore */ }
  });

  es.addEventListener("scene_run", (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      const run = msg.run;
      if (!run || !run.sceneId) return;
      state.activeRuns = state.activeRuns.filter((r) => r.sceneId !== run.sceneId);
      if (msg.status === "started" || msg.status === "progress") state.activeRuns.push(run);
      if (msg.stepError) showToast(`${run.sceneName || run.sceneId}: ${msg.stepError}`, "warn");
      if (state.tab === "overview") {
        if (isOverviewInteracting()) uiFlags.pendingOverviewRender = true;
        else if (hooks.renderOverview) hooks.renderOverview();
      } else if (state.tab === "automations" && !state.editingAuto) {
        if (hooks.renderAutomations) hooks.renderAutomations();
      }
    } catch { /* ignore */ }
  });
}

export async function sendCommand(moduleId, entityId, value) {
  try {
    const body = value === undefined ? { entity: entityId } : { entity: entityId, value };
    const res = await api("POST", `/api/modules/${encodeURIComponent(moduleId)}/command`, body);
    if (!res.ok || res.outcome === "queued" || res.outcome === "rejected" || res.outcome === "offline") {
      const msg = res.reason ? `${res.outcome}: ${res.reason}` : res.outcome;
      showToast(msg, res.outcome !== "queued");
    }
  } catch (err) {
    showToast(err.message, true);
  }
}

export async function saveAutomations(nextAuto) {
  try {
    const saved = await api("PUT", "/api/automations", nextAuto);
    state.automations = saved;
    state.editingAuto = null;
    if (hooks.renderAutomations) hooks.renderAutomations();
  } catch (err) {
    showToast(err.message, true);
  }
}

export async function runScene(sceneId) {
  try {
    await api("POST", `/api/scenes/${encodeURIComponent(sceneId)}/run`);
  } catch (err) {
    showToast(err.message, true);
  }
}

export async function cancelScene(sceneId) {
  try {
    await api("DELETE", `/api/scenes/${encodeURIComponent(sceneId)}/run`);
  } catch (err) {
    showToast(err.message, true);
  }
}

export async function cancelAllScenes() {
  try {
    await api("DELETE", "/api/automations/runs");
  } catch (err) {
    showToast(err.message, true);
  }
}

export async function fetchAudit() {
  try {
    const resp = await api("GET", "/api/audit?limit=60");
    state.audit = (resp.events || []).slice().reverse();
  } catch {
    state.audit = [];
  }
}
