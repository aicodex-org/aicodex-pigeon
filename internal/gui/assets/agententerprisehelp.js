const chatEndpoint = "/v1/chat/completions";
const apiBase = "/v1";
const vscode = ["In Copilot Chat, add a custom OpenAI-compatible Chat Completions endpoint.", chatEndpoint, "Endpoint"];
const workbuddy = ["In WorkBuddy, add a custom OpenAI-compatible Chat Completions model.", chatEndpoint, "Endpoint"];
const setups = {
  vscode,
  "vscode-insiders": vscode,
  vscodium: vscode,
  openclaw: ["Add a custom provider in OpenClaw with the openai-completions API type.", apiBase, "Base URL"],
  grok: ["Add a custom model in Grok Build with api_backend set to chat_completions. Select it with /model.", apiBase, "Base URL"],
  zcode: ["In ZCode, add a custom provider and choose OpenAI Chat Completions as its API format.", "", "Base URL"],
  pencil: ["In Pencil, add a custom provider with the OpenAI Completions API type. Restart Pencil to reload the model picker.", apiBase, "Base URL"],
  workbuddy,
  "workbuddy-ai": workbuddy,
};

// The enterprise caller key is usable on the local gateway listener. An
// advertised LAN-only address cannot be used for these instructions.
function loopbackGateway() {
  let url;
  try { url = new URL(state.gateway); } catch { return ""; }
  if (url.protocol !== "http:" || url.username || url.password ||
      !/^(localhost|127(?:\.\d+){3}|\[::1\])$/.test(url.hostname)) return "";
  return url.origin;
}

export function showEnterpriseHelp(a) {
  const [step, suffix, addressLabel] = setups[kindOf(a)] || [
    "If {agent} supports custom providers, add one that uses OpenAI Chat Completions.", apiBase, "Base URL",
  ];
  const gateway = loopbackGateway();
  const ed = el("div", "editor agent-enterprise-help");
  const head = el("div", "ehead");
  head.append(icon(a.icon), el("b", "", t("Configure {agent} for AICodex Gateway", { agent: a.name })));
  ed.append(head,
    el("p", "lib-confirm", t("Create a named key in Gateway keys and authorize the exact enterprise models the agent will use.")),
    el("p", "lib-confirm", t(step, { agent: a.name })));
  if (gateway) {
    const address = el("p", "lib-confirm");
    address.append(t(addressLabel) + " ", el("code", "", gateway + suffix));
    ed.append(address);
  } else {
    ed.append(el("p", "lib-confirm", t("Use the loopback address shown on the Gateway page.")));
  }
  ed.append(el("p", "lib-confirm", t("Enter the full model ID from Pigeon, such as aicodex-gateway/<model-id>. Use the named local gateway key as the API key.")));
  const bar = el("div", "bar");
  const done = el("button", "text", t("Done"));
  done.onclick = cancelAsk;
  const keys = el("button", "text primary", t("Gateway keys"));
  keys.onclick = () => show("gateway").catch(statusErr);
  bar.append(el("span", "grow"), done, keys);
  ed.append(bar);
  confirmAsk = ed;
  openModal(ed);
  $("#modal").classList.add("lib");
}
