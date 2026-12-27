const state = {
  session: null,
  tab: "overview",
  modules: [],
  loadErrors: [],
  automations: { scenes: [], schedules: [], rules: [] },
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

function showToast(msg, isError = false) {
  toastEl.textContent = msg;
  toastEl.classList.toggle("error", Boolean(isError));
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
      state.ui = snap.ui || { modules: {} };
      setConnState("live", "Live");
      renderNav();
      if (!state.tab.startsWith("app:")) renderView();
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

async function sendCommand(moduleID, entityID, value) {
  try {
    const body = value === undefined ? { entity: entityID } : { entity: entityID, value };
    const res = await api("POST", `/api/modules/${encodeURIComponent(moduleID)}/command`, body);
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

function clearModuleColorEdit(modID) {
  const prefix = `${modID}:`;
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
  const modID = mod.config.id;

  if (isHeader) {
    if (ent.type === "bool" && ent.access === "rw") {
      return buildToggle(val, disabled, (v) => sendCommand(modID, ent.id, v));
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
          sendCommand(modID, ent.id, undefined);
        },
      }),
    ]);
  }

  if (ent.type === "bool") {
    if (ent.access === "rw") {
      return el("div", { class: "entity-inline" }, [
        el("span", { class: "entity-label", text: ent.label || ent.id }),
        buildToggle(val, disabled, (v) => sendCommand(modID, ent.id, v)),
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
            sendCommand(modID, ent.id, num);
          } else {
            timer = setTimeout(() => {
              lastSent = Date.now();
              sendCommand(modID, ent.id, Number(slider.value));
            }, 120);
          }
        },
        onchange: () => {
          clearTimeout(timer);
          activePointerControl = false;
          sendCommand(modID, ent.id, Number(slider.value));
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
      const trayKey = `${modID}:${ent.id}`;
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
              clearModuleColorEdit(modID);
              sendCommand(modID, ent.id, g.items[0].value);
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
              clearModuleColorEdit(modID);
              sendCommand(modID, ent.id, o.value);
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
            onclick: () => sendCommand(modID, ent.id, o.value),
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
          sendCommand(modID, ent.id, sel.value);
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
    const key = `${modID}:${ent.id}`;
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
            sendCommand(modID, ent.id, swatches[i]);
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
          sendCommand(modID, ent.id, nextHex);
        } else {
          timer = setTimeout(() => {
            lastSent = Date.now();
            sendCommand(modID, ent.id, hsToRgbHex(curH, curS));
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
                sendCommand(modID, ent.id, defHex);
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
      onchange: () => sendCommand(modID, ent.id, inp.value),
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
  const entities = (mod.manifest?.entities || []).filter((e) => isEntityVisible(e, mod.state?.values));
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
  if (scenes.length > 0) {
    sections.push(
      el("div", { class: "scenes-strip" }, scenes.map((sc) =>
        el("button", { type: "button", class: "scene-pill", text: sc.name || sc.id })
      ))
    );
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

function renderAutomations() {
  const { scenes = [], schedules = [], rules = [] } = state.automations || {};
  viewRoot.replaceChildren(
    el("div", { class: "card stack-sm" }, [
      el("strong", { text: "Automations" }),
      el("p", { class: "muted small", text: `${scenes.length} scenes · ${schedules.length} schedules · ${rules.length} event rules (Automation engine & editor arrive in Phase 3).` }),
    ])
  );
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
