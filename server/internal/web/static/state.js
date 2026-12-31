export const state = {
  session: null,
  tab: "overview",
  modules: [],
  loadErrors: [],
  automations: { scenes: [], schedules: [], rules: [] },
  activeRuns: [],
  autoTab: "scenes",
  editingAuto: null,
  ui: { modules: {} },
  audit: [],
  expanded: new Set(),
  openEnumTray: new Map(),
  openColorEdit: new Map(),
  sse: null,
  activeAppUnmount: null,
  activeAppCssId: null,
  toastTimer: null,
};

export const uiFlags = {
  activePointerControl: false,
  pendingOverviewRender: false,
  activeDrillClose: null,
};

export const hooks = {
  renderOverview: null,
  renderAutomations: null,
  renderNav: null,
  renderView: null,
  switchTab: null,
  showLogin: null,
  showShell: null,
};

export const loginView = document.getElementById("login-view");
export const loginForm = document.getElementById("login-form");
export const loginPassword = document.getElementById("login-password");
export const loginSubmit = document.getElementById("login-submit");
export const loginStatus = document.getElementById("login-status");
export const shellView = document.getElementById("shell-view");
export const topNav = document.getElementById("top-nav");
export const bottomNav = document.getElementById("bottom-nav");
export const viewRoot = document.getElementById("view-root");
export const connDot = document.getElementById("conn-dot");
export const logoutBtn = document.getElementById("logout-btn");
export const toastEl = document.getElementById("toast");

document.addEventListener("pointerdown", (ev) => {
  if (uiFlags.activeDrillClose) uiFlags.activeDrillClose(ev);
});

export function isOverviewInteracting() {
  if (uiFlags.activePointerControl) return true;
  const ae = document.activeElement;
  if (!ae || !viewRoot.contains(ae)) return false;
  if (ae.tagName === "SELECT") return true;
  if (ae.tagName === "INPUT" && ae.type !== "checkbox" && ae.type !== "button") return true;
  return false;
}

export function flushPendingRender() {
  if (uiFlags.pendingOverviewRender && state.tab === "overview" && !isOverviewInteracting()) {
    uiFlags.pendingOverviewRender = false;
    if (hooks.renderOverview) hooks.renderOverview();
  }
}

for (const evName of ["pointerup", "pointercancel", "touchend"]) {
  window.addEventListener(evName, () => {
    if (uiFlags.activePointerControl) {
      uiFlags.activePointerControl = false;
      setTimeout(flushPendingRender, 0);
    }
  });
}

export function appModules() {
  return state.modules.filter((m) => m.config.class === "app" && m.config.enabled);
}

export function navItems() {
  const items = [
    { id: "overview", label: "Overview" },
    { id: "automations", label: "Automations" },
  ];
  for (const m of appModules()) {
    items.push({ id: `app:${m.config.id}`, label: m.config.name || m.manifest?.name || m.config.id });
  }
  items.push({ id: "system", label: "System" });
  return items;
}
