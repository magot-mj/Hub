import { flushPendingRender, hooks, state, uiFlags, viewRoot } from "./state.js";
import {
  DEFAULT_COLOR_SWATCHES,
  buildSparkline,
  buildToggle,
  clearModuleColorEdit,
  el,
  formatNumber,
  hsToRgbHex,
  isEntityVisible,
  loadColorSwatches,
  rgbHexToHS,
  saveColorSwatches,
} from "./dom.js";
import { cancelAllScenes, cancelScene, runScene, sendCommand } from "./api.js";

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
        onpointerdown: () => { uiFlags.activePointerControl = true; },
        ontouchstart: () => { uiFlags.activePointerControl = true; },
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
          uiFlags.activePointerControl = false;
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
        onpointerdown: () => { uiFlags.activePointerControl = true; },
        ontouchstart: () => { uiFlags.activePointerControl = true; },
        oninput: () => { curH = Number(hueSlider.value); applyEdit(false); },
        onchange: () => { uiFlags.activePointerControl = false; curH = Number(hueSlider.value); applyEdit(true); setTimeout(flushPendingRender, 0); },
      });

      const satSlider = el("input", {
        type: "range",
        class: "range-input",
        min: 0,
        max: 100,
        step: 1,
        value: curS,
        disabled,
        onpointerdown: () => { uiFlags.activePointerControl = true; },
        ontouchstart: () => { uiFlags.activePointerControl = true; },
        oninput: () => { curS = Number(satSlider.value); applyEdit(false); },
        onchange: () => { uiFlags.activePointerControl = false; curS = Number(satSlider.value); applyEdit(true); setTimeout(flushPendingRender, 0); },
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
            onclick: () => hooks.switchTab && hooks.switchTab(`app:${mod.config.id}`),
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

export function renderOverview() {
  const sections = [];

  const scenes = (state.automations?.scenes || []).filter((sc) => !sc.template);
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
          onclick: () => hooks.switchTab && hooks.switchTab("system"),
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
