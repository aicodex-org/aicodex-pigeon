const agent = $("#primary-agent");
const settings = $("#primary-settings");
const page = $("#view-agents");
// Each group names one shortcut, in order of the installed variants it prefers.
const quickAgentIDs = [["workbuddy-ai", "workbuddy"], ["codex"]];
const fullView = { expanded: null, top: 0 };
const quickView = { expanded: null, top: 0 };
let quick = false;
let workspace = view;

function change(next) {
  if (quick === next) return false;
  if (next) workspace = view;
  const before = quick ? quickView : fullView;
  const after = next ? quickView : fullView;
  before.top = page.hidden ? readerAt.get(page) ?? 0 : page.scrollTop;
  before.expanded = agentExpanded;
  quick = next;
  agentExpanded = after.expanded;
  agentExpandRequest++;
  closeAgentMenu();
  closeProtoMenu();
  if (held?.v === page) held = null;
  setRoom(page, 0);
  readerAt.set(page, after.top);
  page.classList.toggle("agent-quick", quick);
  document.body.classList.toggle("agent-quick", quick);
  const current = quick ? agent : settings;
  const other = quick ? settings : agent;
  current.setAttribute("aria-current", "true");
  other.removeAttribute("aria-current");
  return true;
}

function agents() {
  const found = new Map(state.agents.filter((entry) => !entry.cliMissing).map((entry) => [entry.id, entry]));
  return quickAgentIDs.map((ids) => found.get(ids.find((id) => found.has(id)))).filter(Boolean);
}

function empty(box) {
  const all = el("button", "text", t("All agents"));
  all.type = "button";
  all.onclick = () => show("agents").catch(statusErr);
  box.append(all);
}

window.primaryRail = { get quick() { return quick; }, change, agents, empty };
agent.onclick = () => show("agent-quick").catch(statusErr);
settings.onclick = (event) => {
  event.currentTarget.focus(NO_SCROLL);
  if (quick) show(workspace).catch(statusErr);
};
agent.disabled = false;
if (params.get("view") === "agent-quick") show("agent-quick").catch(statusErr);
import("./enterprise-account.js").catch(statusErr);
