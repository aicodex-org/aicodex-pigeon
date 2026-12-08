// The desktop card owns the enterprise login, model refresh and enable
// switch. The browser fixture never leaves the fake origin.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = process.env.MAGPIE_ASSETS || path.resolve(__dirname, "../assets");
const gateway = "https://enterprise.example";
const root = "/api/aicodex-gateway";
const empty = { configured: false, enabled: false, credentialPresent: false, modelCount: 0, server: "" };
const model = { id: "enterprise-model", name: "Enterprise Model", on: true };
const relay = { id: "ordinary", name: "Ordinary Relay", models: [], agents: [], key: { set: true, masked: "sk-…test" } };
const enterpriseModule = (r) => new URL(r.url()).pathname === "/aicodexgateway.js";

function fixture(lang, calls, shared = false, signInError = "", options = {}) {
  const aicodex = { ...empty };
  let models = [];
  const snapshot = () => ({ providers: [relay, ...(aicodex.credentialPresent ? [{ id: "aicodex-gateway", name: "AICodex Gateway", models, agents: [], off: !aicodex.enabled, key: {} }] : [])], presets: [], excluded: [], aicodexGateway: aicodex, gateway: { running: true, window: true } });
  let attempt = 0, refresh = 0;
  return async (route) => {
    const req = route.request(), pathname = new URL(req.url()).pathname;
    const json = (data) => route.fulfill({ json: data });
    if (pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = ${JSON.stringify({ lang, theme: "light", web: shared })};` });
    if (pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (pathname === "/api/providers") return json(snapshot());
    if (pathname === "/api/groups") return json({ groups: [], pools: [] });
    if (pathname === "/api/open") {
      calls.push(["open", req.postDataJSON()]);
      return json({});
    }
    if (pathname === root + "/signin") {
      attempt++;
      calls.push(["signin", req.postDataJSON()]);
      Object.assign(aicodex, { configured: true, server: gateway });
      if (signInError) return route.fulfill({ status: 400, json: { error: signInError } });
      if (options.nativeWindow) return json({ id: `flow-${attempt}`, state: "waiting", nativeWindow: true });
      return json({ id: `flow-${attempt}`, state: "waiting", url: "https://auth.example/authorize" });
    }
    if (pathname === root + "/signin/flow-1" && !options.nativeWindow) return json({ state: "waiting" });
    if (pathname === root + "/signin/flow-1/cancel") {
      calls.push(["cancel"]);
      return route.fulfill({ status: 204 });
    }
    if (pathname === root + "/signin/flow-2" || options.nativeWindow && pathname === root + "/signin/flow-1") {
      Object.assign(aicodex, { credentialPresent: true, displayName: "M•••" });
      return json({ state: "done" });
    }
    if (pathname.startsWith(root + "/")) {
      const action = pathname.slice(root.length + 1), data = req.postDataJSON();
      calls.push([action, data]);
      if (action === "refresh") {
        const latest = options.catalogs?.[refresh++] ?? { models: [model] };
        models = latest.models ?? [];
        Object.assign(aicodex, { modelCount: models.length, error: latest.error ?? "" });
        if (latest.error === "model_refresh_failed") {
          return route.fulfill({ status: 500, json: { error: "The gateway model refresh failed." } });
        }
      }
      if (action === "enable") aicodex.enabled = data.enabled;
      if (action === "signout") Object.assign(aicodex, { enabled: false, credentialPresent: false, displayName: "", modelCount: 0 });
      if (action === "remove") Object.assign(aicodex, { ...empty });
      return json(snapshot());
    }
    if (pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, pathname === "/" ? "index.html" : pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404 }); }
  };
}

const strings = ["AICodex Gateway", "Sign in", "Sign out", "Not signed in", "Complete sign-in in your browser", "Gateway URL", "Open again", "Cancel", "Remove"];
const engines = process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"];
const languages = process.env.LANGS?.split(/[ ,]+/) ?? ["en", "zh", "zh-TW", "ja", "de"];

for (const engine of engines) {
  for (const lang of languages) {
    test(`${engine} ${lang}: the enterprise card signs in, enables, signs out and removes`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const page = await (await browser.newContext({ viewport: { width: 900, height: 760 }, reducedMotion: "reduce" })).newPage();
      page.setDefaultTimeout(7000);
      const errors = [], calls = [];
      let moduleAsked = 0;
      page.on("request", (r) => { if (enterpriseModule(r)) moduleAsked++; });
      page.on("pageerror", (e) => errors.push(e.message));
      await page.route("**/*", fixture(lang, calls));
      await page.goto("http://magpie.test/?view=providers");
      const w = await page.evaluate(([lang, strings]) => Object.fromEntries(strings.map((s) => [s, lang === "en" ? s : I18N[lang][s]])), [lang, strings]);
      const add = page.locator("#addSheet").getByRole("button", { name: w["AICodex Gateway"], exact: true });
      const row = page.locator('.row.provider[data-id="aicodex-gateway"]');
      const checkIcon = async (parent) => {
        const logo = parent.locator('img[src="icons/aicodex-gateway.png"]');
        await logo.waitFor();
        await logo.evaluate((img) => img.decode());
      };
      await page.locator('.row.provider[data-id="ordinary"]').waitFor();
      assert.equal(moduleAsked, 0, "the ordinary supplier list doesn't load the enterprise card");
      await page.locator("#addProvider").click();
      await checkIcon(add);
      try { await add.click(); } catch (err) { throw new Error(`${err.message}\n${errors.join("\n")}\n${await page.locator("#view-providers").innerText()}`); }
      assert.equal(moduleAsked, 1, "opening Add loads the enterprise card once");
      const dialog = page.getByRole("dialog", { name: w["AICodex Gateway"], exact: true });
      await checkIcon(dialog);
      const address = dialog.getByLabel(w["Gateway URL"]);
      await address.fill(gateway);
      const signIn = dialog.getByRole("button", { name: w["Sign in"], exact: true });
      await signIn.click();
      await dialog.getByText(w["Complete sign-in in your browser"], { exact: true }).waitFor();
      await dialog.getByRole("button", { name: w["Open again"], exact: true }).waitFor();
      await Promise.all([
        page.waitForResponse((r) => r.url().endsWith("/signin/flow-1/cancel")),
        dialog.getByRole("button", { name: w.Cancel, exact: true }).click(),
      ]);
      await signIn.click();
      await dialog.locator("details > summary").click();
      await dialog.getByText(model.name, { exact: true }).waitFor();
      assert.equal(await address.getAttribute("readonly"), "");
      assert.equal(await dialog.getByRole("switch").getAttribute("aria-checked"), "false");
      await dialog.getByRole("switch").click();
      await page.waitForFunction(() => document.querySelector('#providers [data-id="aicodex-gateway"] button[role="switch"]')?.getAttribute("aria-checked") === "true");
      assert.match(await row.textContent(), /M•••/);
      await checkIcon(row);
      await dialog.getByRole("button", { name: w["Sign out"], exact: true }).click();
      await dialog.getByText(w["Not signed in"], { exact: true }).waitFor();
      assert.equal(await address.getAttribute("readonly"), null);
      await dialog.getByRole("button", { name: w.Remove, exact: true }).click();
      await page.getByRole("alertdialog").getByRole("button", { name: w.Remove, exact: true }).click();
      await dialog.waitFor({ state: "hidden" });
      assert.equal(await row.count(), 0);
      const opens = calls.filter(([name]) => name === "open");
      assert.deepEqual(opens, [["open", { url: "https://auth.example/authorize" }], ["open", { url: "https://auth.example/authorize" }]]);
      assert.deepEqual(calls.filter(([name]) => name !== "open"), [["signin", { server: gateway }], ["cancel"], ["signin", { server: gateway }], ["refresh", {}], ["enable", { enabled: true }], ["signout", {}], ["remove", {}]]);
      assert.deepEqual(errors, []);
    });
  }

  test(`${engine}: an in-app authorization window waits without opening the system browser`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(7000);
    const calls = [];
    await page.route("**/*", fixture("en", calls));
    await page.route("**" + root + "/signin", (route) => route.fulfill({
      json: { id: "flow-1", state: "waiting", nativeWindow: true },
    }));
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#addProvider").click();
    await page.locator("#addSheet").getByRole("button", { name: "AICodex Gateway", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "AICodex Gateway", exact: true });
    await dialog.getByLabel("Gateway URL").fill(gateway);
    await dialog.getByRole("button", { name: "Sign in", exact: true }).click();
    await dialog.getByText("Complete sign-in in the authorization window", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("button", { name: "Open again", exact: true }).count(), 0);
    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/signin/flow-1/cancel")),
      dialog.getByRole("button", { name: "Cancel", exact: true }).click(),
    ]);
    assert.deepEqual(calls, [["cancel"]]);
  });

  test(`${engine}: an authorization window startup failure is translated and allows a retry`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(7000);
    const calls = [];
    await page.route("**/*", fixture("zh", calls));
    await page.route("**" + root + "/signin", (route) => route.fulfill({
      json: { id: "flow-1", state: "waiting", nativeWindow: true },
    }));
    await page.route("**" + root + "/signin/flow-1", (route) => route.fulfill({
      json: { state: "failed", error: "The AICodex gateway sign-in window took too long to open." },
    }));
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#addProvider").click();
    await page.locator("#addSheet").getByRole("button", { name: "AICodex 网关", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "AICodex 网关", exact: true });
    await dialog.getByLabel("网关地址").fill(gateway);
    const signIn = dialog.getByRole("button", { name: "登录", exact: true });
    await signIn.click();
    await dialog.getByRole("alert").getByText("打开 AICodex 网关登录窗口超时。", { exact: true }).waitFor();
    assert.equal(await signIn.isEnabled(), true);
    assert.deepEqual(calls, []);
  });

  test(`${engine}: desktop sign-in distinguishes empty, incompatible and failed model catalogs`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage();
    page.setDefaultTimeout(7000);
    const calls = [];
    const responses = { id: "enterprise-responses", name: "Enterprise Responses", apis: ["responses"], on: true };
    const chat = { id: "enterprise-chat", name: "Enterprise Chat", apis: ["chat"], on: true };
    await page.route("**/*", fixture("en", calls, false, "", {
      nativeWindow: true,
      catalogs: [
        { models: [] },
        { error: "model_protocol_unsupported" },
        { error: "model_refresh_failed" },
        { error: "model_refresh_required" },
        { models: [responses, chat] },
      ],
    }));
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#addProvider").click();
    await page.locator("#addSheet").getByRole("button", { name: "AICodex Gateway", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "AICodex Gateway", exact: true });
    await dialog.getByLabel("Gateway URL").fill(gateway);
    await dialog.getByRole("button", { name: "Sign in", exact: true }).click();

    const refresh = dialog.getByRole("button", { name: "Refresh models", exact: true });
    await dialog.getByText("M••• · No authorized models", { exact: true }).waitFor();
    assert.equal(await dialog.getByRole("button", { name: "Sign out", exact: true }).count(), 1);
    assert.equal(await dialog.locator("details > summary").innerText(), "0 models");
    for (const state of ["No compatible OpenAI models", "Model refresh failed", "Model refresh needed"]) {
      await refresh.click();
      await dialog.getByText(`M••• · ${state}`, { exact: true }).waitFor();
      assert.equal(await dialog.locator("details > summary").innerText(), "0 models");
    }
    await refresh.click();
    await dialog.getByText("M••• · Signed in", { exact: true }).waitFor();
    assert.equal(await dialog.locator("details > summary").innerText(), "2 models");
    await dialog.locator("details > summary").click();
    await dialog.getByText(responses.name, { exact: true }).waitFor();
    await dialog.getByText(chat.name, { exact: true }).waitFor();
    assert.deepEqual(calls.map(([name]) => name), ["signin", "refresh", "refresh", "refresh", "refresh", "refresh"]);
  });

  test(`${engine}: a gateway without the sign-in route explains why the browser did not open`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await (await browser.newContext()).newPage();
    page.setDefaultTimeout(7000);
    const calls = [];
    await page.route("**/*", fixture("zh", calls, false, "This server has no AICodex Gateway sign-in endpoint. Ask your gateway administrator to check the version and routing."));
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#addProvider").click();
    await page.locator("#addSheet").getByRole("button", { name: "AICodex 网关", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "AICodex 网关", exact: true });
    const address = dialog.getByLabel("网关地址");
    await address.fill(gateway);
    await dialog.getByRole("button", { name: "登录", exact: true }).click();
    await dialog.getByRole("alert").getByText("此网关缺少 AICodex 网关登录接口，请联系管理员检查网关版本和路由。", { exact: true }).waitFor();
    assert.equal(await address.inputValue(), gateway);
    assert.equal(await dialog.getByRole("button", { name: "登录", exact: true }).isEnabled(), true);
    assert.deepEqual(calls, [["signin", { server: gateway }]]);
  });

  for (const linkOnly of [false, true]) {
    test(`${engine}: the enterprise login link is copyable when ${linkOnly ? "manual opening is enabled" : "browser launch fails"}`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const page = await browser.newPage();
      page.setDefaultTimeout(7000);
      let opens = 0;
      await page.route("**/*", fixture("en", []));
      await page.route("**" + root + "/signin", (route) => route.fulfill({
        json: { id: "flow-1", state: "waiting", url: "https://auth.example/authorize", linkOnly },
      }));
      await page.route("**/api/open", (route) => {
        opens++;
        if (!linkOnly && opens === 1) return route.fulfill({ status: 400, json: { error: "browser unavailable" } });
        return route.fulfill({ status: 204 });
      });
      await page.goto("http://magpie.test/?view=providers");
      await page.locator("#addProvider").click();
      await page.locator("#addSheet").getByRole("button", { name: "AICodex Gateway", exact: true }).click();
      const dialog = page.getByRole("dialog", { name: "AICodex Gateway", exact: true });
      await dialog.getByLabel("Gateway URL").fill(gateway);
      await dialog.getByRole("button", { name: "Sign in", exact: true }).click();
      await dialog.getByTitle("Copy link", { exact: true }).waitFor();
      await dialog.getByText(linkOnly
        ? "Copy the sign-in link into a browser on this computer."
        : "The sign-in page could not be opened. Copy the link into a browser on this computer.", { exact: true }).waitFor();
      assert.equal(opens, linkOnly ? 0 : 1);
      await dialog.getByRole("button", { name: linkOnly ? "Open in browser" : "Open again", exact: true }).click();
      await dialog.getByText("Complete sign-in in your browser", { exact: true }).waitFor();
      assert.equal(opens, linkOnly ? 1 : 2);
    });
  }

  test(`${engine}: shared browser pages omit the enterprise sign-in tile`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ reducedMotion: "reduce" });
    const calls = [];
    let moduleAsked = false;
    page.on("request", (r) => { if (enterpriseModule(r)) moduleAsked = true; });
    await page.route("**/*", fixture("en", calls, true));
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#view-providers:not(.loading)").waitFor();
    if (!await page.locator("#addSheet").isVisible()) await page.locator("#addProvider").click();
    await page.locator('#addSheet [data-pick="custom"]').waitFor();
    assert.equal(await page.locator("#addSheet").getByRole("button", { name: "AICodex Gateway", exact: true }).count(), 0);
    assert.equal(moduleAsked, false);
    assert.deepEqual(calls, []);
  });
}
