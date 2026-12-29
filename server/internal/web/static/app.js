const state = {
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

let activePointerControl = false;
let pendingOverviewRender = false;
let activeDrillClose = null;

document.addEventListener("pointerdown", (ev) => {
  if (activeDrillClose) activeDrillClose(ev);
});

function isOverviewInteracting() {
  if (activePointerControl) return true;
  const ae = document.activeElement;
  if (!ae || !viewRoot.contains(ae)) return false;
  if (ae.tagName === "SELECT") return true;
  if (ae.tagName === "INPUT" && ae.type !== "checkbox" && ae.type !== "button") return true;
  return false;
}

function flushPendingRender() {
  if (pendingOverviewRender && state.tab === "overview" && !isOverviewInteracting()) {
    pendingOverviewRender = false;
    renderOverview();
  }
}

for (const evName of ["pointerup", "pointercancel", "touchend"]) {
  window.addEventListener(evName, () => {
    if (activePointerControl) {
      activePointerControl = false;
      setTimeout(flushPendingRender, 0);
    }
  });
}

const loginView = document.getElementById("login-view");
const loginForm = document.getElementById("login-form");
const loginPassword = document.getElementById("login-password");
const loginSubmit = document.getElementById("login-submit");
const loginStatus = document.getElementById("login-status");
const shellView = document.getElementById("shell-view");
const topNav = document.getElementById("top-nav");
const bottomNav = document.getElementById("bottom-nav");
const viewRoot = document.getElementById("view-root");
const connDot = document.getElementById("conn-dot");
const logoutBtn = document.getElementById("logout-btn");
const toastEl = document.getElementById("toast");

function el(tag, attrs = {}, children = []) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === null || v === undefined || v === false) continue;
    if (k === "class") node.className = v;
    else if (k === "text") node.textContent = v;
    else if (k.startsWith("on") && typeof v === "function") node.addEventListener(k.slice(2), v);
    else if (k === "checked" || k === "disabled" || k === "selected" || k === "value") node[k] = v;
    else node.setAttribute(k, String(v));
  }
  for (const ch of Array.isArray(children) ? children : [children]) {
    if (ch === null || ch === undefined || ch === false) continue;
    node.appendChild(typeof ch === "string" ? document.createTextNode(ch) : ch);
  }
  return node;
}

function showToast(msg, tone = "") {
  const mode = tone === true ? "error" : (tone || "");
  toastEl.textContent = msg;
  toastEl.classList.toggle("error", mode === "error");
  toastEl.classList.toggle("warn", mode === "warn");
  toastEl.classList.remove("hidden");
  clearTimeout(state.toastTimer);
  state.toastTimer = setTimeout(() => toastEl.classList.add("hidden"), 3200);
}

async function api(method, path, body = undefined) {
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

function setConnState(mode, title) {
  connDot.className = `conn-dot${mode ? " " + mode : ""}`;
  connDot.title = title;
}

function showLogin(passwordConfigured, msg = "") {
  stopSSE();
  unmountActiveApp();
  shellView.classList.add("hidden");
  loginView.classList.remove("hidden");
  loginPassword.value = "";
  loginPassword.disabled = !passwordConfigured;
  loginSubmit.disabled = !passwordConfigured;
  if (!passwordConfigured) {
    loginStatus.textContent = "Admin password not configured (run: hub password set)";
    loginStatus.classList.remove("hidden");
  } else if (msg) {
    loginStatus.textContent = msg;
    loginStatus.classList.remove("hidden");
  } else {
    loginStatus.classList.add("hidden");
  }
}

function showShell() {
  loginView.classList.add("hidden");
  shellView.classList.remove("hidden");
  logoutBtn.classList.toggle("hidden", state.session?.tier !== "session");
  startSSE();
}

function stopSSE() {
  if (state.sse) {
    state.sse.close();
    state.sse = null;
  }
  setConnState("", "Disconnected");
}

function startSSE() {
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
          showLogin(Boolean(sess.passwordConfigured));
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
      renderNav();
      if (!state.tab.startsWith("app:") && !(state.tab === "automations" && state.editingAuto)) renderView();    
    } catch { /* ignore malformed frame */ }
  });

  es.addEventListener("module_status", (ev) => {
    try {
      const modSnap = JSON.parse(ev.data);
      const idx = state.modules.findIndex((m) => m.config.id === modSnap.config.id);
      if (idx >= 0) state.modules[idx] = modSnap;
      else state.modules.push(modSnap);
      if (state.tab === "overview" || state.tab === "system") renderView();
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
        if (isOverviewInteracting()) pendingOverviewRender = true;
        else renderView();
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
      if (msg.stepError) showToast(`${run.sceneName || run.sceneId}: ${msg.stepError}`, "warn")
      if (state.tab === "overview") {
        if (isOverviewInteracting()) pendingOverviewRender = true;
        else renderOverview();
      } else if (state.tab === "automations" && !state.editingAuto) {
        renderAutomations();
      }
    } catch { /* ignore */ }
  });
}

function appModules() {
  return state.modules.filter((m) => m.config.class === "app" && m.config.enabled);
}

function navItems() {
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

function switchTab(id) {
  if (state.tab === id) return;
  unmountActiveApp();
  state.tab = id;
  renderNav();
  if (id === "system") fetchAudit().then(() => renderView());
  else renderView();
}

function renderNav() {
  const items = navItems();
  const build = () =>
    items.map((it) =>
      el("button", {
        type: "button",
        class: `nav-btn${state.tab === it.id ? " active" : ""}`,
        text: it.label,
        onclick: () => switchTab(it.id),
      })
    );
  topNav.replaceChildren(...build());
  bottomNav.replaceChildren(...build());
}

function unmountActiveApp() {
  if (state.activeAppUnmount) {
    try { state.activeAppUnmount(); } catch { /* ignore */ }
    state.activeAppUnmount = null;
  }
  if (state.activeAppCssId) {
    const link = document.querySelector(`link[data-hub-app-css="${state.activeAppCssId}"]`);
    if (link) link.remove();
    state.activeAppCssId = null;
  }
  viewRoot.classList.remove("app-mode");
}

function renderView() {
  if (state.tab.startsWith("app:")) {
    renderAppTab(state.tab.slice(4));
    return;
  }
  viewRoot.classList.remove("app-mode");
  if (state.tab === "overview") renderOverview();
  else if (state.tab === "automations") renderAutomations();
  else if (state.tab === "system") renderSystem();
}

async function sendCommand(moduleId, entityId, value) {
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

function isEntityVisible(ent, values) {
  if (!ent.visibleWhen) return true;
  const cur = values ? values[ent.visibleWhen.entity] : undefined;
  if (ent.visibleWhen.eq !== undefined) return cur === ent.visibleWhen.eq;
  if (ent.visibleWhen.neq !== undefined) return cur !== ent.visibleWhen.neq;
  return true;
}

function formatNumber(ent, val) {
  if (typeof val !== "number") return val ?? "—";
  const txt = ent.precision !== undefined ? val.toFixed(ent.precision) : String(Math.round(val * 100) / 100);
  return ent.unit ? `${txt} ${ent.unit}` : txt;
}

function buildSparkline(samples) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "sparkline");
  svg.setAttribute("viewBox", "0 0 120 28");
  svg.setAttribute("preserveAspectRatio", "none");
  if (!samples || samples.length < 2) return svg;
  let min = Infinity, max = -Infinity;
  for (const s of samples) {
    if (s.v < min) min = s.v;
    if (s.v > max) max = s.v;
  }
  const span = max - min || 1;
  const pts = samples.map((s, i) => {
    const x = (i / (samples.length - 1)) * 120;
    const y = 25 - ((s.v - min) / span) * 22;
    return `${x.toFixed(1)},${y.toFixed(1)}`;
  });
  const poly = document.createElementNS(ns, "polyline");
  poly.setAttribute("fill", "none");
  poly.setAttribute("stroke", "#9bb0d4");
  poly.setAttribute("stroke-width", "1.6");
  poly.setAttribute("points", pts.join(" "));
  svg.appendChild(poly);
  return svg;
}

const DEFAULT_COLOR_SWATCHES = [
  { hex: "#ffb366", label: "Warm" },
  { hex: "#ffffff", label: "White" },
  { hex: "#ff2a1a", label: "Red" },
  { hex: "#ff6a00", label: "Amber" },
  { hex: "#18e048", label: "Green" },
  { hex: "#00d4ff", label: "Cyan" },
  { hex: "#2060ff", label: "Blue" },
  { hex: "#a028ff", label: "Purple" },
];

function loadColorSwatches(key) {
  const defaults = DEFAULT_COLOR_SWATCHES.map((sw) => sw.hex);
  try {
    const raw = localStorage.getItem(`hub.swatches.${key}`);
    if (!raw) return defaults;
    const parsed = JSON.parse(raw);
    if (
      Array.isArray(parsed) &&
      parsed.length === DEFAULT_COLOR_SWATCHES.length &&
      parsed.every((c) => typeof c === "string" && /^#[0-9a-fA-F]{6}$/.test(c))
    ) {
      return parsed.map((c) => c.toLowerCase());
    }
  } catch { /* ignore storage errors */ }
  return defaults;
}

function saveColorSwatches(key, list) {
  try {
    localStorage.setItem(`hub.swatches.${key}`, JSON.stringify(list));
  } catch { /* ignore storage errors */ }
}

function clearModuleColorEdit(modId) {
  const prefix = `${modId}:`;
  for (const k of state.openColorEdit.keys()) {
    if (k.startsWith(prefix)) state.openColorEdit.delete(k);
  }
}

function rgbHexToHS(hex) {
  if (typeof hex !== "string" || !/^#[0-9a-fA-F]{6}$/.test(hex)) return { h: 210, s: 60 };
  const r = parseInt(hex.slice(1, 3), 16) / 255;
  const g = parseInt(hex.slice(3, 5), 16) / 255;
  const b = parseInt(hex.slice(5, 7), 16) / 255;
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  const d = max - min;
  if (d === 0) return { h: 0, s: 0 };
  let h = 0;
  if (max === r) h = ((g - b) / d) % 6;
  else if (max === g) h = (b - r) / d + 2;
  else h = (r - g) / d + 4;
  h = Math.round(h * 60);
  if (h < 0) h += 360;
  const s = max === 0 ? 0 : Math.round((d / max) * 100);
  return { h, s };
}

function hsToRgbHex(h, s) {
  const sat = Math.max(0, Math.min(100, s)) / 100;
  const hue = ((h % 360) + 360) % 360;
  const c = sat;
  const x = c * (1 - Math.abs(((hue / 60) % 2) - 1));
  const m = 1 - c;
  let r1 = 0, g1 = 0, b1 = 0;
  if (hue < 60) [r1, g1, b1] = [c, x, 0];
  else if (hue < 120) [r1, g1, b1] = [x, c, 0];
  else if (hue < 180) [r1, g1, b1] = [0, c, x];
  else if (hue < 240) [r1, g1, b1] = [0, x, c];
  else if (hue < 300) [r1, g1, b1] = [x, 0, c];
  else [r1, g1, b1] = [c, 0, x];
  const toHex = (v) => Math.round((v + m) * 255).toString(16).padStart(2, "0");
  return `#${toHex(r1)}${toHex(g1)}${toHex(b1)}`;
}

function buildToggle(checked, disabled, onChange) {
  const input = el("input", {
    type: "checkbox",
    checked: Boolean(checked),
    disabled,
    onchange: () => onChange(input.checked),
  });
  return el("label", { class: "switch" }, [input, el("span", { class: "switch-track" })]);
}

function buildEntity(mod, ent, isHeader = false) {
  const values = mod.state?.values || {};
  const val = values[ent.id];
  const disabled = !mod.online;
  const modId = mod.config.id;

  if (isHeader) {
    if (ent.type === "bool" && ent.access === "rw") {
      return buildToggle(val, disabled, (v) => sendCommand(modId, ent.id, v));
    }
    return el("span", { class: "entity-val", text: ent.type === "number" ? formatNumber(ent, val) : String(val ?? "—") });
  }

  if (ent.type === "trigger") {
    return el("div", { class: "entity-inline" }, [
      el("span", { class: "entity-label", text: ent.label || ent.id }),
      el("button", {
        type: "button",
        class: `btn small${ent.tone === "danger" ? " btn-danger" : ""}`,
        disabled,
        text: ent.label || ent.id,
        onclick: () => {
          if (ent.confirm && !window.confirm(`Run "${ent.label || ent.id}"?`)) return;
          sendCommand(modId, ent.id, undefined);
        },
      }),
    ]);
  }

  if (ent.type === "bool") {
    if (ent.access === "rw") {
      return el("div", { class: "entity-inline" }, [
        el("span", { class: "entity-label", text: ent.label || ent.id }),
        buildToggle(val, disabled, (v) => sendCommand(modId, ent.id, v)),
      ]);
    }
    const tone = val ? (ent.tone || "ok") : "";
    return el("div", { class: "entity-inline" }, [
      el("span", { class: "entity-label", text: ent.label || ent.id }),
      el("span", { class: `pill ${tone}`, text: val ? "On" : "Off" }),
    ]);
  }

  if (ent.type === "number") {
    const labelText = ent.label || ent.id;
    const formatted = formatNumber(ent, val);
    if (ent.access === "rw" && ent.min !== undefined && ent.max !== undefined) {
      const readout = el("span", { class: "entity-val", text: formatted });
      let lastSent = 0;
      let timer = null;
      const slider = el("input", {
        type: "range",
        class: "range-input",
        min: ent.min,
        max: ent.max,
        step: ent.step ?? 1,
        value: typeof val === "number" ? val : ent.min,
        disabled,
        onpointerdown: () => { activePointerControl = true; },
        ontouchstart: () => { activePointerControl = true; },
        oninput: () => {
          const num = Number(slider.value);
          readout.textContent = formatNumber(ent, num);
          const now = Date.now();
          clearTimeout(timer);
          if (now - lastSent >= 120) {
            lastSent = now;
            sendCommand(modId, ent.id, num);
          } else {
            timer = setTimeout(() => {
              lastSent = Date.now();
              sendCommand(modId, ent.id, Number(slider.value));
            }, 120);
          }
        },
        onchange: () => {
          clearTimeout(timer);
          activePointerControl = false;
          sendCommand(modId, ent.id, Number(slider.value));
          setTimeout(flushPendingRender, 0);
        },
      });
      return el("div", { class: "entity-row" }, [
        el("div", { class: "entity-inline" }, [el("span", { class: "entity-label", text: labelText }), readout]),
        slider,
      ]);
    }
    if (ent.widget === "bar" && ent.min !== undefined && ent.max !== undefined) {
      const pct = typeof val === "number" ? Math.max(0, Math.min(100, ((val - ent.min) / (ent.max - ent.min || 1)) * 100)) : 0;
      return el("div", { class: "entity-row" }, [
        el("div", { class: "entity-inline" }, [el("span", { class: "entity-label", text: labelText }), el("span", { class: "entity-val", text: formatted })]),
        el("div", { class: "bar-track" }, [el("div", { class: "bar-fill", style: `width:${pct}%` })]),
      ]);
    }
    if (ent.widget === "sparkline") {
      return el("div", { class: "entity-row" }, [
        el("div", { class: "entity-inline" }, [el("span", { class: "entity-label", text: labelText }), el("span", { class: "entity-val", text: formatted })]),
        buildSparkline(mod.history?.[ent.id]),
      ]);
    }
    return el("div", { class: "entity-inline" }, [
      el("span", { class: "entity-label", text: labelText }),
      el("span", { class: "entity-val", text: formatted }),
    ]);
  }

  if (ent.type === "enum") {
    const opts = ent.options || [];
    if (ent.access === "rw" && opts.some((o) => o.group)) {
      const groups = [];
      const byName = new Map();
      for (const o of opts) {
        const name = o.group || "Other";
        let g = byName.get(name);
        if (!g) {
          g = { name, items: [] };
          byName.set(name, g);
          groups.push(g);
        }
        g.items.push(o);
      }
      const activeOpt = opts.find((o) => o.value === val);
      const trayKey = `${modId}:${ent.id}`;
      const openGroup = state.openEnumTray.get(trayKey) || null;

      const pills = groups.map((g) => {
        const isActive = Boolean(activeOpt && activeOpt.group === g.name);
        const isOpen = openGroup === g.name;
        const c = isActive ? (activeOpt.color || "") : "";
        const isRainbow = c === "rainbow";
        const isHex = /^#[0-9a-fA-F]{6}$/.test(c);
        const cls = [
          "mode-pill",
          isActive ? "active" : "",
          isOpen ? "open" : "",
          isActive && isRainbow ? "rainbow" : "",
          isActive && isHex ? "tinted" : "",
        ].filter(Boolean).join(" ");
        const btn = el("button", {
          type: "button",
          class: cls,
          disabled,
          title: isActive ? `${g.name}: ${activeOpt.label || activeOpt.value}` : g.name,
          onclick: () => {
            if (g.items.length === 1) {
              state.openEnumTray.delete(trayKey);
              clearModuleColorEdit(modId);
              sendCommand(modId, ent.id, g.items[0].value);
            } else {
              if (openGroup === g.name) state.openEnumTray.delete(trayKey);
              else state.openEnumTray.set(trayKey, g.name);
              renderOverview();
            }
          },
        }, [
          isActive && (isHex || isRainbow)
            ? el("span", { class: `pill-dot${isRainbow ? " rainbow" : ""}` })
            : null,
          el("span", { text: g.name }),
        ]);
        if (isActive && isHex) btn.style.setProperty("--pill-color", c);
        return btn;
      });

      const rows = [el("div", { class: "pill-row" }, pills)];
      if (openGroup && byName.has(openGroup)) {
        const items = byName.get(openGroup).items;
        rows.push(el("div", { class: "pill-tray" }, items.map((o) => {
          const isHex = /^#[0-9a-fA-F]{6}$/.test(o.color || "");
          const isRainbow = o.color === "rainbow";
          const chip = el("button", {
            type: "button",
            class: `tray-chip${o.value === val ? " active" : ""}`,
            disabled,
            onclick: () => {
              state.openEnumTray.delete(trayKey);
              clearModuleColorEdit(modId);
              sendCommand(modId, ent.id, o.value);
              renderOverview();
            },
          }, [
            (isHex || isRainbow)
              ? el("span", { class: `pill-dot${isRainbow ? " rainbow" : ""}` })
              : null,
            el("span", { text: o.label || o.value }),
          ]);
          if (isHex) chip.style.setProperty("--pill-color", o.color);
          return chip;
        })));
      }
      return el("div", { class: "entity-row" }, rows);
    }
    if (ent.access === "rw" && opts.length <= 4) {
      return el("div", { class: "entity-row" }, [
        el("span", { class: "entity-label", text: ent.label || ent.id }),
        el("div", { class: "seg-group" }, opts.map((o) =>
          el("button", {
            type: "button",
            class: `seg-btn${val === o.value ? " active" : ""}`,
            disabled,
            text: o.label || o.value,
            onclick: () => sendCommand(modId, ent.id, o.value),
          })
        )),
      ]);
    }
    if (ent.access === "rw") {
      const sel = el("select", {
        class: "field",
        disabled,
        onblur: () => setTimeout(flushPendingRender, 0),
        onchange: () => {
          sendCommand(modId, ent.id, sel.value);
          sel.blur();
        },
      }, opts.map((o) => el("option", { value: o.value, selected: val === o.value, text: o.label || o.value })));
      return el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: ent.label || ent.id }), sel]);
    }
    const found = opts.find((o) => o.value === val);
    return el("div", { class: "entity-inline" }, [
      el("span", { class: "entity-label", text: ent.label || ent.id }),
      el("span", { class: `pill ${found?.tone || ""}`, text: found?.label || String(val ?? "—") }),
    ]);
  }

  // string
  if (ent.format === "color" && ent.access === "rw") {
    const hex = typeof val === "string" && /^#[0-9a-fA-F]{6}$/.test(val) ? val.toLowerCase() : "#ffb366";
    const key = `${modId}:${ent.id}`;
    const swatches = loadColorSwatches(key);
    const editIdx = state.openColorEdit.has(key) ? state.openColorEdit.get(key) : null;

    const dots = swatches.map((swHex, i) => {
      const isActive = editIdx === i || (editIdx === null && hex === swHex);
      const dot = el("button", {
        type: "button",
        class: `swatch-dot${isActive ? " active" : ""}`,
        title: `${DEFAULT_COLOR_SWATCHES[i].label} — click to apply & edit`,
        disabled,
        onclick: () => {
          if (editIdx === i) {
            state.openColorEdit.delete(key);
            renderOverview();
          } else {
            state.openColorEdit.set(key, i);
            sendCommand(modId, ent.id, swatches[i]);
            renderOverview();
          }
        },
      });
      dot.style.setProperty("--swatch", swHex);
      return dot;
    });

    const rows = [el("div", { class: "swatch-row" }, dots)];

    if (editIdx !== null && editIdx >= 0 && editIdx < swatches.length) {
      const hs = rgbHexToHS(swatches[editIdx]);
      let curH = hs.h;
      let curS = hs.s;
      let lastSent = 0;
      let timer = null;
      const hexReadout = el("span", { class: "mono small muted", text: swatches[editIdx] });

      const applyEdit = (final) => {
        const nextHex = hsToRgbHex(curH, curS);
        swatches[editIdx] = nextHex;
        saveColorSwatches(key, swatches);
        dots[editIdx].style.setProperty("--swatch", nextHex);
        hexReadout.textContent = nextHex;
        const now = Date.now();
        clearTimeout(timer);
        if (final || now - lastSent >= 120) {
          lastSent = now;
          sendCommand(modId, ent.id, nextHex);
        } else {
          timer = setTimeout(() => {
            lastSent = Date.now();
            sendCommand(modId, ent.id, hsToRgbHex(curH, curS));
          }, 120);
        }
      };

      const hueSlider = el("input", {
        type: "range",
        class: "range-input hue-range",
        min: 0,
        max: 359,
        step: 1,
        value: curH,
        disabled,
        onpointerdown: () => { activePointerControl = true; },
        ontouchstart: () => { activePointerControl = true; },
        oninput: () => { curH = Number(hueSlider.value); applyEdit(false); },
        onchange: () => { activePointerControl = false; curH = Number(hueSlider.value); applyEdit(true); setTimeout(flushPendingRender, 0); },
      });

      const satSlider = el("input", {
        type: "range",
        class: "range-input",
        min: 0,
        max: 100,
        step: 1,
        value: curS,
        disabled,
        onpointerdown: () => { activePointerControl = true; },
        ontouchstart: () => { activePointerControl = true; },
        oninput: () => { curS = Number(satSlider.value); applyEdit(false); },
        onchange: () => { activePointerControl = false; curS = Number(satSlider.value); applyEdit(true); setTimeout(flushPendingRender, 0); },
      });

      rows.push(el("div", { class: "color-panel" }, [
        el("div", { class: "color-panel-head" }, [
          hexReadout,
          el("div", { class: "color-panel-actions" }, [
            el("button", {
              type: "button",
              class: "btn btn-ghost small",
              text: "Reset",
              disabled,
              onclick: () => {
                const defHex = DEFAULT_COLOR_SWATCHES[editIdx].hex;
                swatches[editIdx] = defHex;
                saveColorSwatches(key, swatches);
                sendCommand(modId, ent.id, defHex);
                renderOverview();
              },
            }),
            el("button", {
              type: "button",
              class: "btn btn-ghost small",
              text: "Done",
              onclick: () => {
                state.openColorEdit.delete(key);
                renderOverview();
              },
            }),
          ]),
        ]),
        el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Hue" }), hueSlider]),
        el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Richness" }), satSlider]),
      ]));
    }
    return el("div", { class: "entity-row" }, rows);
  }
  if (ent.access === "rw") {
    const inp = el("input", {
      type: "text",
      class: "field",
      value: val ?? "",
      disabled,
      onchange: () => sendCommand(modId, ent.id, inp.value),
    });
    return el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: ent.label || ent.id }), inp]);
  }
  return el("div", { class: "entity-inline" }, [
    el("span", { class: "entity-label", text: ent.label || ent.id }),
    el("span", { class: "entity-val", text: String(val ?? "—") }),
  ]);
}

function buildModuleCard(mod) {
  const ov = state.ui?.modules?.[mod.config.id] || {};
  const title = ov.label || mod.manifest?.name || mod.config.name || mod.config.id;
  const entities = (mod.manifest?.entities || []).filter((e) => e.prominence !== "hidden" && isEntityVisible(e, mod.state?.values));
  const headerEnt = entities.find((e) => e.prominence === "header");
  const primaryEnts = entities.filter((e) => e.prominence === "primary");
  const secondaryEnts = entities.filter((e) => e !== headerEnt && e.prominence !== "primary");
  const isExpanded = state.expanded.has(mod.config.id);

  const rightSlot = !mod.online
    ? el("span", { class: "pill", text: "Offline" })
    : headerEnt
      ? buildEntity(mod, headerEnt, true)
      : mod.config.class === "app"
        ? el("button", {
            type: "button",
            class: "btn small",
            text: "Open",
            onclick: () => switchTab(`app:${mod.config.id}`),
          })
      : null;

  const children = [
    el("div", { class: "mod-head" }, [
      el("div", { class: "mod-title" }, [
        el("span", { class: `status-dot${mod.online ? " online" : ""}` }),
        el("span", { text: title }),
      ]),
      rightSlot,
    ]),
  ];

  if (primaryEnts.length > 0) {
    children.push(el("div", { class: "entity-list" }, primaryEnts.map((e) => buildEntity(mod, e, false))));
  }

  if (secondaryEnts.length > 0) {
    if (isExpanded) {
      children.push(el("div", { class: "entity-list" }, secondaryEnts.map((e) => buildEntity(mod, e, false))));
    }
    children.push(
      el("div", { class: "secondary-toggle" }, [
        el("button", {
          type: "button",
          class: "btn btn-ghost small",
          text: isExpanded ? "Hide details" : `Details (${secondaryEnts.length})`,
          onclick: () => {
            if (isExpanded) state.expanded.delete(mod.config.id);
            else state.expanded.add(mod.config.id);
            renderOverview();
          },
        }),
      ])
    );
  }

  return el("div", { class: `card${mod.online ? "" : " offline"}` }, children);
}

function renderOverview() {
  const sections = [];

  const scenes = state.automations?.scenes || [];
  if (scenes.length > 0 || state.activeRuns.length > 0) {
    const runMap = new Map(state.activeRuns.map((r) => [r.sceneId, r]));
    const pills = scenes.map((sc) => {
      const active = runMap.get(sc.id);
      const label = active ? `${sc.name || sc.id} · ${active.completedSteps}/${active.totalSteps} ×` : (sc.name || sc.id);
      return el("button", {
        type: "button",
        class: `scene-pill${active ? " running" : ""}`,
        title: active ? "Click to cancel active scene" : `Run ${sc.name || sc.id}`,
        text: label,
        onclick: () => (active ? cancelScene(sc.id) : runScene(sc.id)),
      });
    });
    if (state.activeRuns.length > 0) {
      pills.push(el("button", {
        type: "button",
        class: "scene-pill cancel-all",
        text: "Cancel all",
        onclick: cancelAllScenes,
      }));
    }
        sections.push(el("section", {}, [
      el("h2", { class: "group-title", text: "Scenes" }),
      el("div", { class: "scenes-strip" }, pills),
    ]));  
  }

  const cardsMods = state.modules.filter((m) => m.config.enabled);
  if (cardsMods.length === 0) {
    sections.push(
      el("div", { class: "card empty-box" }, [
        el("p", { text: "No modules connected yet." }),
        el("button", {
          type: "button",
          class: "btn btn-primary",
          text: "Add Module in System",
          onclick: () => switchTab("system"),
        }),
      ])
    );
    viewRoot.replaceChildren(el("div", { class: "stack-md" }, sections));
    return;
  }

  const grouped = new Map();
  for (const m of cardsMods) {
    const ov = state.ui?.modules?.[m.config.id] || {};
    const group = ov.group || m.manifest?.group || (m.config.class === "app" ? "Apps" : "General");
    if (!grouped.has(group)) grouped.set(group, []);
    grouped.get(group).push(m);
  }

  for (const [group, list] of grouped.entries()) {
    list.sort((a, b) => (state.ui?.modules?.[a.config.id]?.order || 0) - (state.ui?.modules?.[b.config.id]?.order || 0));
    sections.push(
      el("section", {}, [
        el("h2", { class: "group-title", text: group }),
        el("div", { class: "card-grid" }, list.map(buildModuleCard)),
      ])
    );
  }

  viewRoot.replaceChildren(el("div", { class: "stack-md" }, sections));
}

async function saveAutomations(nextAuto) {
  try {
    const saved = await api("PUT", "/api/automations", nextAuto);
    state.automations = saved;
    state.editingAuto = null;
    renderAutomations();
  } catch (err) {
    showToast(err.message, true);
  }
}

async function runScene(sceneId) {
  try {
    await api("POST", `/api/scenes/${encodeURIComponent(sceneId)}/run`);
  } catch (err) {
    showToast(err.message, true);
  }
}

async function cancelScene(sceneId) {
  try {
    await api("DELETE", `/api/scenes/${encodeURIComponent(sceneId)}/run`);
  } catch (err) {
    showToast(err.message, true);
  }
}

async function cancelAllScenes() {
  try {
    await api("DELETE", "/api/automations/runs");
  } catch (err) {
    showToast(err.message, true);
  }
}

function slugifyId(raw, fallback) {
  const s = String(raw || "").toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^[^a-z0-9]+|[-_]+$/g, "").slice(0, 48);
  return s || fallback;
}

function parseAutoValue(raw) {
  const s = String(raw ?? "").trim();
  if (s === "") return undefined;
  if (s === "true") return true;
  if (s === "false") return false;
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  return s;
}

function formatAutoValue(v) {
  return v === undefined || v === null ? "" : String(v);
}

function modulesWithEntities(writableOnly) {
  return state.modules.filter((m) =>
    (m.manifest?.entities || []).some((e) => (!writableOnly || e.access !== "ro"))
  );
}

function findEntityMeta(target) {
  const dot = String(target || "").indexOf(".");
  if (dot <= 0) return null;
  const modId = target.slice(0, dot);
  const entId = target.slice(dot + 1);
  const mod = state.modules.find((m) => m.config.id === modId);
  return (mod?.manifest?.entities || []).find((e) => e.id === entId) || null;
}

function prettySegment(seg) {
  const s = String(seg || "").replace(/[_-]+/g, " ").trim();
  return s ? s[0].toUpperCase() + s.slice(1) : seg;
}

function buildEntityTree(ents) {
  const root = [];
  const findOrCreateBranch = (list, id, label) => {
    let node = list.find((n) => n.id === id && Array.isArray(n.children));
    if (!node) {
      node = { id, label: label || prettySegment(id), children: [] };
      list.push(node);
    }
    return node;
  };
  for (const e of ents || []) {
    const parts = String(e.id || "").split(".").filter(Boolean);
    if (parts.length === 0) continue;
    let cur = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const seg = parts[i];
      const lbl = e.pathLabels && e.pathLabels[i] ? e.pathLabels[i] : prettySegment(seg);
      cur = findOrCreateBranch(cur, seg, lbl).children;
    }
    const lastSeg = parts[parts.length - 1];
    const leafLabel = e.label || (e.pathLabels && e.pathLabels[parts.length - 1]) || prettySegment(lastSeg);
    cur.push({
      id: lastSeg,
      label: leafLabel,
      value: e.id,
      unit: e.unit || "",
      ent: e,
    });
  }
  return root;
}

function buildEnumTree(opts) {
  const order = [];
  const byGroup = new Map();
  for (const o of opts || []) {
    if (!o.group) {
      order.push({ leaf: o });
      continue;
    }
    if (!byGroup.has(o.group)) {
      byGroup.set(o.group, []);
      order.push({ group: o.group });
    }
    byGroup.get(o.group).push(o);
  }
  const tree = [];
  for (const item of order) {
    if (item.leaf) {
      const o = item.leaf;
      tree.push({ id: o.value, label: o.label || o.value, value: o.value, color: o.color || "" });
    } else {
      const items = byGroup.get(item.group);
      if (items.length === 1) {
        const o = items[0];
        tree.push({ id: o.value, label: item.group, value: o.value, color: o.color || "", group: item.group });
      } else {
        tree.push({
          id: item.group,
          label: item.group,
          children: items.map((o) => ({
            id: o.value,
            label: o.label || o.value,
            value: o.value,
            color: o.color || "",
            group: item.group,
          })),
        });
      }
    }
  }
  return tree;
}

function findDrillLeaf(nodes, targetValue, trail = []) {
  for (const n of nodes || []) {
    if (Array.isArray(n.children)) {
      const found = findDrillLeaf(n.children, targetValue, [...trail, n]);
      if (found) return found;
    } else if (n.value === targetValue) {
      return { node: n, trail };
    }
  }
  return null;
}

function collectDrillLeaves(nodes, query, trail = []) {
  const out = [];
  const q = query.toLowerCase();
  for (const n of nodes || []) {
    if (Array.isArray(n.children)) {
      out.push(...collectDrillLeaves(n.children, query, [...trail, n]));
    } else {
      const hay = `${n.label} ${n.value} ${n.sub || ""} ${trail.map((t) => `${t.label} ${t.id}`).join(" ")}`.toLowerCase();
      if (hay.includes(q)) out.push({ node: n, trail });
    }
  }
  return out;
}

function buildDrilldownBox({ value, placeholder, disabled, tree, mode, allowCustom = false, onSelect }) {
  let isOpen = false;
  let drillPath = [];
  let filterText = "";

  const formatCommitted = () => {
    if (!value) return "";
    if (mode === "dotted") return value;
    const found = findDrillLeaf(tree, value);
    if (!found) return value;
    if (mode === "autocomplete") return found.node.label || value;
    if (found.trail.length > 0) return `${found.trail.map((t) => t.label).join(" · ")} · ${found.node.label}`;
    return found.node.label;
  };

  const prefixText = () => {
    if (drillPath.length === 0) return "";
    if (mode === "dotted") return `${drillPath.map((n) => n.id).join(".")}.`;
    return `${drillPath.map((n) => n.label).join(" › ")} › `;
  };

  const currentNodes = () => (drillPath.length === 0 ? tree : drillPath[drillPath.length - 1].children || []);

  const wrap = el("div", { class: "drill-wrap" });
  const pop = el("div", { class: "drill-pop hidden" });
  const inp = el("input", {
    type: "text",
    class: "field drill-input",
    placeholder: placeholder || "Select…",
    disabled: Boolean(disabled),
    value: formatCommitted(),
    title: value || "",
    autocomplete: "off",
    spellcheck: "false",
  });

  const closePop = (ev) => {
    if (ev) {
      const path = typeof ev.composedPath === "function" ? ev.composedPath() : null;
      if ((path && path.includes(wrap)) || (ev.target && wrap.contains(ev.target))) return;
    }
    const pendingCustom = allowCustom && isOpen ? filterText.trim() : "";
    isOpen = false;
    drillPath = [];
    filterText = "";
    pop.classList.add("hidden");
    if (pendingCustom) {
      value = pendingCustom;
      onSelect(value);
    }
    inp.value = formatCommitted();
    inp.title = value || "";
    if (activeDrillClose === closePop) activeDrillClose = null;
  };

  const renderDot = (color) => {
    if (!color) return null;
    if (color === "rainbow") return el("span", { class: "pill-dot rainbow" });
    if (/^#[0-9a-fA-F]{6}$/.test(color)) {
      const d = el("span", { class: "pill-dot" });
      d.style.setProperty("--pill-color", color);
      return d;
    }
    return null;
  };

  const commitLeaf = (leaf) => {
    value = leaf.value;
    filterText = "";
    closePop();
    onSelect(leaf.value);
  };

  const renderPop = () => {
    const q = filterText.trim();
    const nodes = currentNodes();
    const children = [];

    if (drillPath.length > 0 && !q) {
      const curLabel = drillPath.map((n) => n.label).join(" › ");
      children.push(el("div", { class: "drill-head" }, [
        el("button", {
          type: "button",
          class: "drill-back",
          text: "← Back",
          onpointerdown: (ev) => {
            ev.preventDefault();
            ev.stopPropagation();
            drillPath.pop();
            filterText = "";
            inp.value = prefixText();
            renderPop();
          },
        }),
        el("span", { class: "drill-crumb", text: curLabel }),
      ]));
    }

    if (q) {
      const matches = collectDrillLeaves(nodes, q);
      const hasExact = matches.some((m) => m.node.value === q);
      if (matches.length === 0 && !allowCustom) {
        children.push(el("div", { class: "drill-empty", text: "No matches" }));
      } else {
        for (const m of matches.slice(0, 40)) {
          const sub = m.trail.map((t) => t.label).join(" › ") || m.node.sub || m.node.unit || "";
          children.push(el("button", {
            type: "button",
            class: `drill-item${m.node.value === value ? " active" : ""}`,
            onpointerdown: (ev) => {
              ev.preventDefault();
              ev.stopPropagation();
              commitLeaf(m.node);
            },
          }, [
            el("span", { class: "drill-main" }, [renderDot(m.node.color), el("span", { text: m.node.label })]),
            sub ? el("span", { class: "drill-sub", text: sub }) : null,
          ]));
        }
        if (allowCustom && !hasExact) {
          children.push(el("button", {
            type: "button",
            class: "drill-item",
            onpointerdown: (ev) => {
              ev.preventDefault();
              ev.stopPropagation();
              commitLeaf({ value: q, label: q });
            },
          }, [
            el("span", { class: "drill-main" }, [el("span", { text: `Use "${q}"` })]),
          ]));
        }
      }
    } else if (nodes.length === 0) {
      children.push(el("div", { class: "drill-empty", text: "No options" }));
    } else {
      for (const n of nodes) {
        const isBranch = Array.isArray(n.children);
        const sub = n.sub || n.unit || "";
        children.push(el("button", {
          type: "button",
          class: `drill-item${!isBranch && n.value === value ? " active" : ""}`,
          onpointerdown: (ev) => {
            ev.preventDefault();
            ev.stopPropagation();
            if (isBranch) {
              drillPath.push(n);
              filterText = "";
              inp.value = prefixText();
              renderPop();
              inp.focus();
            } else {
              commitLeaf(n);
            }
          },
        }, [
          el("span", { class: "drill-main" }, [renderDot(n.color), el("span", { text: n.label })]),
          isBranch
            ? el("span", { class: "drill-chevron", text: "▸" })
            : (sub ? el("span", { class: "drill-sub", text: sub }) : null),
        ]));
      }
    }

    pop.replaceChildren(...children);
  };

  const openPop = () => {
    if (disabled || isOpen) return;
    if (activeDrillClose && activeDrillClose !== closePop) activeDrillClose();
    activeDrillClose = closePop;
    isOpen = true;
    drillPath = [];
    filterText = "";
    inp.value = "";
    pop.classList.remove("hidden");
    renderPop();
  };

  inp.addEventListener("focus", openPop);
  inp.addEventListener("click", openPop);

  inp.addEventListener("input", () => {
    if (!isOpen) openPop();
    const pref = prefixText();
    if (pref && !inp.value.startsWith(pref)) {
      if (drillPath.length > 0) {
        drillPath.pop();
        const nextPref = prefixText();
        filterText = inp.value.startsWith(nextPref) ? inp.value.slice(nextPref.length) : inp.value;
      } else {
        filterText = inp.value;
      }
    } else {
      filterText = inp.value.slice(pref.length);
    }
    renderPop();
  });

  inp.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") {
      ev.preventDefault();
      filterText = "";
      closePop();
      inp.blur();
      return;
    }
    if (ev.key === "Enter" && isOpen && allowCustom) {
      const q = filterText.trim();
      if (!q) return;
      ev.preventDefault();
      const matches = collectDrillLeaves(currentNodes(), q);
      const exact = matches.find((m) => m.node.value === q);
      if (exact) commitLeaf(exact.node);
      else if (matches.length === 1 && !q.includes(".")) commitLeaf(matches[0].node);
      else commitLeaf({ value: q, label: q });
      inp.blur();
      return;
    }
    if (ev.key === "Backspace" && isOpen && drillPath.length > 0) {
      const pref = prefixText();
      if (inp.value === pref || inp.selectionStart <= pref.length && filterText === "") {
        ev.preventDefault();
        drillPath.pop();
        filterText = "";
        inp.value = prefixText();
        renderPop();
      }
    }
  });

  wrap.append(inp, pop);
  return wrap;
}

function buildValueControl(ent, value, onChange) {
  if (!ent) {
    const inp = el("input", {
      class: "field",
      placeholder: "Value",
      value: formatAutoValue(value),
      oninput: () => onChange(parseAutoValue(inp.value)),
    });
    return inp;
  }
  if (ent.type === "trigger") {
    return null;
  }
  if (ent.type === "bool") {
    const sel = el("select", {
      class: "field",
      onchange: () => onChange(sel.value === "" ? undefined : sel.value === "true"),
    }, [
      el("option", { value: "", selected: value === undefined || value === "", text: "Select…" }),
      el("option", { value: "true", selected: value === true, text: "On (true)" }),
      el("option", { value: "false", selected: value === false, text: "Off (false)" }),
    ]);
    return sel;
  }
  if (ent.type === "enum") {
    const opts = ent.options || [];
    const hasGroups = opts.some((o) => o.group);
    if (hasGroups) {
      return buildDrilldownBox({
        value: value || "",
        placeholder: "Value…",
        disabled: false,
        tree: buildEnumTree(opts),
        mode: "enum",
        onSelect: (v) => onChange(v || undefined),
      });
    }
    const children = [el("option", { value: "", selected: !value, text: "Select…" })];
    for (const o of opts) {
      children.push(el("option", { value: o.value, selected: value === o.value, text: o.label || o.value }));
    }
    const sel = el("select", {
      class: "field",
      onchange: () => onChange(sel.value === "" ? undefined : sel.value),
    }, children);
    return sel;
  }
  if (ent.type === "string" && ent.format === "color") {
    const isHex = typeof value === "string" && /^#[0-9a-fA-F]{6}$/.test(value);
    const hexIn = el("input", {
      class: "field mono",
      placeholder: "#rrggbb",
      maxlength: 7,
      value: typeof value === "string" ? value : "",
      oninput: () => {
        const v = hexIn.value.trim().toLowerCase();
        if (/^#[0-9a-f]{6}$/.test(v)) swatchIn.value = v;
        onChange(v === "" ? undefined : v);
      },
    });
    const swatchIn = el("input", {
      type: "color",
      class: "color-input",
      value: isHex ? value.toLowerCase() : "#ffb366",
      oninput: () => {
        hexIn.value = swatchIn.value;
        onChange(swatchIn.value);
      },
    });
    return el("div", { class: "auto-color-wrap" }, [swatchIn, hexIn]);
  }
  if (ent.type === "number") {
    const inp = el("input", {
      type: "number",
      class: "field",
      min: ent.min,
      max: ent.max,
      step: ent.step ?? "any",
      placeholder: ent.unit ? `Number (${ent.unit})` : "Number",
      value: typeof value === "number" ? value : "",
      oninput: () => onChange(inp.value === "" ? undefined : Number(inp.value)),
    });
    return inp;
  }
  if (ent.type === "string" && (ent.options || []).length > 0) {
    return buildDrilldownBox({
      value: typeof value === "string" ? value : "",
      placeholder: "Search app or package…",
      disabled: false,
      tree: (ent.options || []).map((o) => ({
        id: o.value,
        label: o.label || o.value,
        value: o.value,
        sub: o.label && o.label !== o.value ? o.value : "",
      })),
      mode: "autocomplete",
      allowCustom: true,
      onSelect: (v) => onChange(v || undefined),
    });
  }
  const inp = el("input", {
    class: "field",
    placeholder: "Value",
    value: formatAutoValue(value),
    oninput: () => onChange(inp.value === "" ? undefined : inp.value),
  });
  return inp;
}

function buildTargetPicker({ target, value, writableOnly, onUpdate }) {
  const mods = modulesWithEntities(writableOnly);
  const dot = String(target || "").indexOf(".");
  const initMod = dot > 0 ? target.slice(0, dot) : "";
  const initEnt = dot > 0 ? target.slice(dot + 1) : "";
  const knownMod = mods.some((m) => m.config.id === initMod);

  let curMod = !target ? "" : (knownMod ? initMod : "__custom__");
  let curEnt = knownMod ? initEnt : "";
  let curCustom = curMod === "__custom__" ? target : "";
  let curVal = value;

  const wrap = el("div", { class: "auto-picker-grid" });

  const render = () => {
    const modSel = el("select", {
      class: "field",
      onchange: () => {
        curMod = modSel.value;
        curEnt = "";
        curCustom = "";
        curVal = undefined;
        onUpdate("", undefined);
        render();
      },
    }, [
      el("option", { value: "", selected: curMod === "", text: "Module…" }),
      ...mods.map((m) => el("option", {
        value: m.config.id,
        selected: curMod === m.config.id,
        text: m.manifest?.name || m.config.name || m.config.id,
      })),
      el("option", { value: "__custom__", selected: curMod === "__custom__", text: "Custom…" }),
    ]);

    if (curMod === "__custom__") {
      wrap.classList.remove("no-val");
      const custTarget = el("input", {
        class: "field",
        placeholder: "module.entity",
        value: curCustom,
        oninput: () => { curCustom = custTarget.value.trim(); onUpdate(curCustom, curVal); },
      });
      const custVal = buildValueControl(null, curVal, (v) => { curVal = v; onUpdate(curCustom, curVal); });
      wrap.replaceChildren(modSel, custTarget, custVal);
      return;
    }

    const modObj = mods.find((m) => m.config.id === curMod);
    const ents = (modObj?.manifest?.entities || []).filter((e) => !writableOnly || e.access !== "ro");
    const entBox = buildDrilldownBox({
      value: curEnt,
      placeholder: "Entity…",
      disabled: !modObj,
      tree: buildEntityTree(ents),
      mode: "dotted",
      onSelect: (entId) => {
        curEnt = entId;
        curVal = undefined;
        onUpdate(curMod && curEnt ? `${curMod}.${curEnt}` : "", undefined);
        render();
      },
    });

    const entMeta = ents.find((e) => e.id === curEnt) || null;
    const isTrigger = entMeta?.type === "trigger";
    wrap.classList.toggle("no-val", isTrigger);
    if (isTrigger) {
      wrap.replaceChildren(modSel, entBox);
    } else {
      const valEl = entMeta
        ? buildValueControl(entMeta, curVal, (v) => { curVal = v; onUpdate(`${curMod}.${curEnt}`, curVal); })
        : el("input", { class: "field", disabled: true, placeholder: "Value" });
      wrap.replaceChildren(modSel, entBox, valEl);
    }
  };
  render();
  return wrap;
}

function captureModuleSteps(modId) {
  const mod = state.modules.find((m) => m.config.id === modId);
  if (!mod || !mod.manifest) return [];
  const vals = mod.state?.values || {};
  const steps = [];
  for (const ent of mod.manifest.entities || []) {
    if (ent.access !== "rw") continue;
    if (!isEntityVisible(ent, vals)) continue;
    if (vals[ent.id] === undefined) continue;
    steps.push({ target: `${modId}.${ent.id}`, value: vals[ent.id], delayMs: 0 });
  }
  return steps;
}

const DAY_LABELS = [
  { d: 1, s: "M" }, { d: 2, s: "T" }, { d: 3, s: "W" },
  { d: 4, s: "T" }, { d: 5, s: "F" }, { d: 6, s: "S" }, { d: 7, s: "S" },
];

function formatDays(days) {
  const set = new Set(days || []);
  if (set.size === 7) return "Every day";
  if (set.size === 5 && [1, 2, 3, 4, 5].every((d) => set.has(d))) return "Mon–Fri";
  if (set.size === 2 && set.has(6) && set.has(7)) return "Sat–Sun";
  const names = ["", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
  return [...set].sort((a, b) => a - b).map((d) => names[d]).join(", ");
}

function cloneAutomations() {
  return JSON.parse(JSON.stringify(state.automations || { scenes: [], schedules: [], rules: [] }));
}

function buildSceneEditor(existing) {
  const draft = existing
    ? JSON.parse(JSON.stringify(existing))
    : { id: "", name: "", steps: [{ target: "", value: undefined, delayMs: 0 }] };
  const isNew = !existing;

  const nameIn = el("input", {
    class: "field",
    placeholder: "Scene name (e.g. Evening Glow)",
    value: draft.name,
    oninput: () => { draft.name = nameIn.value; },
  });
  const stepsBox = el("div", { class: "stack-sm" });

  const renderSteps = () => {
    stepsBox.replaceChildren(...draft.steps.map((st, idx) => {
      const delIn = el("input", {
        type: "number",
        class: "field auto-num",
        min: 0,
        step: 0.5,
        value: (st.delayMs || 0) / 1000,
        title: "Delay after previous step (seconds)",
        oninput: () => { st.delayMs = Math.max(0, Math.round(Number(delIn.value || 0) * 1000)); },
      });
      return el("div", { class: "auto-step-row" }, [
        buildTargetPicker({
          target: st.target,
          value: st.value,
          writableOnly: true,
          onUpdate: (t, v) => { st.target = t; st.value = v; },
        }),
        el("div", { class: "row" }, [
          delIn,
          el("span", { class: "dim small", text: "s" }),
          el("button", {
            type: "button",
            class: "btn btn-ghost small",
            text: "×",
            disabled: draft.steps.length <= 1,
            onclick: () => { draft.steps.splice(idx, 1); renderSteps(); },
          }),
        ]),
      ]);
    }));
  };
  renderSteps();

  const captureMods = state.modules.filter((m) =>
    m.online && (m.manifest?.entities || []).some((e) => e.access === "rw")
  );
  const captureSel = captureMods.length > 0
    ? el("select", {
        class: "field auto-capture-sel",
        onchange: () => {
          const modId = captureSel.value;
          captureSel.value = "";
          if (!modId) return;
          const captured = captureModuleSteps(modId);
          if (captured.length === 0) return;
          if (draft.steps.length === 1 && !draft.steps[0].target) draft.steps = captured;
          else draft.steps.push(...captured);
          renderSteps();
        },
      }, [
        el("option", { value: "", selected: true, text: "+ Capture state…" }),
        ...captureMods.map((m) => el("option", {
          value: m.config.id,
          text: m.manifest?.name || m.config.name || m.config.id,
        })),
      ])
    : null;

  return el("div", { class: "card stack-sm" }, [
    el("strong", { text: isNew ? "New Scene" : `Edit Scene: ${existing.name || existing.id}` }),
    nameIn,
    el("div", { class: "dim small", text: "Steps run in order; delay is relative to the previous step." }),
    stepsBox,
    el("div", { class: "row-between wrap" }, [
      el("div", { class: "row wrap" }, [
        el("button", {
          type: "button",
          class: "btn small",
          text: "+ Step",
          onclick: () => { draft.steps.push({ target: "", value: undefined, delayMs: 0 }); renderSteps(); },
        }),
        captureSel,
      ]),
      el("div", { class: "row" }, [
        el("button", { type: "button", class: "btn btn-ghost small", text: "Cancel", onclick: () => { state.editingAuto = null; renderAutomations(); } }),
        el("button", {
          type: "button",
          class: "btn btn-primary small",
          text: "Save",
          onclick: () => {
            const next = cloneAutomations();
            if (isNew) draft.id = slugifyId(draft.name, `scene-${Date.now() % 10000}`);
            if (!draft.name.trim()) draft.name = draft.id;
            const i = next.scenes.findIndex((s) => s.id === draft.id);
            if (i >= 0) next.scenes[i] = draft;
            else next.scenes.push(draft);
            saveAutomations(next);
          },
        }),
      ]),
    ]),
  ]);
}

function buildScheduleEditor(existing) {
  const scenes = state.automations?.scenes || [];
  const draft = existing
    ? JSON.parse(JSON.stringify(existing))
    : { id: "", name: "", enabled: true, days: [1, 2, 3, 4, 5, 6, 7], time: "21:00", sceneId: "", target: "", value: undefined };
  const isNew = !existing;
  let mode = draft.target ? "target" : (scenes.length > 0 ? "scene" : "target");

  const nameIn = el("input", { class: "field", placeholder: "Schedule name", value: draft.name, oninput: () => { draft.name = nameIn.value; } });
  const timeIn = el("input", { type: "time", class: "field", value: draft.time || "21:00", onchange: () => { draft.time = timeIn.value; } });
  const daysRow = el("div", { class: "row wrap" });
  const renderDays = () => {
    const set = new Set(draft.days);
    daysRow.replaceChildren(...DAY_LABELS.map((x) =>
      el("button", {
        type: "button",
        class: `day-pill${set.has(x.d) ? " active" : ""}`,
        text: x.s,
        onclick: () => {
          if (set.has(x.d)) set.delete(x.d);
          else set.add(x.d);
          draft.days = [...set].sort((a, b) => a - b);
          renderDays();
        },
      })
    ));
  };
  renderDays();

  const actionBox = el("div", { class: "stack-sm" });
  const renderAction = () => {
    const modeRow = el("div", { class: "seg-group" }, [
      el("button", { type: "button", class: `seg-btn${mode === "scene" ? " active" : ""}`, text: "Run Scene", disabled: scenes.length === 0, onclick: () => { mode = "scene"; draft.target = ""; draft.value = undefined; renderAction(); } }),
      el("button", { type: "button", class: `seg-btn${mode === "target" ? " active" : ""}`, text: "Direct Command", onclick: () => { mode = "target"; draft.sceneId = ""; renderAction(); } }),
    ]);
    if (mode === "scene") {
      const sel = el("select", { class: "field", onchange: () => { draft.sceneId = sel.value; } }, [
        el("option", { value: "", selected: !draft.sceneId, text: "Select scene…" }),
        ...scenes.map((sc) => el("option", { value: sc.id, selected: draft.sceneId === sc.id, text: sc.name || sc.id })),
      ]);
      actionBox.replaceChildren(modeRow, sel);
    } else {
      actionBox.replaceChildren(modeRow, buildTargetPicker({
        target: draft.target,
        value: draft.value,
        writableOnly: true,
        onUpdate: (t, v) => { draft.target = t; draft.value = v; },
      }));
    }
  };
  renderAction();

  return el("div", { class: "card stack-sm" }, [
    el("strong", { text: isNew ? "New Schedule" : `Edit Schedule: ${existing.name || existing.id}` }),
    nameIn,
    el("div", { class: "row-between wrap" }, [daysRow, timeIn]),
    actionBox,
    el("div", { class: "row", style: "justify-content:flex-end" }, [
      el("button", { type: "button", class: "btn btn-ghost small", text: "Cancel", onclick: () => { state.editingAuto = null; renderAutomations(); } }),
      el("button", {
        type: "button",
        class: "btn btn-primary small",
        text: "Save",
        onclick: () => {
          const next = cloneAutomations();
          if (isNew) draft.id = slugifyId(draft.name, `sched-${Date.now() % 10000}`);
          if (!draft.name.trim()) draft.name = draft.id;
          if (mode === "scene") { draft.target = ""; draft.value = undefined; }
          else { draft.sceneId = ""; }
          const i = next.schedules.findIndex((s) => s.id === draft.id);
          if (i >= 0) next.schedules[i] = draft;
          else next.schedules.push(draft);
          saveAutomations(next);
        },
      }),
    ]),
  ]);
}

function buildRuleEditor(existing) {
  const scenes = state.automations?.scenes || [];
  const draft = existing
    ? JSON.parse(JSON.stringify(existing))
    : { id: "", name: "", enabled: true, whenEntity: "", whenOp: "eq", whenValue: undefined, forMs: 0, cooldownMs: 0, guards: [], thenSceneId: "" };
  const isNew = !existing;
  const timeGuard = (draft.guards || []).find((g) => g.type === "time") || { after: "", before: "" };
  let guardAfter = timeGuard.after || "";
  let guardBefore = timeGuard.before || "";

  const nameIn = el("input", { class: "field", placeholder: "Rule name (e.g. Evening Entry)", value: draft.name, oninput: () => { draft.name = nameIn.value; } });
  const opSel = el("select", { class: "field", onchange: () => { draft.whenOp = opSel.value; } },
    ["eq", "neq", "gt", "gte", "lt", "lte"].map((o) => el("option", { value: o, selected: draft.whenOp === o, text: o }))
  );
  const forIn = el("input", { type: "number", class: "field", min: 0, placeholder: "Hold (s)", value: (draft.forMs || 0) / 1000, oninput: () => { draft.forMs = Math.max(0, Math.round(Number(forIn.value || 0) * 1000)); } });
  const coolIn = el("input", { type: "number", class: "field", min: 0, placeholder: "Cooldown (min)", value: (draft.cooldownMs || 0) / 60000, oninput: () => { draft.cooldownMs = Math.max(0, Math.round(Number(coolIn.value || 0) * 60000)); } });
  const afterIn = el("input", { type: "time", class: "field", value: guardAfter, onchange: () => { guardAfter = afterIn.value; } });
  const beforeIn = el("input", { type: "time", class: "field", value: guardBefore, onchange: () => { guardBefore = beforeIn.value; } });
  const sceneSel = el("select", { class: "field", onchange: () => { draft.thenSceneId = sceneSel.value; } }, [
    el("option", { value: "", selected: !draft.thenSceneId, text: "Select scene…" }),
    ...scenes.map((sc) => el("option", { value: sc.id, selected: draft.thenSceneId === sc.id, text: sc.name || sc.id })),
  ]);

  return el("div", { class: "card stack-sm" }, [
    el("strong", { text: isNew ? "New Rule" : `Edit Rule: ${existing.name || existing.id}` }),
    nameIn,
    el("div", { class: "dim small", text: "When (fires on false → true edge)" }),
    buildTargetPicker({
      target: draft.whenEntity,
      value: draft.whenValue,
      writableOnly: false,
      onUpdate: (t, v) => { draft.whenEntity = t; draft.whenValue = v; },
    }),
    el("div", { class: "auto-pair-grid" }, [
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Operator" }), opSel]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Hold (sec)" }), forIn]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Cooldown (min)" }), coolIn]),
    ]),
    el("div", { class: "auto-pair-grid" }, [
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Only after (optional)" }), afterIn]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Only before (optional)" }), beforeIn]),
    ]),
    el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Then run scene" }), scenes.length ? sceneSel : el("span", { class: "dim small", text: "Create a scene first." })]),
    el("div", { class: "row", style: "justify-content:flex-end" }, [
      el("button", { type: "button", class: "btn btn-ghost small", text: "Cancel", onclick: () => { state.editingAuto = null; renderAutomations(); } }),
      el("button", {
        type: "button",
        class: "btn btn-primary small",
        text: "Save",
        disabled: scenes.length === 0,
        onclick: () => {
          const next = cloneAutomations();
          if (isNew) draft.id = slugifyId(draft.name, `rule-${Date.now() % 10000}`);
          if (!draft.name.trim()) draft.name = draft.id;
          draft.guards = (draft.guards || []).filter((g) => g.type !== "time");
          if (guardAfter && guardBefore) draft.guards.push({ type: "time", after: guardAfter, before: guardBefore });
          draft.thenSteps = undefined;
          const i = next.rules.findIndex((r) => r.id === draft.id);
          if (i >= 0) next.rules[i] = draft;
          else next.rules.push(draft);
          saveAutomations(next);
        },
      }),
    ]),
  ]);
}

function renderAutomations() {
  const { scenes = [], schedules = [], rules = [] } = state.automations || {};
  const runMap = new Map(state.activeRuns.map((r) => [r.sceneId, r]));
  const tab = state.autoTab || "scenes";

  const bar = el("div", { class: "row-between wrap" }, [
    el("div", { class: "seg-group" }, [
      el("button", { type: "button", class: `seg-btn${tab === "scenes" ? " active" : ""}`, text: `Scenes (${scenes.length})`, onclick: () => { state.autoTab = "scenes"; state.editingAuto = null; renderAutomations(); } }),
      el("button", { type: "button", class: `seg-btn${tab === "schedules" ? " active" : ""}`, text: `Schedules (${schedules.length})`, onclick: () => { state.autoTab = "schedules"; state.editingAuto = null; renderAutomations(); } }),
      el("button", { type: "button", class: `seg-btn${tab === "rules" ? " active" : ""}`, text: `Rules (${rules.length})`, onclick: () => { state.autoTab = "rules"; state.editingAuto = null; renderAutomations(); } }),
    ]),
    el("div", { class: "row" }, [
      state.activeRuns.length > 0
        ? el("button", { type: "button", class: "btn btn-danger small", text: `Cancel all (${state.activeRuns.length})`, onclick: cancelAllScenes })
        : null,
      el("button", {
        type: "button",
        class: "btn btn-primary small",
        text: "+ Add",
        onclick: () => { state.editingAuto = { kind: tab, id: null }; renderAutomations(); },
      }),
    ]),
  ]);

  const blocks = [bar];

  if (state.editingAuto) {
    if (state.editingAuto.kind === "scenes") {
      blocks.push(buildSceneEditor(scenes.find((s) => s.id === state.editingAuto.id)));
    } else if (state.editingAuto.kind === "schedules") {
      blocks.push(buildScheduleEditor(schedules.find((s) => s.id === state.editingAuto.id)));
    } else {
      blocks.push(buildRuleEditor(rules.find((r) => r.id === state.editingAuto.id)));
    }
  }

  if (tab === "scenes") {
    const rows = scenes.length === 0
      ? [el("p", { class: "muted small", text: "No scenes yet." })]
      : scenes.map((sc) => {
          const active = runMap.get(sc.id);
          const totalSec = ((sc.steps || []).reduce((a, st) => a + (st.delayMs || 0), 0) / 1000);
          const meta = `${sc.steps.length} step${sc.steps.length === 1 ? "" : "s"}${totalSec > 0 ? ` · ${totalSec}s` : ""}`;
          return el("div", { class: "auto-row" }, [
            el("div", { class: "stack-sm", style: "gap:2px" }, [
              el("strong", { text: sc.name || sc.id }),
              el("span", { class: "dim small mono", text: active ? `running ${active.completedSteps}/${active.totalSteps} · ${meta}` : meta }),
            ]),
            el("div", { class: "row" }, [
              el("button", { type: "button", class: `btn small${active ? " btn-danger" : ""}`, text: active ? "Cancel" : "Run", onclick: () => (active ? cancelScene(sc.id) : runScene(sc.id)) }),
              el("button", { type: "button", class: "btn btn-ghost small", text: "Edit", onclick: () => { state.editingAuto = { kind: "scenes", id: sc.id }; renderAutomations(); } }),
              el("button", {
                type: "button",
                class: "btn btn-ghost small",
                text: "Remove",
                onclick: () => {
                  const next = cloneAutomations();
                  next.scenes = next.scenes.filter((x) => x.id !== sc.id);
                  saveAutomations(next);
                },
              }),
            ]),
          ]);
        });
    blocks.push(el("div", { class: "card stack-sm" }, rows));
  } else if (tab === "schedules") {
    const rows = schedules.length === 0
      ? [el("p", { class: "muted small", text: "No schedules yet." })]
      : schedules.map((sch) => {
          const dest = sch.sceneId ? `Scene: ${sch.sceneId}` : `${sch.target}=${formatAutoValue(sch.value)}`;
          return el("div", { class: "auto-row" }, [
            el("div", { class: "stack-sm", style: "gap:2px" }, [
              el("strong", { text: sch.name || sch.id }),
              el("span", { class: "dim small mono", text: `${formatDays(sch.days)} · ${sch.time} → ${dest}` }),
            ]),
            el("div", { class: "row" }, [
              buildToggle(sch.enabled, false, (v) => {
                const next = cloneAutomations();
                const found = next.schedules.find((x) => x.id === sch.id);
                if (found) found.enabled = v;
                saveAutomations(next);
              }),
              el("button", { type: "button", class: "btn btn-ghost small", text: "Edit", onclick: () => { state.editingAuto = { kind: "schedules", id: sch.id }; renderAutomations(); } }),
              el("button", {
                type: "button",
                class: "btn btn-ghost small",
                text: "Remove",
                onclick: () => {
                  const next = cloneAutomations();
                  next.schedules = next.schedules.filter((x) => x.id !== sch.id);
                  saveAutomations(next);
                },
              }),
            ]),
          ]);
        });
    blocks.push(el("div", { class: "card stack-sm" }, rows));
  } else {
    const rows = rules.length === 0
      ? [el("p", { class: "muted small", text: "No event rules yet." })]
      : rules.map((r) => {
          const dest = r.thenSceneId ? `Scene: ${r.thenSceneId}` : `${(r.thenSteps || []).length} step(s)`;
          return el("div", { class: "auto-row" }, [
            el("div", { class: "stack-sm", style: "gap:2px" }, [
              el("strong", { text: r.name || r.id }),
              el("span", { class: "dim small mono", text: `${r.whenEntity} ${r.whenOp} ${formatAutoValue(r.whenValue)} → ${dest}` }),
            ]),
            el("div", { class: "row" }, [
              buildToggle(r.enabled, false, (v) => {
                const next = cloneAutomations();
                const found = next.rules.find((x) => x.id === r.id);
                if (found) found.enabled = v;
                saveAutomations(next);
              }),
              el("button", { type: "button", class: "btn btn-ghost small", text: "Edit", onclick: () => { state.editingAuto = { kind: "rules", id: r.id }; renderAutomations(); } }),
              el("button", {
                type: "button",
                class: "btn btn-ghost small",
                text: "Remove",
                onclick: () => {
                  const next = cloneAutomations();
                  next.rules = next.rules.filter((x) => x.id !== r.id);
                  saveAutomations(next);
                },
              }),
            ]),
          ]);
        });
    blocks.push(el("div", { class: "card stack-sm" }, rows));
  }

  viewRoot.replaceChildren(el("div", { class: "stack-md" }, blocks));
}

async function renderAppTab(id) {
  const mod = state.modules.find((m) => m.config.id === id);
  if (!mod) {
    viewRoot.replaceChildren(el("div", { class: "card empty-box", text: "App module not found." }));
    return;
  }
  unmountActiveApp();

  if (mod.config.uiMode === "esmodule" && mod.config.uiEntry) {
    viewRoot.classList.add("app-mode");
    const cssHref = `/api/apps/${encodeURIComponent(id)}/assets/app.css`;
    const link = el("link", { rel: "stylesheet", href: cssHref, "data-hub-app-css": id });
    document.head.appendChild(link);
    state.activeAppCssId = id;

    const host = el("div", { class: "app-esmodule-host" });
    viewRoot.replaceChildren(host);
    try {
      const imported = await import(mod.config.uiEntry);
      if (typeof imported.mount !== "function") {
        throw new Error("ES module does not export mount()");
      }
      const unmountFn = await imported.mount(host, {
        apiBase: `/api/apps/${encodeURIComponent(id)}`,
        embedded: true,
        toast: showToast,
      });
      state.activeAppUnmount = typeof unmountFn === "function" ? unmountFn : imported.unmount || null;
    } catch (err) {
      host.replaceChildren(el("div", { class: "card empty-box", text: `Failed to load ${id}: ${err.message}` }));
    }
    return;
  }

  viewRoot.classList.add("app-mode");
  viewRoot.replaceChildren(
    el("iframe", {
      class: "app-frame",
      src: `/api/apps/${encodeURIComponent(id)}/`,
      title: mod.config.name || id,
    })
  );
}

async function fetchAudit() {
  try {
    const resp = await api("GET", "/api/audit?limit=60");
    state.audit = (resp.events || []).slice().reverse();
  } catch {
    state.audit = [];
  }
}

function renderSystem() {
  const modRows = state.modules.length === 0
    ? [el("p", { class: "muted small", text: "No modules registered in modules.d/." })]
    : state.modules.map((m) =>
        el("div", { class: "row-between", style: "padding:6px 0;border-bottom:1px solid var(--outline)" }, [
          el("div", { class: "stack-sm", style: "gap:2px" }, [
            el("div", { class: "row" }, [
              el("span", { class: `status-dot${m.online ? " online" : ""}` }),
              el("strong", { text: m.config.id }),
              el("span", { class: "pill", text: m.config.class }),
            ]),
            el("span", { class: "mono small dim", text: m.config.endpoint }),
            !m.online && m.lastError ? el("span", { class: "small muted", text: m.lastError }) : null,
          ]),
          el("button", {
            type: "button",
            class: "btn btn-danger small",
            text: "Remove",
            onclick: async () => {
              if (!window.confirm(`Remove module "${m.config.id}"?`)) return;
              try {
                await api("DELETE", `/api/modules/${encodeURIComponent(m.config.id)}`);
              } catch (err) {
                showToast(err.message, true);
              }
            },
          }),
        ])
      );

  const loadErrRows = state.loadErrors.map((e) =>
    el("div", { class: "small", style: "color:var(--danger-fg)", text: `Load error (${e.file}): ${e.error}` })
  );

  const idInput = el("input", { class: "field", placeholder: "id (e.g. desk-rgb or netlock)" });
  const classSel = el("select", { class: "field" }, [
    el("option", { value: "device", text: "Class A — Device / Service" }),
    el("option", { value: "app", text: "Class B — Sovereign App" }),
  ]);
  const urlInput = el("input", { class: "field", placeholder: "http://127.0.0.1:9101 or unix:///..." });
  const nameInput = el("input", { class: "field", placeholder: "Optional display name" });
  const uiModeSel = el("select", { class: "field hidden" }, [
    el("option", { value: "iframe", text: "UI Mode: iframe" }),
    el("option", { value: "esmodule", text: "UI Mode: esmodule" }),
  ]);
  const uiEntryInput = el("input", { class: "field hidden", placeholder: "ES module URL (e.g. /api/apps/netlock/assets/app.js)" });
  const classAInput = el("input", { class: "field hidden", placeholder: "Optional Class A URL (e.g. http://127.0.0.1:8765/hub)" });
  const tokenInput = el("input", { class: "field", placeholder: "Optional outbound bearer token" });
  const probePreview = el("p", { class: "small muted hidden" });

  classSel.addEventListener("change", () => {
    const isApp = classSel.value === "app";
    uiModeSel.classList.toggle("hidden", !isApp);
    uiEntryInput.classList.toggle("hidden", !isApp);
    classAInput.classList.toggle("hidden", !isApp);
  });

  const probeBtn = el("button", {
    type: "button",
    class: "btn",
    text: "Probe",
    onclick: async () => {
      probePreview.classList.remove("hidden");
      probePreview.textContent = "Probing…";
      try {
        const mf = await api("POST", "/api/modules/probe", {
          endpoint: urlInput.value.trim(),
          bearerToken: tokenInput.value.trim(),
        });
        if (!idInput.value.trim() && mf.id) idInput.value = mf.id;
        if (!nameInput.value.trim() && mf.name) nameInput.value = mf.name;
        probePreview.textContent = `Found "${mf.name || mf.id}" (${(mf.entities || []).length} entities)`;
      } catch (err) {
        probePreview.textContent = `Probe failed: ${err.message}`;
      }
    },
  });

  const addBtn = el("button", {
    type: "button",
    class: "btn btn-primary",
    text: "Add Module",
    onclick: async () => {
      try {
        await api("POST", "/api/modules", {
          id: idInput.value.trim(),
          class: classSel.value,
          name: nameInput.value.trim(),
          endpoint: urlInput.value.trim(),
          enabled: true,
          bearerToken: tokenInput.value.trim(),
          uiMode: classSel.value === "app" ? uiModeSel.value : "",
          uiEntry: classSel.value === "app" ? uiEntryInput.value.trim() : "",
          classAEndpoint: classSel.value === "app" ? classAInput.value.trim() : "",
        });
        idInput.value = "";
        urlInput.value = "";
        nameInput.value = "";
        tokenInput.value = "";
        probePreview.classList.add("hidden");
      } catch (err) {
        showToast(err.message, true);
      }
    },
  });

  const auditRows = state.audit.length === 0
    ? [el("p", { class: "muted small", text: "No audit events yet." })]
    : state.audit.map((ev) => {
        const dt = new Date(ev.timestampMs);
        const ts = `${String(dt.getHours()).padStart(2, "0")}:${String(dt.getMinutes()).padStart(2, "0")}:${String(dt.getSeconds()).padStart(2, "0")}`;
        return el("div", { class: "audit-row" }, [
          el("div", { class: "row-between" }, [
            el("span", { class: "mono dim", text: `${ts} · ${ev.actor}${ev.moduleId ? " · " + ev.moduleId : ""}` }),
            el("span", { class: "pill", text: ev.outcome }),
          ]),
          el("div", { class: "muted", text: `${ev.action}${ev.detail ? ": " + ev.detail : ""}` }),
        ]);
      });

  viewRoot.replaceChildren(
    el("div", { class: "sys-grid" }, [
      el("div", { class: "card stack-sm" }, [
        el("div", { class: "row-between" }, [
          el("strong", { text: "Modules" }),
          el("button", {
            type: "button",
            class: "btn small",
            text: "Reload",
            onclick: () => api("POST", "/api/reload").catch((e) => showToast(e.message, true)),
          }),
        ]),
        ...loadErrRows,
        ...modRows,
      ]),
      el("div", { class: "card stack-sm" }, [
        el("strong", { text: "Add Module" }),
        classSel,
        urlInput,
        idInput,
        nameInput,
        uiModeSel,
        uiEntryInput,
        classAInput,
        tokenInput,
        probePreview,
        el("div", { class: "row" }, [probeBtn, addBtn]),
      ]),
      el("div", { class: "card stack-sm" }, [
        el("div", { class: "row-between" }, [
          el("strong", { text: "Activity" }),
          el("button", {
            type: "button",
            class: "btn small",
            text: "Refresh",
            onclick: () => fetchAudit().then(() => renderSystem()),
          }),
        ]),
        ...auditRows,
      ]),
    ])
  );
}

loginForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  loginStatus.classList.add("hidden");
  loginSubmit.disabled = true;
  try {
    state.session = await api("POST", "/api/login", { password: loginPassword.value });
    showShell();
  } catch (err) {
    loginStatus.textContent = err.message;
    loginStatus.classList.remove("hidden");
  } finally {
    loginSubmit.disabled = false;
  }
});

logoutBtn.addEventListener("click", async () => {
  await api("POST", "/api/logout").catch(() => {});
  const sess = await api("GET", "/api/session").catch(() => ({ passwordConfigured: true }));
  state.session = sess;
  showLogin(Boolean(sess.passwordConfigured));
});

async function boot() {
  try {
    const sess = await api("GET", "/api/session");
    state.session = sess;
    if (sess.authenticated) showShell();
    else showLogin(Boolean(sess.passwordConfigured));
  } catch (err) {
    showLogin(false, err.message);
  }
}

boot();
