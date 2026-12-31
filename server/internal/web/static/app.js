import {
  bottomNav,
  hooks,
  loginForm,
  loginPassword,
  loginStatus,
  loginSubmit,
  loginView,
  logoutBtn,
  navItems,
  shellView,
  state,
  topNav,
  viewRoot,
} from "./state.js";
import { el } from "./dom.js";
import { api, fetchAudit, startSSE, stopSSE } from "./api.js";
import { renderOverview } from "./view-overview.js";
import { renderAutomations } from "./view-automations.js";
import { renderAppTab, renderSystem, unmountActiveApp } from "./view-module.js";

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

hooks.renderOverview = renderOverview;
hooks.renderAutomations = renderAutomations;
hooks.renderNav = renderNav;
hooks.renderView = renderView;
hooks.switchTab = switchTab;
hooks.showLogin = showLogin;
hooks.showShell = showShell;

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
