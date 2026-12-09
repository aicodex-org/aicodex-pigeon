// The native shortcut shows part of the existing Agent page. The same
// configuration and restart actions work in both presentations.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(process.env.MAGPIE_ASSETS || path.join(__dirname, "../assets"));
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" };
const enterpriseModels = [
  { ref: "aicodex-gateway/enterprise-a", label: "Enterprise A" },
  { ref: "aicodex-gateway/enterprise-b", label: "Enterprise B" },
];
const normalModels = [
  { value: "relay/model-a", ref: "relay/model-a", label: "Model A" },
  { value: "relay/model-b", ref: "relay/model-b", label: "Model B" },
];
const restartError = "WorkBuddy AI is still open; it may be asking something in its window. Answer it there, or quit it, then open it again.";

function fixture({ lang = "en", international = true, web = false, codexMissing = false } = {}) {
  const theme = lang === "zh" ? "dark" : "light";
  const workbuddy = (id, name) => ({
    id, name, icon: "workbuddy-color", path: `~/.${id}/models.json`, wired: true, menu: true,
    models: { shown: 2, listed: 2 }, enterpriseConnect: true, enterpriseModels: 1,
    fields: [{ key: "provider", label: "provider", value: "magpie", options: [{ value: "magpie", label: "Pigeon" }] }],
  });
  const state = {
    agents: [
      { id: "claude", name: "Claude Code", icon: "claudecode-color", wired: true, fields: [] },
      workbuddy("workbuddy", "WorkBuddy"),
      ...(international ? [workbuddy("workbuddy-ai", "WorkBuddy AI")] : []),
      {
        id: "codex", name: "Codex", icon: "codex-color", path: "~/.codex/config.toml", wired: true,
        cliMissing: codexMissing,
        enterpriseConnect: true, enterpriseBeside: true, enterpriseLaunch: "codex -p pigeon-enterprise",
        fields: [
          { key: "model", label: "model", value: normalModels[0].value, options: normalModels },
          { key: "effort", label: "effort", value: "medium", options: [{ value: "medium", label: "Medium" }, { value: "high", label: "High" }] },
        ],
      },
    ],
    served: 2, profiles: [], settings: { lang, theme, guideHidden: true },
  };
  const calls = [];
  const selected = new Map([["workbuddy-ai", [enterpriseModels[0].ref]], ["workbuddy", [enterpriseModels[0].ref]]]);
  let restartAttempts = 0;
  return {
    calls,
    async route(route) {
      const req = route.request(), url = new URL(req.url());
      if (url.origin !== "http://magpie.test") return route.abort();
      const json = (data, status = 200) => route.fulfill({ status, json: data });
      if (url.pathname === "/boot.js") {
        return route.fulfill({
          contentType: "text/javascript",
          body: "window.bootPrefs = " + JSON.stringify({
            lang, web, theme, primaryRail: true,
            sideGateway: { url: "http://127.0.0.1:9545", boot: true, running: true },
          }) + ";",
        });
      }
      if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
      if (url.pathname === "/api/state") return json(state);
      if (url.pathname === "/api/settings") return json(state.settings);
      if (url.pathname === "/api/providers") {
        return json({ providers: [], presets: [], excluded: [], gateway: { window: true, running: true } });
      }
      if (url.pathname === "/api/groups") return json({ groups: [] });
      if (url.pathname === "/api/usage/quotas" || url.pathname === "/api/plugins/agents") return json([]);
      if (url.pathname === "/api/agents/cli") return json({ agents: {}, pending: false });
      const enterprise = url.pathname.match(/^\/api\/agents\/enterprise\/([\w-]+)$/);
      if (enterprise) {
        const id = enterprise[1], agent = state.agents.find((a) => a.id === id);
        if (req.method() === "GET") {
          return json({ selected: selected.get(id) || [], models: enterpriseModels, beside: !!agent.enterpriseBeside, handoff: false });
        }
        const body = req.postDataJSON();
        calls.push([url.pathname, body]);
        selected.set(id, body.models);
        agent.enterpriseModels = body.models.length;
        if (id === "workbuddy" || id === "workbuddy-ai") agent.appRestart = { since: new Date(Date.now() - 60000).toISOString() };
        return json({ ...state, connected: { how: "enterprise" } });
      }
      if (url.pathname === "/api/agents/restart/workbuddy-ai") {
        calls.push([url.pathname, req.postDataJSON()]);
        if (++restartAttempts === 1) return json({ error: restartError }, 409);
        delete state.agents.find((a) => a.id === "workbuddy-ai").appRestart;
        return json(state);
      }
      if (url.pathname === "/api/set") {
        const body = req.postDataJSON();
        calls.push([url.pathname, body]);
        const agent = state.agents.find((a) => a.id === body.agent);
        agent.fields.find((f) => f.key === body.field).value = body.value;
        return json(state);
      }
      if (url.pathname.startsWith("/api/")) return json({});
      const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
      try { return await route.fulfill({ body: await fs.readFile(file), contentType: types[path.extname(file)] }); }
      catch { return route.fulfill({ status: 404 }); }
    },
  };
}

async function openPage(browser, t, server, { width, platform, query }) {
  const page = await browser.newPage({ viewport: { width, height: 760 }, reducedMotion: "reduce" });
  t.after(() => page.close());
  await page.addInitScript((value) => Object.defineProperty(Navigator.prototype, "platform", { get: () => value }), platform);
  page.setDefaultTimeout(5000);
  page.setDefaultNavigationTimeout(60000);
  const errors = [];
  page.on("pageerror", (err) => errors.push(err.message));
  t.after(() => assert.deepEqual(errors, []));
  await page.route("**/*", server.route);
  await page.goto("http://magpie.test/" + query);
  return page;
}

const row = (page, id) => page.locator(`#agents .row.agent[data-id="${id}"]`);
const quickRows = (page) => page.locator("#agents .row.agent:visible").evaluateAll((items) => items.map((a) => a.dataset.id));
const words = {
  en: { details: /^Details/, list: "Model list", provider: "Provider in model names", enterprise: "Enterprise models", connect: "Connect", add: "Connect enterprise models", save: "Save", cancel: "Cancel" },
  zh: { details: /^详情/, list: "模型列表", provider: "模型名带供应商", enterprise: "企业模型", connect: "接入", add: "接入企业模型", save: "保存", cancel: "取消" },
};

async function screenshot(page, name) {
  const output = process.env.ARTIFACT_DIR;
  if (!output) return;
  await fs.mkdir(output, { recursive: true });
  await page.screenshot({ path: path.join(output, name + ".png") });
}

for (const engine of process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"]) {
  const launch = () => engine === "webkit" ? webkit.launch() : chromium.launch({ channel: process.env.PLAYWRIGHT_CHANNEL || "chromium" });

  for (const [lang, width] of [["zh", 1080], ["en", 470]]) {
    test(`${engine} ${lang}: the Agent shortcut shares settings and restarts only when needed`, async (t) => {
      const browser = await launch();
      t.after(() => browser.close());
      const server = fixture({ lang });
      const page = await openPage(browser, t, server, { width, platform: "MacIntel", query: "?view=providers" });
      const shortcut = page.locator("#primary-agent");
      const settings = page.locator("#primary-settings");
      const quick = page.locator("#view-agents.agent-quick");
      const providers = page.locator("#view-providers");
      const secondary = page.locator("#side");
      const nav = page.locator("#nav");
      const buddy = row(page, "workbuddy-ai"), codex = row(page, "codex");
      const restart = buddy.locator(".ag-restart");
      const w = words[lang];
      await providers.waitFor();
      await nav.waitFor();
      const settingsEdge = (await providers.boundingBox()).x;
      assert.equal(await secondary.isVisible(), width >= 1078);
      await shortcut.click();
      await quick.waitFor();
      await buddy.waitFor();
      for (const selector of ["#side", "#nav", "#prefs", "#sideToggle"]) {
        assert.equal(await page.locator(selector).isVisible(), false, selector + " is reserved for Settings");
      }
      const rail = await page.locator("#primary-rail").boundingBox();
      assert.ok(Math.abs((await quick.boundingBox()).x - (rail.x + rail.width)) <= 1, "the Agent page uses the space beside the main rail");
      assert.equal(await page.locator(".top .brand").isVisible(), true);
      assert.match(await page.locator("#crumb").textContent(), /Agent/);
      assert.equal(await page.locator("#crumb").isVisible(), true);
      assert.deepEqual(await quickRows(page), ["workbuddy-ai", "codex"]);
      assert.ok(await shortcut.getAttribute("aria-current"));
      assert.equal(await restart.count(), 0);
      assert.equal(await codex.locator(".ag-restart").count(), 0);
      assert.equal(await page.locator("dialog[open]").count(), 0);
      assert.equal(await page.locator("#agentsLead").isVisible(), false);
      assert.ok(await shortcut.evaluate((e) => e.getBoundingClientRect().bottom < document.querySelector("#primary-settings").getBoundingClientRect().top));
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), true);
      if (lang === "zh") await screenshot(page, `${engine}-agent-quick-zh`);

      await settings.click();
      await providers.waitFor();
      await nav.waitFor();
      assert.equal(await secondary.isVisible(), width >= 1078);
      assert.equal(await page.locator("#sideToggle").isVisible(), true);
      assert.ok(Math.abs((await providers.boundingBox()).x - settingsEdge) <= 1, "Settings restores the workspace width");
      assert.equal(new URL(page.url()).searchParams.get("view"), "providers");

      await shortcut.click();
      await buddy.getByRole("button", { name: w.details }).click();
      await buddy.locator(".ag-exp").getByText(w.list, { exact: true }).waitFor();
      assert.equal(await buddy.locator(".ag-exp").getByText(w.provider, { exact: true }).isVisible(), false);
      await buddy.getByRole("button", { name: w.enterprise, exact: true }).click();
      const picker = page.locator("dialog.enterprise-model-ask[open]");
      assert.equal(await picker.getByRole("checkbox", { name: "Enterprise A" }).isChecked(), true);
      await picker.getByRole("checkbox", { name: "Enterprise B" }).check();
      await picker.getByRole("button", { name: w.save, exact: true }).click();
      await restart.waitFor();
      assert.deepEqual(server.calls, [["/api/agents/enterprise/workbuddy-ai", { models: enterpriseModels.map((m) => m.ref), handoff: false }]]);
      if (lang === "zh") await screenshot(page, `${engine}-agent-quick-restart-zh`);

      // Returning to Settings' full Agent page sees the same change.
      await settings.click();
      await providers.waitFor();
      await page.locator('#nav [data-view="agents"]').click();
      await row(page, "claude").waitFor();
      assert.equal(await quick.isVisible(), false);
      assert.equal(await page.locator("#agentsLead").isVisible(), true);
      await restart.waitFor();
      if (lang === "zh") await screenshot(page, `${engine}-agent-settings-zh`);
      const details = buddy.getByRole("button", { name: w.details });
      if (await details.isVisible()) await details.click();
      await buddy.locator(".ag-exp").getByText(w.provider, { exact: true }).waitFor();
      await buddy.getByRole("button", { name: w.enterprise, exact: true }).click();
      await picker.waitFor();
      assert.equal(await picker.getByRole("checkbox", { name: "Enterprise B" }).isChecked(), true);
      await picker.getByRole("button", { name: w.cancel, exact: true }).click();
      await picker.waitFor({ state: "detached" });

      await codex.locator('[data-key="model"]').click();
      const normalPicker = page.locator("#pop.model-picker:not([hidden])");
      await normalPicker.getByText("Model B", { exact: true }).click();
      await normalPicker.waitFor({ state: "hidden" });
      await shortcut.click();
      await quick.waitFor();
      assert.match(await codex.locator('[data-key="model"]').textContent(), /Model B/);
      assert.deepEqual(server.calls.at(-1), ["/api/set", { agent: "codex", field: "model", value: normalModels[1].value }]);

      await codex.getByRole("button", { name: w.add, exact: true }).click();
      assert.match(await picker.textContent(), /codex -p pigeon-enterprise/);
      await picker.getByRole("checkbox", { name: "Enterprise A" }).check();
      await picker.getByRole("button", { name: w.connect, exact: true }).click();
      await codex.getByRole("button", { name: w.enterprise, exact: true }).waitFor();
      assert.deepEqual(server.calls.at(-1), ["/api/agents/enterprise/codex", { models: [enterpriseModels[0].ref], handoff: false }]);
      assert.match(await codex.locator('[data-key="model"]').textContent(), /Model B/);
      assert.equal(await codex.locator(".ag-restart").count(), 0);

      await restart.click();
      const ask = page.locator("dialog.action-confirm[open]");
      assert.match(await ask.locator("h2").textContent(), /WorkBuddy AI/);
      await ask.getByRole("button", { name: w.cancel, exact: true }).click();
      await ask.waitFor({ state: "detached" });
      assert.equal(server.calls.filter(([url]) => url.includes("/restart/")).length, 0);
      await restart.click();
      await ask.locator("button.primary").click();
      await page.locator("#status.err").waitFor();
      assert.match(await page.locator("#status").textContent(), /WorkBuddy AI/);
      assert.equal(await restart.isEnabled(), true, "the user can retry a refused restart");
      await restart.click();
      await ask.locator("button.primary").click();
      await restart.waitFor({ state: "detached" });
      assert.deepEqual(server.calls.filter(([url]) => url.includes("/restart/")), [
        ["/api/agents/restart/workbuddy-ai", {}], ["/api/agents/restart/workbuddy-ai", {}],
      ]);
      await settings.click();
      await row(page, "claude").waitFor();
      await buddy.locator(".ag-exp").getByText(w.provider, { exact: true }).waitFor();
      assert.equal(await restart.count(), 0);
    });
  }

  test(`${engine}: WorkBuddy fallback and desktop-only Agent shortcut`, async (t) => {
    const browser = await launch();
    t.after(() => browser.close());
    for (const [query, web, desktop] of [
      ["?view=agent-quick", false, true],
      ["?view=agent-quick", true, false],
      ["?mode=panel&view=agent-quick", false, false],
    ]) {
      await t.test(desktop ? "desktop deep link" : web ? "browser" : "panel", async (t) => {
        const page = await openPage(browser, t, fixture({ international: false, web }), { width: 540, platform: desktop ? "Win32" : "MacIntel", query });
        await row(page, "workbuddy").waitFor();
        assert.equal(await page.locator("#primary-agent").isVisible(), desktop);
        if (desktop) {
          assert.deepEqual(await quickRows(page), ["workbuddy", "codex"]);
          await page.reload();
          await page.locator("#view-agents.agent-quick").waitFor();
          await row(page, "workbuddy").waitFor();
          assert.deepEqual(await quickRows(page), ["workbuddy", "codex"]);
          await page.setViewportSize({ width: 1180, height: 760 });
          assert.equal(await page.locator("#side").isVisible(), false);
          assert.equal(await page.locator("#nav").isVisible(), false);
          await page.locator("#primary-settings").click();
          await page.locator("#side #nav").waitFor();
        } else {
          assert.equal(await page.locator("#view-agents.agent-quick").isVisible(), false);
          if (web) assert.notEqual(new URL(page.url()).searchParams.get("view"), "agent-quick");
        }
      });
    }
  });

  test(`${engine}: Back and Forward restore the Agent shortcut across Settings search`, async (t) => {
    const browser = await launch();
    t.after(() => browser.close());
    const page = await openPage(browser, t, fixture(), { width: 1180, platform: "MacIntel", query: "?view=agent-quick" });
    const quick = page.locator("#view-agents.agent-quick");
    await quick.waitFor();
    await page.waitForFunction(() => typeof document.querySelector("#navBack").forward === "function");
    await page.locator("#find").click();
    await page.locator("#view-settings").waitFor();
    await page.locator("#navBack").focus();
    await page.keyboard.press("Meta+BracketLeft");
    await quick.waitFor();
    assert.equal(new URL(page.url()).searchParams.get("view"), "agent-quick");
    await page.keyboard.press("Meta+BracketRight");
    await page.locator("#view-settings").waitFor();
    await page.locator("#navBack").click();
    await quick.waitFor();
  });

  test(`${engine}: the Agent shortcut omits Codex when only its settings remain`, async (t) => {
    const browser = await launch();
    t.after(() => browser.close());
    const page = await openPage(browser, t, fixture({ codexMissing: true }), { width: 1180, platform: "MacIntel", query: "?view=agent-quick" });
    await page.locator("#view-agents.agent-quick").waitFor();
    await row(page, "workbuddy-ai").waitFor();
    assert.deepEqual(await quickRows(page), ["workbuddy-ai"]);

    await page.locator("#primary-settings").click();
    await row(page, "codex").waitFor();
    assert.ok((await row(page, "codex").getAttribute("class")).split(" ").includes("gone"));
  });

  test(`${engine}: the Codex shortcut keeps its new-session reasoning effort`, async (t) => {
    const browser = await launch();
    t.after(() => browser.close());
    const server = fixture();
    const page = await openPage(browser, t, server, { width: 540, platform: "MacIntel", query: "?view=agent-quick" });
    const codex = row(page, "codex");
    await codex.getByRole("button", { name: /^Details/ }).click();
    const details = codex.locator(".ag-exp");
    await details.waitFor();
    const effort = details.locator('[data-key="effort"]');
    assert.equal(await effort.count(), 1, "the shortcut keeps the reasoning effort control");
    await effort.click();
    const range = page.locator("#pop:not([hidden]) #effortRange");
    await range.waitFor();
    assert.equal(await range.getAttribute("aria-valuetext"), "Medium");
    const saved = page.waitForResponse((response) => new URL(response.url()).pathname === "/api/set");
    await range.press("ArrowRight");
    assert.ok((await saved).ok());
    assert.deepEqual(server.calls.at(-1), ["/api/set", { agent: "codex", field: "effort", value: "high" }]);
  });
}
