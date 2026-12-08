let choosingEnterpriseModels = false;

// connectedSaid: what the switch connected an agent on, and why (#726:
// switched on, Codex kept its last pick, Claude Code started on a Sonnet
// through magpie and Antigravity on some model, with nothing to say why).
// c is agent.Connection: how the model was chosen.
const CONN_WAS = "{agent} is connected to magpie · on {model} through magpie, the model it was on";
const CONNECTED_HOW = {
  again: "{agent} is connected to magpie · back on {model}, what it was on when it was switched off",
  same: CONN_WAS,
  alike: CONN_WAS,
  default: "{agent} is connected to magpie · on {model} through magpie: it had no model set, so the first of its own",
  first: "{agent} is connected to magpie · on {model} through magpie: magpie doesn't serve the model it was on",
  remote: "{agent} is connected to magpie · on {model}, as on the remote magpie",
};
export function connectedSaid(a, c) {
  if (c?.how === "enterprise-disconnected") return t("Enterprise models disconnected");
  if (c?.how === "enterprise" && a.enterpriseLaunch) return t("Start the enterprise profile with {cmd}.", { cmd: a.enterpriseLaunch });
  if (c?.how === "enterprise") return t("Enterprise models connected · reopen {agent} to load them", { agent: a.name });
  if (a.magpieHandoff) return t("{agent} is connected to Pigeon", { agent: a.name });
  const plain = t("{agent} is connected to magpie", { agent: a.name });
  if (a.native && c?.how === "joined") return plain;
  if (c?.how === "joined") return t("{agent} is connected to magpie · it stays on its own last pick; magpie's models join its {cmd}", { agent: a.name, cmd: PICKS_IN[kindOf(a)] || "/model" });
  const now = state.agents.find((x) => x.id === a.id);
  const f = now && startField(now);
  const model = f?.value ? optionFor(f, f.value)?.label || f.value : "";
  return CONNECTED_HOW[c?.how] && model ? t(CONNECTED_HOW[c.how], { agent: a.name, model }) : plain;
}

export async function connectEnterpriseModels(a) {
  if (choosingEnterpriseModels) return null;
  choosingEnterpriseModels = true;
  try {
    const path = "agents/enterprise/" + a.id;
    const plan = await api(path);
    const change = await chooseEnterpriseModels(a, plan);
    return change ? await api(path, change) : null;
  } finally {
    choosingEnterpriseModels = false;
  }
}

function chooseEnterpriseModels(a, plan) {
  const dialog = el("dialog", "action-confirm enterprise-model-ask");
  const form = el("form");
  form.method = "dialog";
  const title = el("h2", "", t("Connect enterprise models to {agent}", { agent: a.name }));
  title.id = "enterpriseModelsTitle";
  dialog.setAttribute("aria-labelledby", title.id);
  const info = el("p", "", t("Pigeon will give this Agent a local gateway key limited to the models you select."));
  const list = el("ul", "confirm-names");
  const selected = new Set(plan.selected);
  for (const model of plan.models) {
    const li = el("li"), label = el("label"), check = el("input");
    check.type = plan.single ? "radio" : "checkbox";
    check.name = "model";
    check.value = model.ref;
    check.checked = selected.has(model.ref);
    label.append(check, " ", model.label || model.ref);
    li.append(label);
    list.append(li);
  }
  const cancel = el("button", "text", t("Cancel"));
  cancel.type = "button";
  cancel.onclick = () => dialog.close();
  const go = el("button", "text primary", t(selected.size ? "Save" : "Connect"));
  go.type = "submit";
  go.value = "connect";
  const chosen = () => new FormData(form).getAll("model");
  const update = () => { go.disabled = !chosen().length; };
  form.addEventListener("change", update);
  const bar = el("div", "bar");
  if (plan.beside && selected.size) {
    const disconnect = el("button", "text", t("Disconnect enterprise models"));
    disconnect.type = "button";
    disconnect.onclick = () => dialog.close("disconnect");
    bar.append(disconnect);
  }
  bar.append(el("span", "grow"), cancel, go);
  form.append(title, info);
  if (a.enterpriseLaunch) {
    const cmd = a.enterpriseLaunch;
    const launch = el("p", "", t("Start the enterprise profile with {cmd}.", { cmd }));
    if (selected.size) launch.append(" ", copyBtn(cmd, t("Command")));
    form.append(launch);
  }
  if (!plan.models.length) form.append(el("p", "", t("No AICodex Gateway models are available for this Agent.")));
  if (plan.handoff) form.append(el("p", "", t("Pigeon will back up models.json and replace the Magpie entries with Pigeon models. Reopen {agent} to load the new list.", { agent: a.name })));
  form.append(list, bar);
  dialog.append(form);
  dialog.addEventListener("keydown", (event) => event.stopPropagation());
  document.body.append(dialog);
  update();
  return new Promise((resolve) => {
    dialog.addEventListener("close", () => {
      const models = dialog.returnValue === "connect" ? chosen() : [];
      const change = dialog.returnValue === "disconnect" ? { disconnect: true }
        : models.length ? { models, handoff: plan.handoff } : null;
      dialog.remove();
      resolve(change);
    }, { once: true });
    dialog.showModal();
    cancel.focus({ preventScroll: true });
  });
}
