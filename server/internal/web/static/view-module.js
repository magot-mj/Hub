import { state, viewRoot } from "./state.js";
import { el, showToast } from "./dom.js";
import { api, fetchAudit } from "./api.js";

export function unmountActiveApp() {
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

export async function renderAppTab(id) {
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

export function renderSystem() {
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
