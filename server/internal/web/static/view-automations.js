import { state, uiFlags, viewRoot } from "./state.js";
import { buildToggle, el, isEntityVisible } from "./dom.js";
import { cancelAllScenes, cancelScene, runScene, saveAutomations } from "./api.js";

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
    if (uiFlags.activeDrillClose === closePop) uiFlags.activeDrillClose = null;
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
    if (uiFlags.activeDrillClose && uiFlags.activeDrillClose !== closePop) uiFlags.activeDrillClose();
    uiFlags.activeDrillClose = closePop;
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
      el("option", { value: "true", selected: value === true, text: "On" }),
      el("option", { value: "false", selected: value === false, text: "Off" }),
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
      placeholder: ent.unit || "0",
      value: typeof value === "number" ? value : "",
      oninput: () => onChange(inp.value === "" ? undefined : Number(inp.value)),
    });
    return inp;
  }
  if (ent.type === "string" && (ent.options || []).length > 0) {
    return buildDrilldownBox({
      value: typeof value === "string" ? value : "",
      placeholder: "App or package…",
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

function buildTargetPicker({ target, sceneId = "", value, writableOnly, allowScenes = false, excludeSceneId = "", onUpdate }) {
  const mods = modulesWithEntities(writableOnly);
  const availScenes = allowScenes
    ? (state.automations?.scenes || []).filter((sc) => sc.id !== excludeSceneId)
    : [];
  const dot = String(target || "").indexOf(".");
  const initMod = dot > 0 ? target.slice(0, dot) : "";
  const initEnt = dot > 0 ? target.slice(dot + 1) : "";
  const knownMod = mods.some((m) => m.config.id === initMod);

  let curMod = sceneId && allowScenes ? "__scene__" : (!target ? "" : (knownMod ? initMod : "__custom__"));
  let curEnt = curMod === initMod ? initEnt : "";
  let curCustom = curMod === "__custom__" ? target : "";
  let curScene = curMod === "__scene__" ? sceneId : "";
  let curVal = value;

  const wrap = el("div", { class: "auto-picker-grid" });

  const render = () => {
    const modOpts = [
      el("option", { value: "", selected: curMod === "", text: "Module…" }),
    ];
    if (allowScenes) {
      modOpts.push(el("option", {
        value: "__scene__",
        selected: curMod === "__scene__",
        disabled: availScenes.length === 0 && curMod !== "__scene__",
        text: "Scene",
      }));
    }
    modOpts.push(
      ...mods.map((m) => el("option", {
        value: m.config.id,
        selected: curMod === m.config.id,
        text: m.manifest?.name || m.config.name || m.config.id,
      })),
      el("option", { value: "__custom__", selected: curMod === "__custom__", text: "Custom…" })
    );

    const modSel = el("select", {
      class: "field",
      onchange: () => {
        curMod = modSel.value;
        curEnt = "";
        curCustom = "";
        curScene = "";
        curVal = undefined;
        onUpdate("", undefined, "");
        render();
      },
    }, modOpts);

    if (curMod === "__scene__") {
      wrap.classList.add("no-val");
      const sceneBox = buildDrilldownBox({
        value: curScene,
        placeholder: "Scene…",
        disabled: availScenes.length === 0,
        tree: availScenes.map((sc) => ({
          id: sc.id,
          label: sc.name || sc.id,
          value: sc.id,
          sub: sc.template ? "Template" : "",
        })),
        mode: "flat",
        onSelect: (sid) => {
          curScene = sid;
          onUpdate("", undefined, sid);
          render();
        },
      });
      wrap.replaceChildren(modSel, sceneBox);
      return;
    }

    if (curMod === "__custom__") {
      wrap.classList.remove("no-val");
      const custTarget = el("input", {
        class: "field",
        placeholder: "module.entity",
        value: curCustom,
        oninput: () => { curCustom = custTarget.value.trim(); onUpdate(curCustom, curVal, ""); },
      });
      const custVal = buildValueControl(null, curVal, (v) => { curVal = v; onUpdate(curCustom, curVal, ""); });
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
        onUpdate(curMod && curEnt ? `${curMod}.${curEnt}` : "", undefined, "");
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
        ? buildValueControl(entMeta, curVal, (v) => { curVal = v; onUpdate(`${curMod}.${curEnt}`, curVal, ""); })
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

function buildSceneEditor(existing, draftOverride = null) {
  const source = draftOverride || existing;
  const draft = source
    ? JSON.parse(JSON.stringify(source))
    : { id: "", name: "", template: false, steps: [{ target: "", value: undefined, delayMs: 0 }] };
  const isNew = !existing;

  const nameIn = el("input", {
    class: "field",
    placeholder: "Name",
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
        title: "Delay (s)",
        oninput: () => { st.delayMs = Math.max(0, Math.round(Number(delIn.value || 0) * 1000)); },
      });
      return el("div", { class: "auto-step-row" }, [
        buildTargetPicker({
          target: st.target || "",
          sceneId: st.sceneId || "",
          value: st.value,
          writableOnly: true,
          allowScenes: true,
          excludeSceneId: isNew ? "" : draft.id,
          onUpdate: (t, v, sid) => {
            if (sid) {
              st.sceneId = sid;
              delete st.target;
              delete st.value;
            } else {
              delete st.sceneId;
              st.target = t;
              st.value = v;
            }
          },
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
          if (draft.steps.length === 1 && !draft.steps[0].target && !draft.steps[0].sceneId) draft.steps = captured;
          else draft.steps.push(...captured);
          renderSteps();
        },
      }, [
        el("option", { value: "", selected: true, text: "+ Capture" }),
        ...captureMods.map((m) => el("option", {
          value: m.config.id,
          text: m.manifest?.name || m.config.name || m.config.id,
        })),
      ])
    : null;

  return el("div", { class: "card stack-sm" }, [
    el("div", { class: "row-between" }, [
      el("strong", { text: isNew ? "New Scene" : "Edit Scene" }),
      el("div", { class: "row", style: "gap:8px" }, [
        el("span", { class: "small muted", text: "Template" }),
        buildToggle(Boolean(draft.template), false, (v) => { draft.template = v; }),
      ]),
    ]),
    nameIn,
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
  const draft = existing
    ? JSON.parse(JSON.stringify(existing))
    : { id: "", name: "", enabled: true, days: [1, 2, 3, 4, 5, 6, 7], time: "21:00", sceneId: "", target: "", value: undefined };
  const isNew = !existing;

  const nameIn = el("input", { class: "field", placeholder: "Name", value: draft.name, oninput: () => { draft.name = nameIn.value; } });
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

  const picker = buildTargetPicker({
    target: draft.target || "",
    sceneId: draft.sceneId || "",
    value: draft.value,
    writableOnly: true,
    allowScenes: true,
    onUpdate: (t, v, sid) => {
      if (sid) {
        draft.sceneId = sid;
        draft.target = "";
        draft.value = undefined;
      } else {
        draft.sceneId = "";
        draft.target = t;
        draft.value = v;
      }
    },
  });

  return el("div", { class: "card stack-sm" }, [
    el("strong", { text: isNew ? "New Schedule" : "Edit Schedule" }),
    nameIn,
    el("div", { class: "row-between wrap" }, [daysRow, timeIn]),
    picker,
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
          if (draft.sceneId) {
            draft.target = "";
            draft.value = undefined;
          } else {
            draft.sceneId = "";
          }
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

  const nameIn = el("input", { class: "field", placeholder: "Name", value: draft.name, oninput: () => { draft.name = nameIn.value; } });
  const opSel = el("select", { class: "field", onchange: () => { draft.whenOp = opSel.value; } },
    ["eq", "neq", "gt", "gte", "lt", "lte"].map((o) => el("option", { value: o, selected: draft.whenOp === o, text: o }))
  );
  const forIn = el("input", { type: "number", class: "field", min: 0, placeholder: "0", value: (draft.forMs || 0) / 1000, oninput: () => { draft.forMs = Math.max(0, Math.round(Number(forIn.value || 0) * 1000)); } });
  const coolIn = el("input", { type: "number", class: "field", min: 0, placeholder: "0", value: (draft.cooldownMs || 0) / 60000, oninput: () => { draft.cooldownMs = Math.max(0, Math.round(Number(coolIn.value || 0) * 60000)); } });
  const afterIn = el("input", { type: "time", class: "field", value: guardAfter, onchange: () => { guardAfter = afterIn.value; } });
  const beforeIn = el("input", { type: "time", class: "field", value: guardBefore, onchange: () => { guardBefore = beforeIn.value; } });
  const sceneSel = el("select", { class: "field", onchange: () => { draft.thenSceneId = sceneSel.value; } }, [
    el("option", { value: "", selected: !draft.thenSceneId, text: "Scene…" }),
    ...scenes.map((sc) => el("option", {
      value: sc.id,
      selected: draft.thenSceneId === sc.id,
      text: `${sc.name || sc.id}${sc.template ? " · Template" : ""}`,
    })),
  ]);

  return el("div", { class: "card stack-sm" }, [
    el("strong", { text: isNew ? "New Rule" : "Edit Rule" }),
    nameIn,
    el("div", { class: "dim small", text: "When" }),
    buildTargetPicker({
      target: draft.whenEntity,
      value: draft.whenValue,
      writableOnly: false,
      onUpdate: (t, v) => { draft.whenEntity = t; draft.whenValue = v; },
    }),
    el("div", { class: "auto-pair-grid" }, [
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Op" }), opSel]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Hold (s)" }), forIn]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Cooldown (m)" }), coolIn]),
    ]),
    el("div", { class: "auto-pair-grid" }, [
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "After" }), afterIn]),
      el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Before" }), beforeIn]),
    ]),
    el("div", { class: "entity-row" }, [el("span", { class: "entity-label", text: "Then" }), scenes.length ? sceneSel : el("span", { class: "dim small", text: "No scenes." })]),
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

export function renderAutomations() {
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
      blocks.push(buildSceneEditor(scenes.find((s) => s.id === state.editingAuto.id), state.editingAuto.draft || null));
    } else if (state.editingAuto.kind === "schedules") {
      blocks.push(buildScheduleEditor(schedules.find((s) => s.id === state.editingAuto.id)));
    } else {
      blocks.push(buildRuleEditor(rules.find((r) => r.id === state.editingAuto.id)));
    }
  }

  const sceneLabel = (id) => scenes.find((x) => x.id === id)?.name || id;

  if (tab === "scenes") {
    const rows = scenes.length === 0
      ? [el("p", { class: "muted small", text: "No scenes." })]
      : scenes.map((sc) => {
          const active = runMap.get(sc.id);
          const totalSec = ((sc.steps || []).reduce((a, st) => a + (st.delayMs || 0), 0) / 1000);
          const meta = `${sc.steps.length} step${sc.steps.length === 1 ? "" : "s"}${totalSec > 0 ? ` · ${totalSec}s` : ""}`;
          return el("div", { class: "auto-row" }, [
            el("div", { class: "stack-sm", style: "gap:2px" }, [
              el("div", { class: "row", style: "gap:8px" }, [
                el("strong", { text: sc.name || sc.id }),
                sc.template ? el("span", { class: "pill", text: "Template" }) : null,
              ]),
              el("span", { class: "dim small mono", text: active ? `running ${active.completedSteps}/${active.totalSteps} · ${meta}` : meta }),
            ]),
            el("div", { class: "row" }, [
              !sc.template
                ? el("button", { type: "button", class: `btn small${active ? " btn-danger" : ""}`, text: active ? "Cancel" : "Run", onclick: () => (active ? cancelScene(sc.id) : runScene(sc.id)) })
                : null,
              el("button", {
                type: "button",
                class: "btn btn-ghost small",
                text: "Duplicate",
                onclick: () => {
                  state.editingAuto = {
                    kind: "scenes",
                    id: null,
                    draft: {
                      id: "",
                      name: `${sc.name || sc.id} Copy`,
                      template: Boolean(sc.template),
                      steps: JSON.parse(JSON.stringify(sc.steps || [])),
                    },
                  };
                  renderAutomations();
                },
              }),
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
      ? [el("p", { class: "muted small", text: "No schedules." })]
      : schedules.map((sch) => {
          const dest = sch.sceneId
            ? sceneLabel(sch.sceneId)
            : (sch.value !== undefined && sch.value !== null ? `${sch.target}=${formatAutoValue(sch.value)}` : sch.target);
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
      ? [el("p", { class: "muted small", text: "No rules." })]
      : rules.map((r) => {
          const dest = r.thenSceneId ? sceneLabel(r.thenSceneId) : `${(r.thenSteps || []).length} step(s)`;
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
