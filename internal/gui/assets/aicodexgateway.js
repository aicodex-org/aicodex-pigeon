// The Providers editor and the account panel use one enterprise sign-in attempt.
const aicodexGatewayUI = { server: null, login: null, busy: false, error: "" };
const aicodexGatewayDraw = () => {
  window.syncEnterpriseAccount?.(true);
  // A rail authorization can finish while the user is editing another
  // provider. Its next render will use the fresh account snapshot.
  if (providers && view === "providers" && (editing === AICODEX_GATEWAY ||
      (!editing && !importing && !importingApps && !confirmAsk?.isConnected))) renderProviders(true);
};
export const aicodexGatewayPending = () => aicodexGatewayUI.busy || !!aicodexGatewayUI.login;

const providerSnapshot = () => providers && !providers.last ? providers : providersEarly?.got;

function applyEnterpriseProviders(next, before) {
  const current = providerSnapshot();
  if (current && current !== before && !next.fileError) {
    const merged = { ...current, providers: [...current.providers] };
    mergeEnterpriseProviders(merged, next);
    next = merged;
  }
  if (!providers && providersEarly) providersEarly.got = next;
  else providers = next;
  latestEnterpriseProviders = next;
}

export async function refreshAICodexGatewayAccount() {
  const before = providerSnapshot(), revision = latestEnterpriseProviders;
  const next = await api("providers");
  if (latestEnterpriseProviders !== revision || aicodexGatewayPending()) return;
  if (next.fileError) throw new Error(next.fileError);
  applyEnterpriseProviders(next, before);
  aicodexGatewayDraw();
}

async function editAICodexGateway() {
  if (!await leaveDraft()) return;
  if (providers.last) {
    try { await loadProviders(); } catch (err) { statusErr(err); return; }
  }
  if (editing !== AICODEX_GATEWAY && !aicodexGatewayUI.login) {
    aicodexGatewayUI.server = null;
    aicodexGatewayUI.error = "";
  }
  reEdit(AICODEX_GATEWAY);
}

export function aicodexGatewayState(a) {
  if (!a.credentialPresent) return t("Not signed in");
  if (a.error === "model_refresh_failed") return t("Model refresh failed");
  if (a.error === "model_refresh_required") return t("Model refresh needed");
  if (a.error === "model_protocol_unsupported") return t("No compatible OpenAI models");
  if (a.error) return tHint(a.error);
  return t(a.modelCount ? "Signed in" : "No authorized models");
}

export function row(a) {
  const name = t("AICodex Gateway");
  const row = el("div", "row provider" + (a.enabled ? "" : " off") + (editing === AICODEX_GATEWAY ? " selected" : ""));
  row.dataset.id = AICODEX_GATEWAY;
  const who = el("div", "who");
  who.append(el("div", "name", name), el("div", "sub", [a.displayName, aicodexGatewayState(a), t("{n} models", { n: a.modelCount })].filter(Boolean).join(" · ")));
  if (a.displayName) noteAccount(a.displayName);
  const open = el("button", "text chev");
  open.setAttribute("aria-label", name);
  open.append(svg(CHEV_R, 11, 1.7));
  row.onclick = editAICodexGateway;
  row.append(icon(AICODEX_GATEWAY), who, drawAICodexGatewaySwitch(a), open);
  return row;
}

function drawAICodexGatewaySwitch(a) {
  const s = libSwitch("pswitch", a.enabled, t("Use {name}", { name: t("AICodex Gateway") }));
  s.disabled = !!providers?.last || !a.credentialPresent || aicodexGatewayPending();
  s.onclick = (e) => { e.stopPropagation(); aicodexGatewayChange("enable", { enabled: !a.enabled }); };
  return s;
}

export function editor(a) {
  const ui = aicodexGatewayUI;
  const ed = el("div", "editor aicodex-gateway-editor");
  const head = el("div", "ehead"), close = el("button", "text", t("Close"));
  close.onclick = () => cancelEdit();
  head.append(icon(AICODEX_GATEWAY), el("b", "", t("AICodex Gateway")), el("span", "grow"), close);
  ed.append(head);
  const server = input(ui.server ?? a.server, "https://gateway.example.com", "url");
  server.readOnly = a.credentialPresent;
  server.disabled = !!ui.login || ui.busy;
  server.oninput = () => { ui.server = server.value; };
  const account = el("div", "", [a.displayName, aicodexGatewayState(a)].filter(Boolean).join(" · "));
  if (a.displayName) noteAccount(a.displayName);
  ed.append(...field(t("Gateway URL"), server), ...field(t("Account"), account));
  if (a.configured) ed.append(...field(t("Enabled"), drawAICodexGatewaySwitch(a)));
  if (a.credentialPresent) {
    const models = providers.providers.find((p) => p.id === AICODEX_GATEWAY)?.models || [];
    const list = el("details"), count = el("summary", "", t("{n} models", { n: a.modelCount }));
    list.append(count);
    for (const model of models) list.append(el("div", "", model.name || model.id));
    ed.append(...field(t("Models"), list));
  }
  const banner = aicodexGatewaySigninFeedback();
  if (banner) ed.append(banner);
  const bar = el("div", "bar");
  const button = (label, action, style = "") => {
    const b = el("button", "text " + style, t(label));
    b.disabled = aicodexGatewayPending();
    b.onclick = action;
    return b;
  };
  if (a.configured) bar.append(button("Remove", async () => {
    if (await confirmRemoval(t("AICodex Gateway"))) aicodexGatewayChange("remove");
  }, "danger"));
  bar.append(el("span", "grow"));
  if (a.credentialPresent) bar.append(button("Refresh models", () => aicodexGatewayChange("refresh")), button("Sign out", () => aicodexGatewayChange("signout")));
  bar.append(button(a.credentialPresent ? "Sign in again" : "Sign in", () => startAICodexGatewaySignin(server.value), "primary"));
  ed.append(bar);
  return ed;
}

export function aicodexGatewaySigninFeedback() {
  const ui = aicodexGatewayUI;
  if (!ui.login && !ui.error) return null;
  const banner = el("div", "signing");
  const login = ui.login, openError = login?.openError;
  banner.setAttribute("role", ui.error || openError ? "alert" : "status");
  banner.append(el("span", "tt", ui.error ||
    (openError ? t("The sign-in page could not be opened. Copy the link into a browser on this computer.")
      : login?.linkOnly && !login.opened ? t("Copy the sign-in link into a browser on this computer.")
      : login?.nativeWindow ? t("Complete sign-in in the authorization window")
      : login?.url ? t("Complete sign-in in your browser") : t("Starting the sign-in…"))));
  if (login?.url) {
    const reopen = el("button", "text", t(login.linkOnly && !login.opened ? "Open in browser" : "Open again"));
    reopen.dataset.accountAction = "open";
    reopen.onclick = () => openAICodexGatewayBrowser(login);
    if (login.linkOnly || openError) {
      const copy = copyBtn(login.url, t("Sign-in link"));
      copy.dataset.accountAction = "copy";
      copy.title = t("Copy link");
      banner.append(copy);
    }
    banner.append(reopen);
  }
  if (login) {
    const cancel = el("button", "text", t("Cancel"));
    cancel.dataset.accountAction = "cancel";
    cancel.onclick = cancelAICodexGatewaySignin;
    banner.append(cancel);
  }
  return banner;
}

// Stop an attempt by its id even if its response arrived after Cancel.
function discardAICodexGatewaySignin(id) {
  return id ? api(`aicodex-gateway/signin/${encodeURIComponent(id)}/cancel`, {}).catch(statusErr) : Promise.resolve();
}

export function cancelAICodexGatewayEditorSignin() {
  if (!aicodexGatewayUI.login?.fromRail) cancelAICodexGatewaySignin();
}

async function cancelAICodexGatewaySignin() {
  const ui = aicodexGatewayUI, login = ui.login, before = providerSnapshot();
  if (!login) return;
  ui.login = null;
  ui.busy = true;
  ui.error = "";
  aicodexGatewayDraw();
  try {
    // Startup can still save the gateway and reserve an attempt. Wait for
    // its ID before allowing either surface to send another change.
    const id = login.id || (await login.start.catch(() => null))?.id;
    await discardAICodexGatewaySignin(id);
    // The credential may have been committed ahead of Cancel and its
    // normal completion poll. In that case fetch its model catalog.
    const stopped = id && await api(`aicodex-gateway/signin/${encodeURIComponent(id)}`).catch(() => null);
    if (stopped?.state === "done") {
      ui.server = null;
      ui.busy = false;
      await aicodexGatewayChange("refresh");
      return;
    }
    const next = await api("providers");
    applyEnterpriseProviders(next, before);
  } catch (err) {
    statusErr(err);
  } finally {
    ui.busy = false;
    aicodexGatewayDraw();
  }
}

async function openAICodexGatewayBrowser(login) {
  const ui = aicodexGatewayUI;
  if (ui.login !== login) return;
  let opened = false;
  try {
    await api("open", { url: login.url });
    opened = true;
  } catch {}
  if (ui.login !== login) return;
  login.openError = !opened;
  login.opened = opened;
  aicodexGatewayDraw();
}

export async function startAICodexGatewaySignin(server, { fromRail = false } = {}) {
  const ui = aicodexGatewayUI, login = { fromRail };
  if (ui.login || ui.busy) return;
  ui.server = server;
  ui.login = login;
  ui.error = "";
  login.start = api("aicodex-gateway/signin", { server });
  aicodexGatewayDraw();
  try {
    const started = await login.start;
    if (ui.login !== login) return;
    Object.assign(login, started);
    if (login.url && !login.linkOnly) openAICodexGatewayBrowser(login);
    aicodexGatewayDraw();
    let next = started;
    while (ui.login === login && next.state === "waiting") {
      await new Promise((resolve) => setTimeout(resolve, 750));
      if (ui.login === login) next = await api(`aicodex-gateway/signin/${encodeURIComponent(login.id)}`);
    }
    if (ui.login !== login) return;
    ui.login = null;
    if (next.state === "done") {
      ui.server = null;
      await aicodexGatewayChange("refresh");
      return;
    }
    if (next.state !== "canceled") ui.error = next.error ? tHint(t(next.error)) : t("Sign-in didn't finish");
  } catch (err) {
    if (ui.login !== login) return;
    ui.login = null;
    ui.error = t(err.message);
    ui.busy = true;
    await discardAICodexGatewaySignin(login.id);
  }
  // The entered address is saved even if the person didn't finish signing in.
  const before = providerSnapshot();
  ui.busy = true;
  try {
    const next = await api("providers");
    applyEnterpriseProviders(next, before);
  } catch (err) {
    statusErr(err);
  } finally {
    ui.busy = false;
    aicodexGatewayDraw();
  }
}

export async function aicodexGatewayChange(action, payload = {}) {
  const ui = aicodexGatewayUI;
  if (ui.busy || ui.login) return;
  ui.busy = true;
  ui.error = "";
  const before = providerSnapshot();
  aicodexGatewayDraw();
  try {
    applyEnterpriseProviders(await api("aicodex-gateway/" + action, payload), before);
    if (action === "remove") { if (editing === AICODEX_GATEWAY) editing = null; ui.server = null; }
  } catch (err) {
    ui.error = err.message;
    statusErr(err);
    try { applyEnterpriseProviders(await api("providers"), before); } catch (readErr) { statusErr(readErr); }
  } finally {
    ui.busy = false;
    aicodexGatewayDraw();
  }
}

export function add(aicodex, f, section) {
  if (!aicodex) return false;
  const enterpriseName = t("AICodex Gateway");
  if (f && !AICODEX_GATEWAY.includes(f) && !enterpriseName.toLowerCase().includes(f)) return false;
  const grid = section("Enterprise sign-in");
  const b = pickRow(AICODEX_GATEWAY, enterpriseName, editing === AICODEX_GATEWAY ? " on" : "");
  if (aicodex.configured) markAdded(b);
  b.onclick = editAICodexGateway;
  grid.append(b);
  return true;
}
