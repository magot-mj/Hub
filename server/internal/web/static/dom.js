import { connDot, state, toastEl } from "./state.js";

export function el(tag, attrs = {}, children = []) {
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

export function showToast(msg, tone = "") {
  const mode = tone === true ? "error" : (tone || "");
  toastEl.textContent = msg;
  toastEl.classList.toggle("error", mode === "error");
  toastEl.classList.toggle("warn", mode === "warn");
  toastEl.classList.remove("hidden");
  clearTimeout(state.toastTimer);
  state.toastTimer = setTimeout(() => toastEl.classList.add("hidden"), 3200);
}

export function setConnState(mode, title) {
  connDot.className = `conn-dot${mode ? " " + mode : ""}`;
  connDot.title = title;
}

export function isEntityVisible(ent, values) {
  if (!ent.visibleWhen) return true;
  const cur = values ? values[ent.visibleWhen.entity] : undefined;
  if (ent.visibleWhen.eq !== undefined) return cur === ent.visibleWhen.eq;
  if (ent.visibleWhen.neq !== undefined) return cur !== ent.visibleWhen.neq;
  return true;
}

export function formatNumber(ent, val) {
  if (typeof val !== "number") return val ?? "—";
  const txt = ent.precision !== undefined ? val.toFixed(ent.precision) : String(Math.round(val * 100) / 100);
  return ent.unit ? `${txt} ${ent.unit}` : txt;
}

export function buildSparkline(samples) {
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

export const DEFAULT_COLOR_SWATCHES = [
  { hex: "#ffb366", label: "Warm" },
  { hex: "#ffffff", label: "White" },
  { hex: "#ff2a1a", label: "Red" },
  { hex: "#ff6a00", label: "Amber" },
  { hex: "#18e048", label: "Green" },
  { hex: "#00d4ff", label: "Cyan" },
  { hex: "#2060ff", label: "Blue" },
  { hex: "#a028ff", label: "Purple" },
];

export function loadColorSwatches(key) {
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

export function saveColorSwatches(key, list) {
  try {
    localStorage.setItem(`hub.swatches.${key}`, JSON.stringify(list));
  } catch { /* ignore storage errors */ }
}

export function clearModuleColorEdit(modId) {
  const prefix = `${modId}:`;
  for (const k of state.openColorEdit.keys()) {
    if (k.startsWith(prefix)) state.openColorEdit.delete(k);
  }
}

export function rgbHexToHS(hex) {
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

export function hsToRgbHex(h, s) {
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

export function buildToggle(checked, disabled, onChange) {
  const input = el("input", {
    type: "checkbox",
    checked: Boolean(checked),
    disabled,
    onchange: () => onChange(input.checked),
  });
  return el("label", { class: "switch" }, [input, el("span", { class: "switch-track" })]);
}
