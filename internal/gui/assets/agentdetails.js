// Shared settings expanded beneath a connected Agent row.
window.connectPanel = function (a, { fields, fieldBtn, quick }) {
  const box = el("div", "ag-exp");
  const settings = el("div", "ag-settings");
  box.append(settings);
  box.onclick = (e) => e.stopPropagation();
  const kv = (k, ...v) => {
    const r = el("div", "ag-kv");
    const val = el("div", "ag-v");
    val.append(...v);
    r.append(el("div", "ag-k", k), val);
    settings.append(r);
    return val;
  };
  const line = (...parts) => {
    const l = el("div", "ag-vl");
    l.append(...parts);
    return l;
  };
  const code = (s) => el("code", "ag-code", s);
  const modelList = () => {
    if (!a.models) return;
    const chips = line();
    chips.classList.add("ag-chips");
    for (const g of a.models.by || []) {
      const c = el("span", "ag-chip");
      if (g.icons?.length) c.append(optionIcon({ icons: g.icons }));
      else if (g.icon) c.append(icon(g.icon));
      c.append(el("span", "", g.name === ROUTING_GROUPS ? t(g.name) : g.name), el("span", "n", String(g.n)));
      chips.append(c);
    }
    const hidden = a.models.listed - a.models.shown;
    if (hidden > 0) chips.append(el("span", "ag-hint", t("{n} hidden", { n: hidden })));
    const pick = el("button", "ag-quiet");
    pick.type = "button";
    pick.append(el("span", "", t("Pick")));
    pick.append(el("span", "chev", svg(CHEV_R, 10, 1.6)));
    pick.onclick = (ev) => openAgentModels(a, pick, ev);
    holdAgentModels(a, pick);
    chips.append(pick);
    const v = kv(t("Model list"), chips);
    // the app's menu takes only so many models, or has no effort to pick
    // for some (modelCountJSON.Menu, .Unleveled): menucap.js
    if (a.models.shown > a.models.menu || a.models.unleveled) modDraw("menuCaps", () => import("./menucap.js"), () => v.append(...menuCaps(a)));
    if (a.id === "claude-desktop") v.append(desktopLongestLine());
  };
  const newSessions = () => {
    // each setting named, as the tray panel's opened rows name them
    for (const b of fields.querySelectorAll(":scope > .field")) {
      const f = a.fields.find((x) => x.key === b.dataset.key);
      if (f && !b.querySelector(":scope > .k")) b.prepend(el("span", "k", t(f.label)));
      if (f?.key === "effort" && kindOf(a) === "claude") { tierOwn(a, b); maxSaid(b, f.value); }
    }
    // Cursor Private Inference's are magpie's own (#1003)
    kv(t(a.id === "cursor-local" ? "Settings" : "New sessions"), line(fields));
  };

  // where it picks, and when the copies running take it
  const at = PICKS_IN[kindOf(a)];
  const showHints = !quick || !isWorkBuddy(a);
  if (showHints && (at || STARTS_WITH.has(kindOf(a)))) {
    const parts = [];
    // the command in the words as code, wherever the language puts it
    const said = (s, cmd) => { const [pre, post] = t(s, { agent: a.name }).split("{cmd}"); return line(pre, code(cmd), post || ""); };
    if (kindOf(a) === "claude") parts.push(said("New sessions take it; switch the tiers in {cmd}.", "/model"));
    // its own models still there beside magpie's (Codex on ChatGPT)
    else if (a.joined) parts.push(said("Reopen {agent}: its own models stay in {cmd}, and magpie's join them.", at));
    else if (STARTS_WITH.has(kindOf(a))) parts.push(said("Reopen {agent}, then pick any model in {cmd}.", at));
    else parts.push(said("Pick any model in {agent}'s {cmd}.", at));
    if (staleNow(a)) {
      const w = line();
      w.classList.add("ag-warn");
      w.append(el("span", "ag-dot"), el("span", "", t(a.stale === 1 ? "1 running {agent} still has the old list" : "{n} running {agent} still have the old list", { n: a.stale, agent: a.name })));
      const later = el("button", "ag-quiet", t("Got it"));
      later.type = "button";
      later.onclick = () => { staleSeen[a.id] = a.stale; renderAgents(); };
      w.append(later);
      parts.push(w);
      // which copy is left, and how it is reopened
      for (const c of a.staleCopies || []) {
        const how = STALE_HOW[c.kind];
        if (!how) continue;
        const [pre, post] = t(how[0], { agent: a.name, when: ago(c.since), app: c.app || "" }).split("{cmd}");
        const l = line(pre, ...(how[1] ? [code(how[1]), post || ""] : []));
        l.classList.add("ag-stale-copy");
        // Codex's daemon, restarted here when the user says
        if (c.kind === "daemon" && a.id === "codex") l.append(daemonRestart());
        if (c.kind === "app" && a.id === "codex" && c.bundle) l.append(appReopen(c.bundle));
        parts.push(l);
      }
    }
    // on magpie while its ChatGPT account is used up, and what is off
    if (a.appOut) {
      const w = line(el("span", "ag-dot"), el("span", "", appOutSaid(a)));
      w.classList.add("ag-warn", "ag-app-out");
      // its own line: WebKit sized a wrapped flex line to the text alone,
      // and the next line lay over the button
      parts.unshift(w, line(keepChatGPT(a), alwaysMagpie(a)));
    }
    if (a.appBack) {
      const w = line(el("span", "ag-dot"), el("span", "", appBackSaid(a)));
      w.classList.add("ag-warn", "ag-app-back");
      parts.unshift(w, line(appBackRestart()));
    }
    kv(t("In {agent}", { agent: a.name }), ...parts);
  } else if (showHints && menuFromList(a)) {
    const p = [line(t("{agent}'s model menu lists the models picked here; switch among them there. It reads the list as it starts: quit and reopen it after a change.", { agent: a.name }))];
    // its 3p window has no Chinese (GZXYMH on X)
    if (a.id === "claude-desktop" && /^zh/.test(locale)) p.push(el("div", "ag-vl ag-warn ag-desktop-lang")), p[1].append(el("span", "ag-dot"), el("span", "", t("On magpie, Desktop shows Anthropic's gateway window, which has no Chinese; disconnect it for Chinese.")));
    kv(t("In {agent}", { agent: a.name }), ...p);
  } else if (showHints && AIR_KINDS.has(kindOf(a))) kv(t("In {agent}", { agent: a.name }), ...airSaid(a, line));
  if (quick) {
    modelList();
    if (fields) {
      const defaults = isWorkBuddy(a) ? ["model", "provider"] : ["model", "effort"];
      for (const child of [...fields.children]) if (!defaults.includes(child.dataset.key)) child.remove();
      if (fields.childElementCount) newSessions();
    }
    return box;
  }
  // Claude Magpie.app (#5671), macOS only
  if (a.id === "claude-desktop" && a.isolated) kv(t("Separate app"), desktopIsolatedLine(a.isolated), ...(a.isolated.on ? [isoLazy("desktopIsolatedMore", a.isolated)] : []));
  // Hermes's other profiles and its side tasks' models, drawn by
  // hermesrows.js, which Details imports before it first opens
  if (a.fields.some(hermesBot)) window.hermesRows?.(a, kv, line, fieldBtn);
  // Claude Code's tiers, each with the /model that picks it
  if (kindOf(a) === "claude") {
    const tiers = a.fields.filter((f) => TIERS.includes(f.label) && f.options.length);
    const hint = { opus: "/model opus", sonnet: "/model sonnet", haiku: "/model haiku", fable: "/model fable" };
    const also = { sonnet: " · " + t("the default tier"), haiku: " · " + t("also for small background tasks") };
    // a tier's own effort (#536) or the subagents', while there are levels
    // to pick; unset, at the effort Claude Code asks for (off: no model)
    const effortBtn = (e, off) => {
      const b = fieldBtn(off ? { ...e, value: "" } : e, "ag-eff");
      b.disabled = !!off;
      b.title = t("{label}: {value}", { label: t(e.label), value: off ? t("default") : e.value ? effortName(optionFor(e, e.value) || { value: e.value }) : t("the effort Claude Code asks for") }) + (off ? "\n" + t("Set a subagent model first") : "");
      if (TIER_EFFORTS.includes(e.label)) tierSaid(b, e.value);
      b.setAttribute("aria-label", b.title);
      return b;
    };
    const rows = tiers.map((f) => {
      const l = line(el("span", "ag-tier", f.label[0].toUpperCase() + f.label.slice(1)), fieldBtn(f, "ag-pick"));
      const e = a.fields.find((x) => x.label === f.label + " effort" && (x.options.length || x.value));
      if (e) l.append(effortBtn(e));
      l.append(el("span", "ag-hint", (hint[f.label] || "") + (also[f.label] || "")));
      return l;
    });
    const sub = a.fields.find((f) => f.label === "subagents" && (f.options.length || f.value));
    if (sub) {
      const l = line(el("span", "ag-tier", t("Subagents")), fieldBtn(sub, "ag-pick"));
      const e = a.fields.find((x) => x.label === SUB_EFFORT && (x.options.length || x.value));
      if (e) l.append(effortBtn(e, !sub.value));
      rows.push(l);
    }
    // the model its auto mode classifier runs on; unset, Claude Code's own
    const auto = a.fields.find((f) => f.label === AUTO_MODE && (f.options.length || f.value));
    if (auto) rows.push(line(el("span", "ag-tier", t("Auto mode")), fieldBtn(auto, "ag-pick"), el("span", "ag-hint", t("the model that checks each action in auto mode"))));
    // the model its advisor (/advisor) asks; unset, off
    const adv = a.fields.find((f) => f.label === ADVISOR && (f.options.length || f.value));
    if (adv) rows.push(line(el("span", "ag-tier", t("Advisor")), fieldBtn(adv, "ag-pick"), el("span", "ag-hint", "/advisor")));
    if (rows.length) kv(t("Tiers"), ...rows);
    const main = a.fields.find((f) => f.key === "model");
    const hasSub = main?.options.some((o) => (o.ref || "").startsWith("claude/"));
    if (hasSub) kv(t("Claude models"), line(t("Your Claude subscription is in magpie; picking a claude-* model goes through it as before")));
    else {
      const add = el("button", "ag-quiet accent", t("Add a Claude subscription"));
      add.type = "button";
      add.onclick = () => addProviderFromAgents();
      kv(t("Claude models"), line(t("claude-* models need a Claude subscription in magpie"), add));
    }
  }
  // Kimi Code's subagents ([secondary_model]; XiaoLing_Arisa on X): their
  // line, drawn by kimisub.js, which Details imports before it first opens
  // (a row drawn open from the start imports it here)
  if (subLine(a)) { const v = kv(t("Subagents")), d = () => v.append(kimiSubLine(a, line, fieldBtn)); window.kimiSubLine ? d() : import("./kimisub.js").then(d, () => {}); }
  modelList();
  // A setting per agent, over the global Provider in model names.
  if (a.models && !a.noNames) {
    const v = kv(t("Provider in model names")), put = () => v.append(line(agentSuffixPick(a)));
    window.agentSuffixPick ? put() : import("./agentsuffix.js").then(put, () => {});
  }
  // which API magpie's models are asked on, in the app's menu; an api
  // typed in its file by hand shows as it is (xiaomanweiman on X)
  const f = a.fields.find(protocolField);
  if (f?.options.length) {
    const b = el("button", "field ag-pick ag-protocol"), c = el("span", "chev");
    b.append(el("span", "v" + (f.value ? "" : " empty"), t(optionFor(f, f.value)?.label || f.value)), c);
    c.append(svg(CHEV, 11, 1.7));
    b.dataset.key = f.key;
    b.onclick = (ev) => openPicker(a, f, b, ev);
    kv(t("Protocol"), line(b));
  }
  if (fields) newSessions();
  if (a.native) for (const [key, detail] of Object.entries(a.native.fields || {})) {
    if (detail.detail) { const f = a.fields.find((x) => x.key === key); kv(t(f?.label || key), line(t(detail.detail))); }
  }
  if (CONNECT_COST[kindOf(a)]) kv(t("Once connected"), line([].concat(CONNECT_COST[kindOf(a)]).map((s) => t(s)).join(" ")));
  // its own settings (agentPrefRows), shown once read
  const own = agentPrefsOf(a);
  if (own) {
    const list = el("div", "list prefs ag-prefs");
    homeAgentPrefRows();
    list.append(...own.map((id) => $("#" + id)));
    if (a.telemetry) list.append(telemetryRow(a));
    ompAdvisorIn(list, a);
    kv(t("Settings"), list);
    agentCompactIn(list, own, a);
    if (!prefs) {
      list.hidden = true;
      loadSettings().then(() => { list.hidden = false; }, statusErr);
    }
  }
  if (a.launch) {
    const cp = el("button", "ag-quiet", t("Copy"));
    cp.type = "button";
    cp.onclick = () => copy(a.launch, t("Launch command"), null, t("Copied — run it to start {name} on magpie", { name: a.name }));
    // a function magpie gave the user's shells starts it (agy): typed in a
    // new terminal; the command is for one open before
    if (a.typed) {
      kv(t("Start it with"), line(code(a.typed), el("span", "ag-hint", t("in a new terminal"))));
      kv(t("In a terminal open now"), line(code(a.launch), cp));
    } else kv(t("Start it with"), line(code(a.launch), cp));
  }
  // the files magpie changed, and the way back
  const foot = el("div", "ag-foot");
  const files = el("span", "ag-files");
  const view = el("button", "ag-quiet");
  view.type = "button";
  view.hidden = true;
  const diff = el("div", "ag-diff-box");
  diff.hidden = true;
  view.onclick = () => {
    diff.hidden = !diff.hidden;
    view.firstChild.textContent = diff.hidden ? t("View") : t("Hide changes");
    view.classList.toggle("open", !diff.hidden);
  };
  view.append(el("span", "", t("View")));
  view.append(el("span", "chev", svg(CHEV_R, 10, 1.6)));
  const off = el("button", "ag-quiet red", t("Disconnect and restore"));
  off.type = "button";
  off.onclick = () => askDisconnect(a);
  foot.append(files, view, el("span", "grow"), off);
  box.append(foot, diff);
  const fill = (changes) => {
    if (!changes?.length) return;
    files.replaceChildren(t("Changed "));
    changes.forEach((c, i) => {
      if (i) files.append(" · ");
      files.append(el("span", "ag-path", i ? c.path.split("/").pop() : c.path));
    });
    view.hidden = false;
    diff.replaceChildren(changesList(changes));
  };
  if (previews[a.id]) fill(previews[a.id]);
  loadPreview(a).then((preview) => fill(preview.changes), () => {});
  return box;
};
