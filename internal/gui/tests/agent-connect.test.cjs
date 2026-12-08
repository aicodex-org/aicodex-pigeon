// Run with Node's test runner and Playwright on the module path; see README.md.
// The owner: an agent is connected to magpie with a switch, and its models
// are picked in the agent itself. An agent magpie has models for gets a
// switch, off while magpie isn't in its config, saying so under its name;
// switching it on posts agents/connect and the row says where in the agent
// magpie's models are picked (Codex's /model). Switching it off asks first
// in the app's own dialog and posts agents/disconnect. An agent with none of
// magpie's models (Cursor) has no switch. No click moves the page. In
// English and Chinese; no backend, the API is faked here.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, "../assets");
const options = [{ value: "gpt-5.4", label: "GPT-5.4" }, { value: "relay/m1", label: "m1", ref: "relay/m1", note: "Relay · via magpie" }];
const fresh = () => ({
  agents: [
    { id: "codex", name: "Codex", icon: "generic", path: "/fixture/codex", fields: [{ key: "model", label: "model", value: "gpt-5.4", options }] },
    { id: "cursor", name: "Cursor", icon: "generic", path: "/fixture/cursor", fields: [{ key: "model", label: "model", value: "auto", options: [{ value: "auto", label: "Auto" }] }] },
  ],
  profiles: [],
});

function server(lang, posts, cur = fresh(), enterprise) {
  const reply = (route) => route.fulfill({ json: { ...cur, settings: { lang, theme: "light", guideHidden: true, ...cur.settings } } });
  return async (route) => {
    const req = route.request(), url = new URL(req.url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:${!enterprise}};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return reply(route);
    if (enterprise && url.pathname === `/api/agents/enterprise/${enterprise.id || "workbuddy-ai"}`) {
      if (req.method() === "GET") return json(enterprise);
      const body = req.postDataJSON();
      posts.push(body);
      const a = cur.agents.find((x) => x.id === (enterprise.id || "workbuddy-ai"));
      if (!enterprise.beside) a.wired = true;
      if (enterprise.single) a.enterpriseOnly = true;
      a.managedByMagpie = false;
      a.enterpriseModels = body.models?.length || 0;
      cur.connected = { how: body.disconnect ? "enterprise-disconnected" : "enterprise" };
      enterprise = { ...enterprise, selected: body.models || [], handoff: false };
      return reply(route);
    }
    const act = url.pathname.match(/^\/api\/agents\/(connect|disconnect|handoff)\/([\w-]+)$/);
    if (act) {
      posts.push(url.pathname);
      cur = JSON.parse(JSON.stringify(cur));
      const a = cur.agents.find((x) => x.id === act[2]);
      if (act[1] === "handoff") {
        a.wired = true;
        a.fields[0].value = "magpie";
        delete a.magpieHandoff;
        delete a.managedByMagpie;
      }
      else if (act[1] === "connect") { a.wired = true; a.fields[0].value = "relay/m1"; }
      else { delete a.wired; a.fields[0].value = "gpt-5.4"; }
      return reply(route);
    }
    if (url.pathname === "/api/usage/quotas") return json([]);
    if (url.pathname === "/api/groups") return json({ groups: [] });
    if (url.pathname === "/api/plugins") return json({ plugins: [] });
    if (url.pathname === "/api/agents/cli") return json({ agents: {}, pending: false });
    if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    await route.fulfill({ body: await fs.readFile(file), contentType });
  };
}

const words = {
  en: { off: "Not connected · Codex uses its own settings", on: "Connected · pick Pigeon's models with /model in Codex", go: "Disconnect", done: /Codex is connected to Pigeon/ },
  zh: { off: "未接入 · 用 Codex 自己的设置", on: "已接入 · 在 Codex 里用 /model 选 Pigeon 的模型", go: "断开", done: /Codex 已接入 Pigeon/ },
};
const row = (id) => `.row.agent[data-id="${id}"]`;
const launch = (engine) => engine === "webkit" ? webkit.launch() : chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "chromium" });

for (const engine of (process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"])) {
  test(`${engine}: the Agent introduction uses Pigeon in all supported languages`, async (t) => {
    const browser = await launch(engine);
    t.after(() => browser.close());
    for (const lang of ["en", "zh", "zh-TW", "ja", "de"]) {
      await t.test(lang, async (t) => {
        const page = await browser.newPage({ viewport: { width: 980, height: 620 }, reducedMotion: "reduce" });
        t.after(() => page.close());
        const posts = [];
        await page.route("**/*", server(lang, posts));
        await page.goto("http://magpie.test/?view=agents");
        const lead = page.locator("#agentsLead");
        await lead.locator(".ag-lead-h").waitFor();
        assert.match(await lead.innerText(), /Pigeon/);
        assert.doesNotMatch(await lead.innerText(), /magpie/i);

        await page.locator(`${row("codex")} .ag-conn`).click();
        await lead.locator("b", { hasText: /^Pigeon$/ }).waitFor();
        assert.doesNotMatch(await lead.innerText(), /magpie|\{product\}/i);
        assert.equal((await lead.innerText()).includes("Switch an agent on"), lang === "en");
        assert.deepEqual(posts, ["/api/agents/connect/codex"]);
      });
    }
  });

  for (const lang of ["en", "zh"]) {
    const w = words[lang];
    test(`${engine} ${lang}: an agent's switch connects it to Pigeon and back`, async (t) => {
      const browser = await launch(engine);
      t.after(() => browser.close());
      const page = await (await browser.newContext({ viewport: { width: 980, height: 520 }, reducedMotion: "reduce" })).newPage();
      page.setDefaultTimeout(5000);
      page.setDefaultNavigationTimeout(60000);
      const errors = [], posts = [], dialogs = [];
      page.on("pageerror", (e) => errors.push(e.message));
      page.on("dialog", (d) => { dialogs.push(d.message()); d.dismiss(); });
      await page.route("**/*", server(lang, posts));
      await page.goto("http://magpie.test/?view=agents");
      await page.locator(`${row("codex")} .ag-conn`).waitFor();
      const missing = await page.evaluate(() => [
        "Not connected · {agent} uses its own settings",
        "Connected · pick magpie's models with {cmd} in {agent}",
        "Connected · magpie's models are in {agent}'s model list",
        "Connect {agent} to magpie",
        "Connected · switch off to put back what {agent} had before magpie",
        "Switch on and {agent}'s model list gets magpie's models",
        "{agent} is connected to magpie",
      ].filter((k) => !I18N.zh[k]));
      assert.deepEqual(missing, [], "every string has its Chinese");
      const tops = () => page.evaluate(() => [document.scrollingElement.scrollTop, document.querySelector("#view-agents")?.scrollTop]);
      const top = await tops();
      const sw = () => page.locator(`${row("codex")} .ag-conn`);
      const said = () => page.locator(`${row("codex")} .ag-st`).textContent();

      assert.equal(await page.locator(`${row("cursor")} .ag-conn`).count(), 0, "nothing of magpie's to connect it to");
      assert.equal(await sw().getAttribute("role"), "switch");
      assert.equal(await sw().getAttribute("aria-checked"), "false");
      assert.equal(await said(), w.off);

      await sw().click();
      await page.waitForFunction((r) => document.querySelector(r + " .ag-conn")?.getAttribute("aria-checked") === "true", row("codex"));
      assert.deepEqual(posts, ["/api/agents/connect/codex"]);
      assert.equal(await said(), w.on);
      assert.match(await page.locator("#status").textContent(), w.done);

      // off asks first, in the app's own dialog
      await sw().click();
      const ask = page.locator(".editor.disconnect-ask");
      await ask.waitFor();
      assert.deepEqual(posts, ["/api/agents/connect/codex"], "switching off asks before it posts");
      await ask.locator(".bar button", { hasText: w.go }).click();
      await ask.waitFor({ state: "detached" });
      await page.waitForFunction((r) => document.querySelector(r + " .ag-conn")?.getAttribute("aria-checked") === "false", row("codex"));
      assert.deepEqual(posts, ["/api/agents/connect/codex", "/api/agents/disconnect/codex"]);
      assert.equal(await said(), w.off);
      assert.deepEqual(await tops(), top, "no click moved the page");
      assert.deepEqual(dialogs, [], "no native dialog");
      assert.deepEqual(errors, []);
    });
  }

  test(`${engine} zh: moving WorkBuddy AI from Magpie requires confirmation`, async (t) => {
    const browser = await launch(engine);
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(5000);
    const posts = [], errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const cur = fresh();
    cur.agents.push({
      id: "workbuddy-ai", name: "WorkBuddy AI", icon: "workbuddy-color", path: "/fixture/models.json",
      fields: [{ key: "provider", value: "", options: [{ value: "magpie", label: "magpie" }] }],
      signIns: [{ user: "fixture", active: true }], menu: true, models: { shown: 1, listed: 1 },
      managedByMagpie: true, magpieHandoff: true,
    });
    cur.agents.push({ ...cur.agents.at(-1), id: "workbuddy", name: "WorkBuddy", magpieHandoff: false });
    await page.route("**/*", server("zh", posts, cur));
    await page.goto("http://magpie.test/?view=agents");
    const agent = page.locator(row("workbuddy-ai"));
    const sw = agent.getByRole("switch");
    const confirm = page.getByRole("alertdialog", { name: "将 WorkBuddy AI 切换到信鸽？" });
    await sw.waitFor();
    assert.equal(await sw.getAttribute("aria-label"), "切换到信鸽");
    assert.match(await agent.locator(".ag-st").textContent(), /已配置到 Magpie/);
    assert.equal(await agent.locator(".ag-who").count(), 1);
    const blocked = page.locator(row("workbuddy"));
    assert.equal(await blocked.getByRole("switch").isDisabled(), true);
    assert.match(await blocked.locator(".ag-st").textContent(), /请先在 Magpie 中断开/);
    await sw.click();
    await confirm.waitFor();
    assert.match(await confirm.textContent(), /备份 models\.json.*重新打开 WorkBuddy AI/);
    assert.deepEqual(posts, []);
    await confirm.getByRole("button", { name: "取消" }).click();
    await confirm.waitFor({ state: "detached" });
    assert.deepEqual(posts, []);
    assert.equal(await sw.getAttribute("aria-checked"), "false");

    await sw.click();
    await confirm.getByRole("button", { name: "切换到信鸽" }).click();
    await agent.getByRole("switch", { checked: true }).waitFor();
    assert.deepEqual(posts, ["/api/agents/handoff/workbuddy-ai"]);
    assert.match(await page.locator("#status").textContent(), /WorkBuddy AI 已接入信鸽/);
    assert.deepEqual(errors, []);
  });

  for (const { handoff, ordinary = false } of [{ handoff: false }, { handoff: true }, { handoff: true, ordinary: true }]) {
    test(`${engine} zh: WorkBuddy AI connects to explicitly chosen enterprise models (handoff=${handoff}, ordinary=${ordinary})`, async (t) => {
      const browser = await launch(engine);
      t.after(() => browser.close());
      const page = await browser.newPage({ viewport: { width: 1280, height: 1024 }, reducedMotion: "reduce" });
      page.setDefaultTimeout(5000);
      const posts = [], errors = [];
      page.on("pageerror", (e) => errors.push(e.message));
      const models = ["gpt-6.1-sol", "gpt-6.2-sol"].map((label) => ({ label, ref: "aicodex-gateway/" + label }));
      const ordinaryCount = ordinary ? 1 : 0;
      const cur = { served: 2 + ordinaryCount, settings: { guideHidden: !ordinary }, profiles: [], agents: [{
        id: "workbuddy-ai", name: "WorkBuddy AI", icon: "workbuddy-color",
        fields: [{ key: "provider", value: "", options: [{ value: "magpie" }] }],
        menu: true, models: { shown: ordinaryCount, listed: ordinaryCount }, enterpriseConnect: true,
        managedByMagpie: handoff, magpieHandoff: handoff && ordinary,
      }] };
      await page.route("**/*", server("zh", posts, cur, { models, handoff }));
      await page.goto("http://magpie.test/?view=agents");
      const agent = page.locator(row("workbuddy-ai"));
      const toggle = agent.getByRole("switch", { name: "接入企业模型" });
      const dialog = page.getByRole("dialog", { name: "为 WorkBuddy AI 接入企业模型" });
      if (ordinary) {
        const guide = page.locator('.guide-agent[data-id="workbuddy-ai"]');
        await guide.click();
        await dialog.getByRole("button", { name: "取消" }).click();
        await page.locator("#agentsManage .agent-more").click();
        const ordinaryAction = agent.getByRole("button", { name: "接入非企业模型" });
        await ordinaryAction.click();
        const migrate = page.getByRole("alertdialog", { name: "将 WorkBuddy AI 切换到信鸽？" });
        assert.match(await migrate.textContent(), /备份 models\.json/);
        await migrate.getByRole("button", { name: "取消" }).click();
        assert.deepEqual(posts, []);
      }
      await toggle.click();
      await dialog.waitFor();
      assert.equal(/备份 models\.json/.test(await dialog.textContent()), handoff);
      assert.equal(await dialog.getByRole("button", { name: "接入", exact: true }).isDisabled(), true);
      await dialog.getByRole("checkbox", { name: "gpt-6.1-sol" }).check();
      await dialog.getByRole("button", { name: "取消" }).click();
      assert.deepEqual(posts, []);
      assert.equal(await toggle.getAttribute("aria-checked"), "false");

      await toggle.click();
      await dialog.getByRole("checkbox", { name: "gpt-6.2-sol" }).check();
      await dialog.getByRole("button", { name: "接入", exact: true }).click();
      await agent.getByRole("switch", { checked: true }).waitFor();
      assert.deepEqual(posts, [{ models: [models[1].ref], handoff }]);
      assert.match(await page.locator("#status").textContent(), /请重新打开 WorkBuddy AI/);
      await agent.getByRole("button", { name: "企业模型", exact: true }).click();
      assert.equal(await dialog.getByRole("checkbox", { name: "gpt-6.2-sol" }).isChecked(), true);
      assert.equal(await dialog.getByRole("checkbox", { name: "gpt-6.1-sol" }).isChecked(), false);
      assert.deepEqual(errors, []);
    });
  }

  for (const { id, name, beside } of [
    { id: "claude", name: "Claude Code", beside: false },
    { id: "cc-haha", name: "cc-haha", beside: false },
    { id: "codex", name: "Codex", beside: true },
    { id: "deveco", name: "DevEco Code", beside: true },
  ]) test(`${engine} zh: ${name} authorizes enterprise models through the Agent page`, async (t) => {
    const browser = await launch(engine);
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 1280, height: 1024 }, reducedMotion: "reduce" });
    page.setDefaultTimeout(5000);
    const posts = [], errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const models = ["Model A", "Model B"].map((label, i) => ({ label, ref: `aicodex-gateway/model-${i}` }));
    const enterpriseLaunch = id === "codex" ? "codex -p pigeon-enterprise" : undefined;
    const fields = [{ key: "model", label: "Model", options: id === "codex" ? options : [] }];
    const cur = { served: 2, profiles: [], agents: [{ id, name, fields, enterpriseConnect: true, enterpriseBeside: beside,
      enterpriseLaunch, source: id === "codex" ? "chatgpt" : undefined }] };
    await page.route("**/*", server("zh", posts, cur, { id, models, beside, single: !beside, handoff: false }));
    await page.goto("http://magpie.test/?view=agents");
    const agent = page.locator(row(id));
    const action = agent.getByRole(beside ? "button" : "switch", { name: "接入企业模型", exact: true });
    const dialog = page.getByRole("dialog", { name: `为 ${name} 接入企业模型` });
    const choices = beside ? "checkbox" : "radio";
    await action.click();
    await dialog.getByRole(choices, { name: "Model A" }).check();
    await dialog.getByRole("button", { name: "取消" }).click();
    assert.deepEqual(posts, []);
    await action.click();
    await dialog.getByRole(choices, { name: "Model A" }).check();
    await dialog.getByRole(choices, { name: "Model B" }).check();
    await dialog.getByRole("button", { name: "接入", exact: true }).click();
    const edit = agent.getByRole("button", { name: "企业模型", exact: true });
    await edit.waitFor();
    assert.deepEqual(posts, [{ models: (beside ? models : models.slice(1)).map((model) => model.ref), handoff: false }]);
    if (beside) {
      assert.equal(await agent.getByRole("switch", { checked: true }).count(), 0);
      await edit.click();
      if (enterpriseLaunch) assert.match(await dialog.textContent(), /codex -p pigeon-enterprise/);
      await dialog.getByRole("button", { name: "断开企业模型" }).click();
      await action.waitFor();
      assert.deepEqual(posts.at(-1), { disconnect: true });
    } else {
      await agent.getByRole("switch", { checked: true }).waitFor();
      await edit.click();
      assert.equal(await dialog.getByRole("radio", { name: "Model B" }).isChecked(), true);
    }
    assert.deepEqual(errors, []);
  });
}
