// The desktop rail manages the same account as Providers.
const account = document.getElementById("enterprise-account");
if (account && !web) mountEnterpriseAccount(account);

function mountEnterpriseAccount(mount) {
  const person = "M8 7.7a2.4 2.4 0 1 0 0-4.8 2.4 2.4 0 0 0 0 4.8z M3.2 13.1c.6-2.3 2.5-3.6 4.8-3.6s4.2 1.3 4.8 3.6";
  const trigger = el("button", "primary-rail-button enterprise-account-button");
  trigger.type = "button";
  trigger.id = "enterprise-account-button";
  trigger.setAttribute("aria-haspopup", "dialog");
  trigger.setAttribute("aria-expanded", "false");
  const indicator = el("span", "enterprise-account-indicator");
  const triggerIcon = el("span", "enterprise-account-icon");
  triggerIcon.setAttribute("aria-hidden", "true");
  triggerIcon.append(svg(person, 16, 1.35), indicator);
  const label = el("span", "primary-rail-label");
  trigger.append(triggerIcon, label);
  mount.append(trigger);

  const dialog = el("section", "enterprise-account-dialog");
  dialog.id = "enterprise-account-dialog";
  dialog.hidden = true;
  dialog.setAttribute("role", "dialog");
  trigger.setAttribute("aria-controls", dialog.id);
  const title = el("h2");
  title.id = "enterprise-account-title";
  dialog.setAttribute("aria-labelledby", title.id);
  const close = el("button", "text enterprise-account-close");
  close.type = "button";
  close.append(svg(CROSS, 16, 1.6));
  close.onclick = () => dismiss();
  const head = el("header", "enterprise-account-head");
  const content = el("div", "enterprise-account-content");
  head.append(icon(AICODEX_GATEWAY), title, close);
  dialog.append(head, content);
  document.body.append(dialog);

  const leagsoftServer = "https://ai.leagsoft.com";
  const isLeagsoft = (server) => server.trim().replace(/\/+$/, "").toLowerCase() === leagsoftServer;
  const presets = [
    { v: leagsoftServer, name: "Leagsoft", note: leagsoftServer },
    { v: "", name: "Custom gateway URL", note: "" },
  ];
  let controller, loadingController, loadError = "", reading, readError = "", lastStatus;
  let draftServer = null, customDraft = null;
  let confirmingRemoval = false;
  const addressMenu = () => protoMenu && dialog.contains(protoMenu.anchor) ? protoMenu : null;
  const snapshot = () => providers && !providers.last ? providers : providersEarly?.got;
  const status = () => {
    const data = snapshot();
    return data?.fileError ? undefined : data?.aicodexGateway;
  };

  function signInForm(a, name) {
    const form = el("form", "enterprise-account-form");
    const field = el("div", "enterprise-account-address");
    const fieldHead = el("div", "enterprise-account-address-head");
    const addressLabel = el("label", "", t("Gateway URL"));
    addressLabel.id = "enterprise-account-server-label";
    const address = input(draftServer ?? (a.server || leagsoftServer), "", "url");
    address.id = "enterprise-account-server";
    addressLabel.htmlFor = address.id;
    address.onkeydown = null;
    const preset = el("button", "text action enterprise-account-preset");
    preset.id = "enterprise-account-preset";
    preset.type = "button";
    menuOpener(preset);
    const presetLabel = el("span");
    presetLabel.id = "enterprise-account-preset-label";
    preset.setAttribute("aria-labelledby", `${addressLabel.id} ${presetLabel.id}`);
    preset.append(presetLabel, svg(CHEV, 11, 1.6));
    fieldHead.append(addressLabel, preset);
    field.append(fieldHead, address);
    const signin = el("button", "text primary", t("Sign in to {name}", { name }));
    signin.id = "enterprise-account-signin";
    signin.type = "submit";
    const selected = () => presets[isLeagsoft(address.value) ? 0 : 1];
    const drawAddress = () => {
      presetLabel.textContent = t(selected().name);
      signin.disabled = !address.value.trim();
    };
    address.oninput = () => { draftServer = address.value; drawAddress(); };
    preset.onclick = () => {
      if (addressMenu()?.anchor === preset) return closeProtoMenu();
      openProtoMenu(preset, presets, selected().v, (value) => {
        if (value && !isLeagsoft(address.value)) customDraft = address.value;
        if (value || isLeagsoft(address.value)) {
          const savedCustom = a.server && !isLeagsoft(a.server) ? a.server : "";
          address.value = draftServer = value || (customDraft ?? savedCustom);
          drawAddress();
        }
        (value ? preset : address).focus(NO_SCROLL);
      }, "Gateway URL", "enterprise-account-preset-menu", "right");
    };
    drawAddress();
    form.noValidate = true; // The gateway validates and reports why it refused an address.
    form.onsubmit = (event) => {
      event.preventDefault();
      if (!signin.disabled) controller.startAICodexGatewaySignin(address.value.trim(), { fromRail: true });
    };
    const actions = el("div", "enterprise-account-actions");
    actions.append(signin);
    if (a.configured) actions.append(removeButton());
    form.append(field, actions);
    return form;
  }

  function action(label, id, onclick, style = "action") {
    const button = el("button", "text " + style, t(label));
    button.id = "enterprise-account-" + id;
    button.type = "button";
    button.onclick = onclick;
    return button;
  }

  function removeButton() {
    return action("Remove sign-in", "remove", () => {
      confirmingRemoval = true;
      render();
      content.querySelector("#enterprise-account-keep")?.focus(NO_SCROLL);
    }, "action danger");
  }

  function keepSignIn() {
    confirmingRemoval = false;
    render();
    content.querySelector("#enterprise-account-remove")?.focus(NO_SCROLL);
  }

  function removalConfirmation() {
    const confirmation = el("div", "enterprise-account-summary");
    const explanation = el("p", "enterprise-account-status", t("This signs out and clears the gateway settings saved on this device."));
    explanation.id = "enterprise-account-removal-note";
    const actions = el("div", "enterprise-account-actions");
    const remove = action("Confirm sign-in removal", "confirm-remove", () => {
      confirmingRemoval = false;
      draftServer = customDraft = null;
      controller.aicodexGatewayChange("remove");
    }, "action danger");
    remove.setAttribute("aria-describedby", explanation.id);
    actions.append(action("Cancel", "keep", keepSignIn), remove);
    confirmation.append(explanation, actions);
    return confirmation;
  }

  function signedInStatus(a) {
    draftServer = customDraft = null;
    const identity = el("p", "enterprise-account-identity", [t("Signed in"), a.displayName].filter(Boolean).join(" · "));
    identity.setAttribute("role", "status");
    const models = a.error || !a.modelCount ? controller.aicodexGatewayState(a)
      : t(a.modelCount === 1 ? "{n} authorized model" : "{n} authorized models", { n: a.modelCount });
    const state = el("p", "enterprise-account-status", [t(a.enabled ? "Enabled" : "Not enabled"), models].join(" · "));
    if (a.error) state.classList.add("enterprise-account-error");
    const summary = el("div", "enterprise-account-summary");
    summary.append(identity, state);
    if (a.server) summary.append(el("p", "enterprise-account-status", [t("Gateway URL"), a.server].join(" · ")));
    if (!a.enabled) summary.append(el("p", "enterprise-account-status", t("Enable the gateway on the Providers page.")));
    const actions = el("div", "enterprise-account-actions");
    actions.append(
      action("Sign in again", "relogin", () => controller.startAICodexGatewaySignin(a.server, { fromRail: true }), "primary"),
      action("Sign out", "signout", () => controller.aicodexGatewayChange("signout")),
      removeButton(),
    );
    summary.append(actions);
    return summary;
  }

  function render() {
    const a = status(), signedIn = !!a?.credentialPresent;
    const name = t("AICodex Gateway");
    const signIn = t("Sign in to {name}", { name });
    const triggerName = signedIn ? `${signIn}, ${t("Signed in")}` : signIn;
    label.textContent = t("Sign in");
    trigger.setAttribute("aria-label", triggerName);
    trigger.title = triggerName;
    indicator.hidden = !signedIn;
    noteAccount(a?.displayName);
    if (dialog.hidden) return;

    title.textContent = name;
    close.setAttribute("aria-label", t("Close"));
    close.title = t("Close");
    const active = document.activeElement, menu = addressMenu();
    const focused = menu?.box.contains(active) ? menu.anchor : content.contains(active) ? active : null;
    if (menu) closeProtoMenu();
    const nodes = [];
    const pending = controller?.aicodexGatewayPending();
    if (!controller || !a || (!pending && (reading || readError))) {
      const problem = loadError || readError;
      const feedback = el("p", problem ? "enterprise-account-error" : "", problem || t("Loading…"));
      feedback.setAttribute("role", problem ? "alert" : "status");
      nodes.push(feedback);
      if (problem) {
        const retry = el("button", "text", t("Try again"));
        retry.type = "button";
        retry.onclick = prepare;
        nodes.push(retry);
      }
    } else {
      const feedback = controller.aicodexGatewaySigninFeedback();
      if (pending) {
        const waiting = feedback || el("p", "", t("Loading…"));
        if (!feedback) waiting.setAttribute("role", "status");
        nodes.push(waiting);
      } else {
        if (feedback) nodes.push(feedback);
        if (!a.configured) confirmingRemoval = false;
        nodes.push(confirmingRemoval ? removalConfirmation() : signedIn ? signedInStatus(a) : signInForm(a, name));
      }
    }
    content.replaceChildren(...nodes);
    if (focused) {
      const previous = focused.id ? content.querySelector("#" + CSS.escape(focused.id))
        : focused.dataset.accountAction ? content.querySelector(`[data-account-action="${focused.dataset.accountAction}"]`) : null;
      (previous && !previous.disabled ? previous : close).focus(NO_SCROLL);
    }
  }

  window.syncEnterpriseAccount = (draw = false) => {
    const next = JSON.stringify(status());
    if (!draw && next === lastStatus) return;
    lastStatus = next;
    render();
  };

  function prepare() {
    if (!controller && !loadingController) {
      loadError = "";
      loadingController = import("./aicodexgateway.js").then((module) => {
        controller = module;
      }, (error) => { loadError = error.message; }).finally(() => { loadingController = null; render(); });
    }
    if (!reading && !controller?.aicodexGatewayPending()) {
      readError = "";
      reading = Promise.resolve(loadingController).then(async () => {
        if (!controller || controller.aicodexGatewayPending()) return;
        if (status()) await controller.refreshAICodexGatewayAccount();
        else await loadProviders();
        if (!status() && !controller.aicodexGatewayPending()) readError = snapshot()?.fileError || t("Could not read the enterprise account status.");
      }).catch((error) => { readError = error.message; }).finally(() => { reading = null; window.syncEnterpriseAccount(true); });
    }
    render();
  }

  function dismiss(restoreFocus = true) {
    if (dialog.hidden) return;
    if (addressMenu()) closeProtoMenu();
    dialog.hidden = true;
    trigger.setAttribute("aria-expanded", "false");
    draftServer = customDraft = null;
    confirmingRemoval = false;
    if (restoreFocus) trigger.focus(NO_SCROLL);
  }

  trigger.onclick = () => {
    if (!dialog.hidden) return dismiss();
    dialog.hidden = false;
    trigger.setAttribute("aria-expanded", "true");
    prepare();
    (content.querySelector("#enterprise-account-server") || close).focus(NO_SCROLL);
  };
  function escape(event) {
    if (dialog.hidden || event.key !== "Escape") return;
    event.preventDefault();
    event.stopPropagation();
    if (confirmingRemoval) keepSignIn();
    else dismiss();
  }
  trigger.addEventListener("keydown", escape);
  dialog.addEventListener("keydown", escape);
  const outside = (event) => {
    if (!dialog.hidden && !dialog.contains(event.target) && !trigger.contains(event.target)
        && !addressMenu()?.box.contains(event.target)) dismiss(false);
  };
  document.addEventListener("pointerdown", outside, true);
  document.addEventListener("focusin", outside);
  document.querySelectorAll("#primary-agent, #primary-settings").forEach((button) => button.addEventListener("click", outside));
  new MutationObserver(render).observe(document.documentElement, { attributeFilter: ["lang"] });
  render();
}
