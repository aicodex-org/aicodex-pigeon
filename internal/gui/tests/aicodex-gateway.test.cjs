// The desktop rail and supplier share one enterprise sign-in. The browser
// fixture never leaves the fake origin.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const { wheelTo } = require("./reader.cjs");

const assets = process.env.MAGPIE_ASSETS || path.resolve(__dirname, "../assets");
const gateway = "https://enterprise.example";
const leagsoft = "https://ai.leagsoft.com";
const root = "/api/aicodex-gateway";
const empty = { configured: false, enabled: false, credentialPresent: false, modelCount: 0, server: "" };
const model = { id: "enterprise-model", name: "Enterprise Model", on: true };
const relay = { id: "ordinary", name: "Ordinary Relay", host: "relay.example", models: [], agents: [], key: { set: true, masked: "sk-…test" } };
const enterpriseModule = (r) => new URL(r.url()).pathname === "/aicodexgateway.js";

function fixture(lang, calls, shared = false, signInError = "", options = {}) {
  const aicodex = { ...empty };
  let models = [];
  const ordinary = [relay, ...Array.from({ length: options.extraRelays ?? 0 }, (_, i) => ({
    ...relay, id: `ordinary-${i + 1}`, name: `Ordinary Relay ${i + 1}`,
  }))];
  const agentState = () => ({
    agents: options.primaryRail && !shared ? [{
      id: "workbuddy-ai", name: "WorkBuddy AI", icon: "workbuddy-color", path: "/fixture/models.json",
      fields: [{ key: "provider", label: "Provider", value: "", options: [] }],
    }] : [],
    profiles: [], settings: { lang, theme: options.theme || "light", ...(options.primaryRail ? { guideHidden: true } : {}) },
  });
  const snapshot = () => ({ providers: [...ordinary, ...(aicodex.credentialPresent ? [{ id: "aicodex-gateway", name: "AICodex Gateway", models, agents: [], off: !aicodex.enabled, key: {} }] : [])], presets: [], excluded: [], aicodexGateway: aicodex, gateway: { url: "http://127.0.0.1:9545", running: true, window: true } });
  let attempt = 0, refresh = 0;
  return async (route) => {
    const req = route.request(), pathname = new URL(req.url()).pathname;
    const json = (data) => route.fulfill({ json: data });
    if (pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = ${JSON.stringify({ lang, theme: options.theme || "light", web: shared, primaryRail: !!options.primaryRail, sideGateway: { url: "http://127.0.0.1:9545", running: true, boot: true } })};` });
    if (pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (pathname === "/api/state") return json(agentState());
    if (pathname === "/api/providers") return json(snapshot());
    if (pathname === "/api/groups") return json({ groups: [], pools: [] });
    if (pathname === "/api/open") {
      calls.push(["open", req.postDataJSON()]);
      return json({});
    }
    if (pathname === root + "/signin") {
      attempt++;
      const data = req.postDataJSON();
      calls.push(["signin", data]);
      Object.assign(aicodex, { configured: true, server: data.server });
      if (signInError) return route.fulfill({ status: 400, json: { error: signInError } });
      if (options.nativeWindow) return json({ id: `flow-${attempt}`, state: "waiting", nativeWindow: true });
      return json({ id: `flow-${attempt}`, state: "waiting", url: "https://auth.example/authorize" });
    }
    if (pathname === root + "/signin/flow-1" && (!options.nativeWindow || options.deferFirstApproval)) return json({ state: "waiting" });
    if (pathname === root + "/signin/flow-1/cancel") {
      calls.push(["cancel"]);
      return route.fulfill({ status: 204 });
    }
    if (pathname === root + `/signin/flow-${attempt}`) {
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

function setPageTimeouts(page) {
  page.setDefaultTimeout(7000);
  page.setDefaultNavigationTimeout(60000);
}

async function saveScreenshot(page, name) {
  if (!process.env.ARTIFACT_DIR) return;
  await fs.mkdir(process.env.ARTIFACT_DIR, { recursive: true });
  await page.screenshot({ path: path.join(process.env.ARTIFACT_DIR, `${name}.png`) });
}

for (const engine of engines) {
  test(`${engine}: rail sign-in preserves the original workspace and shares the supplier account`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const errors = [], calls = [];
    const page = await browser.newPage({ viewport: { width: 1140, height: 720 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", fixture("en", calls, false, "", {
      primaryRail: true, nativeWindow: true, deferFirstApproval: true, extraRelays: 22,
    }));
    const lostWindow = "The AICodex gateway sign-in window took too long to open.";
    await page.route("**" + root + "/signin/flow-2", (route) => route.fulfill({ json: { state: "failed", error: lostWindow } }));
    await page.goto("http://magpie.test/");

    const settings = page.locator("#primary-settings");
    const account = page.locator("#enterprise-account-button");
    const dialog = page.locator("#enterprise-account-dialog");
    await page.locator("#view-agents").getByText("WorkBuddy AI", { exact: true }).first().waitFor();
    assert.equal(await page.locator("#primary-rail").isVisible(), true, "the native main window shows the rail");
    await account.waitFor();
    assert.deepEqual((await page.locator("#primary-rail button").allTextContents()).map((s) => s.trim()), ["Agents", "Settings", "Sign in"]);
    await settings.click();
    assert.equal(await page.locator("#view-agents").isVisible(), true);
    assert.equal(await page.locator("#view-settings").isVisible(), false);

    const originalTab = page.locator('#nav [data-view="providers"]');
    const originalPage = page.locator("#view-providers");
    const search = page.locator("#pvQ");
    await originalTab.click();
    await search.fill("Ordinary Relay");
    await wheelTo(page, originalPage.locator('[data-id="ordinary-10"]'), 410);
    const oldScroll = await originalPage.evaluate((e) => e.scrollTop);
    assert.ok(oldScroll > 0);
    const oldURL = page.url();
    const server = dialog.locator("#enterprise-account-server");
    const signIn = dialog.locator("#enterprise-account-signin");
    const waiting = dialog.getByText("Complete sign-in in the authorization window", { exact: true });

    await account.click();
    await server.waitFor();
    assert.equal(await server.inputValue(), leagsoft);
    assert.notEqual(await dialog.getAttribute("aria-modal"), "true", "the floating sign-in must leave the workspace active");
    await saveScreenshot(page, `pigeon-rail-signin-${engine}`);
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await account.evaluate((e) => e === document.activeElement), true);
    assert.equal(await originalPage.evaluate((e) => e.scrollTop), oldScroll);

    await account.click();
    await search.click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await search.evaluate((e) => e === document.activeElement), true, "a click outside goes to the original control");
    assert.equal(await search.inputValue(), "Ordinary Relay");
    const beforeSignIn = await originalPage.evaluate((e) => e.scrollTop);

    await account.click();
    await server.fill(gateway);
    await server.press("Enter");
    await waiting.waitFor();
    await settings.click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(page.url(), oldURL);
    assert.equal(await search.inputValue(), "Ordinary Relay");
    assert.equal(await originalTab.getAttribute("aria-current"), "page");
    assert.equal(await originalPage.evaluate((e) => e.scrollTop), beforeSignIn);
    assert.deepEqual(calls, [["signin", { server: gateway }]], "closing keeps the current authorization attempt");

    await account.click();
    await waiting.waitFor();
    await Promise.all([
      page.waitForResponse((r) => r.url().endsWith("/signin/flow-1/cancel")),
      dialog.getByRole("button", { name: "Cancel", exact: true }).click(),
    ]);
    await signIn.waitFor();
    await page.waitForFunction((url) => document.querySelector("#enterprise-account-server")?.value === url, gateway);
    await signIn.click();
    await dialog.getByRole("alert").getByText(lostWindow, { exact: true }).waitFor();
    await signIn.click();
    await dialog.getByText("M•••", { exact: false }).first().waitFor();
    const enableHint = dialog.getByText("Enable the gateway on the Providers page.", { exact: true });
    await enableHint.waitFor();
    assert.equal(await account.locator(".primary-rail-label").textContent(), "Sign in", "signing in keeps the same rail label");
    assert.equal(await dialog.getByRole("switch").count(), 0);
    assert.equal(await dialog.getByRole("button", { name: "Refresh models", exact: true }).count(), 0);
    assert.deepEqual(await dialog.locator(".enterprise-account-actions button").allTextContents(), ["Sign in again", "Sign out", "Remove sign-in"]);
    await dialog.getByRole("button", { name: "Close", exact: true }).click();
    await dialog.waitFor({ state: "hidden" });
    assert.equal(await account.evaluate((e) => e === document.activeElement), true);

    await search.fill("AICodex Gateway");
    const enterpriseRow = page.locator('.provider[data-id="aicodex-gateway"]');
    await enterpriseRow.waitFor();
    assert.match(await enterpriseRow.textContent(), /M•••/);
    const toggle = enterpriseRow.getByRole("switch");
    assert.equal(await toggle.getAttribute("aria-checked"), "false");
    await toggle.click();
    await page.waitForFunction(() => document.querySelector('#providers [data-id="aicodex-gateway"] button[role="switch"]')?.getAttribute("aria-checked") === "true");
    await account.click();
    await dialog.getByText("M•••", { exact: false }).first().waitFor();
    assert.equal(await enableHint.count(), 0);
    await page.keyboard.press("Escape");

    await page.goto("http://magpie.test/");
    await originalPage.waitFor();
    assert.equal(await originalTab.getAttribute("aria-current"), "page", "launch returns to the last original page");
    const indicator = account.locator(".enterprise-account-indicator");
    await indicator.waitFor();
    await search.fill("AICodex Gateway");
    await enterpriseRow.click();
    const supplier = page.locator("#modal");
    await supplier.getByRole("button", { name: "Sign out", exact: true }).click();
    await indicator.waitFor({ state: "hidden" });
    assert.deepEqual(calls, [["signin", { server: gateway }], ["cancel"], ["signin", { server: gateway }], ["signin", { server: gateway }], ["refresh", {}], ["enable", { enabled: true }], ["signout", {}]]);
    assert.deepEqual(errors, []);
  });

  test(`${engine}: rail gateway preset and account actions use the current supplier`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const errors = [], calls = [];
    const page = await browser.newPage({ viewport: { width: 960, height: 620 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", fixture("zh", calls, false, "", {
      primaryRail: true, nativeWindow: true, theme: engine === "webkit" ? "dark" : "light",
    }));
    await page.goto("http://magpie.test/");
    const rail = page.locator("#enterprise-account-button");
    const dialog = page.locator("#enterprise-account-dialog");
    const address = dialog.getByRole("textbox", { name: "网关地址" });
    const preset = dialog.locator("#enterprise-account-preset");
    const menu = page.locator(".enterprise-account-preset-menu");
    const company = menu.getByRole("menuitemradio", { name: /^联软科技/ });
    const custom = menu.getByRole("menuitemradio", { name: "自定义地址", exact: true });
    const signIn = dialog.getByRole("button", { name: "登录 AICodex 网关", exact: true });
    await rail.click();
    await address.waitFor();
    assert.equal(await address.inputValue(), leagsoft);
    assert.equal(await preset.locator("#enterprise-account-preset-label").textContent(), "联软科技");
    await preset.press("Enter");
    await company.waitFor();
    assert.equal(await company.getAttribute("aria-checked"), "true");
    await saveScreenshot(page, `pigeon-account-preset-zh-${engine}`);
    await page.keyboard.press("Escape");
    await menu.waitFor({ state: "hidden" });
    assert.equal(await preset.evaluate((e) => e === document.activeElement), true);
    assert.equal(await dialog.isVisible(), true);

    await preset.press("Enter");
    await page.keyboard.press("ArrowDown");
    assert.equal(await custom.evaluate((e) => e === document.activeElement), true);
    await page.keyboard.press("Enter");
    assert.equal(await address.evaluate((e) => e === document.activeElement), true);
    assert.equal(await address.inputValue(), "");
    assert.equal(await signIn.isDisabled(), true);
    await address.fill(gateway);
    assert.equal(await preset.locator("#enterprise-account-preset-label").textContent(), "自定义地址");
    await preset.click();
    await company.click();
    assert.equal(await address.inputValue(), leagsoft);
    await preset.click();
    await custom.click();
    assert.equal(await address.inputValue(), gateway, "switching back keeps the unsaved custom address");
    assert.deepEqual(calls, [], "choosing a preset only fills the address");

    await signIn.click();
    const reLogin = dialog.getByRole("button", { name: "重新登录", exact: true });
    const signOut = dialog.getByRole("button", { name: "退出登录", exact: true });
    const remove = dialog.getByRole("button", { name: "登录注销", exact: true });
    const confirm = dialog.getByRole("button", { name: "确认注销", exact: true });
    const keep = dialog.getByRole("button", { name: "取消", exact: true });
    const indicator = rail.locator(".enterprise-account-indicator");
    await reLogin.waitFor();
    assert.equal(await dialog.getByText(`网关地址 · ${gateway}`, { exact: true }).isVisible(), true);
    await saveScreenshot(page, `pigeon-account-actions-zh-${engine}`);
    await reLogin.click();
    await dialog.getByText("请在授权窗口中完成登录", { exact: true }).waitFor();
    await reLogin.waitFor();
    assert.equal(await indicator.isVisible(), true);
    assert.deepEqual(calls, [["signin", { server: gateway }], ["refresh", {}], ["signin", { server: gateway }], ["refresh", {}]]);

    await remove.click();
    await confirm.waitFor();
    assert.equal(await keep.evaluate((e) => e === document.activeElement), true);
    await page.keyboard.press("Escape");
    await remove.waitFor();
    assert.equal(await remove.evaluate((e) => e === document.activeElement), true);
    assert.equal(await indicator.isVisible(), true);
    assert.equal(calls.some(([name]) => name === "remove"), false);

    await signOut.click();
    await address.waitFor();
    assert.equal(await indicator.isVisible(), false);
    assert.equal(await address.inputValue(), gateway, "sign-out keeps the saved custom address");
    await preset.click();
    await company.click();
    assert.equal(await address.inputValue(), leagsoft);
    await preset.click();
    await custom.click();
    assert.equal(await address.inputValue(), gateway, "switching presets does not erase the saved deployment");

    await signIn.click();
    await reLogin.waitFor();
    await remove.click();
    await confirm.click();
    await address.waitFor();
    assert.equal(await indicator.isVisible(), false);
    assert.equal(await address.inputValue(), leagsoft, "removal clears the saved custom address");
    assert.equal(await remove.count(), 0);
    assert.deepEqual(calls.slice(4), [["signout", {}], ["signin", { server: gateway }], ["refresh", {}], ["remove", {}]]);
    assert.deepEqual(errors, []);
  });

  test(`${engine}: retry waits for startup and cancellation of the previous sign-in`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 960, height: 620 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    const calls = [];
    const start = Promise.withResolvers(), cancel = Promise.withResolvers();
    t.after(() => { start.resolve(); cancel.resolve(); });
    await page.route("**/*", fixture("en", calls, false, "", {
      primaryRail: true, nativeWindow: true, deferFirstApproval: true,
    }));
    await page.route("**" + root + "/signin", async (route) => {
      await start.promise;
      await route.fallback();
    });
    await page.route("**" + root + "/signin/flow-1/cancel", async (route) => {
      await cancel.promise;
      await route.fallback();
    });
    await page.goto("http://magpie.test/");
    const dialog = page.locator("#enterprise-account-dialog");
    const address = dialog.getByRole("textbox", { name: "Gateway URL", exact: true });
    const signin = dialog.locator("#enterprise-account-signin");
    await page.locator("#enterprise-account-button").click();
    await address.fill(gateway);
    await Promise.all([
      page.waitForRequest((r) => r.url().endsWith(root + "/signin")),
      signin.click(),
    ]);
    await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    assert.equal(await signin.isVisible(), false, "startup still owns the gateway setting");
    const cancellation = page.waitForRequest((r) => r.url().endsWith("/signin/flow-1/cancel"));
    start.resolve();
    await cancellation;
    assert.equal(await signin.isVisible(), false, "retry stays unavailable until Cancel is acknowledged");
    cancel.resolve();
    await signin.waitFor();
    assert.equal(await address.inputValue(), gateway);
    await address.fill("https://other-gateway.example");
    await signin.click();
    await dialog.getByText("M•••", { exact: false }).first().waitFor();
    assert.deepEqual(calls, [["signin", { server: gateway }], ["cancel"], ["signin", { server: "https://other-gateway.example" }], ["refresh", {}]]);
  });

  test(`${engine}: reopening the rail reads the gateway changed by another window`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 960, height: 620 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    let external = { ...empty, configured: true, server: gateway, credentialPresent: true, displayName: "M•••" };
    await page.route("**/*", fixture("en", [], false, "", { primaryRail: true }));
    await page.route("**/api/providers", (route) => route.fulfill({ json: {
      providers: [relay], presets: [], excluded: [], aicodexGateway: external,
      gateway: { url: "http://127.0.0.1:9545", running: true, window: true },
    } }));
    await page.goto("http://magpie.test/");
    const trigger = page.locator("#enterprise-account-button");
    const dialog = page.locator("#enterprise-account-dialog");
    const relogin = dialog.getByRole("button", { name: "Sign in again", exact: true });
    await trigger.click();
    await relogin.waitFor();
    await dialog.getByRole("button", { name: "Close", exact: true }).click();
    external = { ...empty, configured: true, server: "https://other-gateway.example" };
    await trigger.click();
    const address = dialog.getByRole("textbox", { name: "Gateway URL", exact: true });
    await address.waitFor();
    assert.equal(await address.inputValue(), external.server);
    assert.equal(await relogin.count(), 0);
  });

  test(`${engine}: completing rail authorization keeps another supplier's unsaved editor in place`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    const approval = Promise.withResolvers();
    t.after(async () => { approval.resolve(); await browser.close(); });
    const errors = [], calls = [];
    const page = await browser.newPage({ viewport: { width: 1100, height: 720 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    page.on("pageerror", (error) => errors.push(error.message));
    await page.route("**/*", fixture("en", calls, false, "", { primaryRail: true, nativeWindow: true }));
    await page.route("**" + root + "/signin/flow-1", async (route) => { await approval.promise; await route.fallback(); });
    await page.goto("http://magpie.test/?view=providers");

    const login = page.locator("#enterprise-account-button");
    const floating = page.locator("#enterprise-account-dialog");
    await login.click();
    await floating.locator("#enterprise-account-server").fill(gateway);
    await floating.locator("#enterprise-account-signin").click();
    await floating.getByText("Complete sign-in in the authorization window", { exact: true }).waitFor();
    await page.locator('.provider[data-id="ordinary"]').click();
    await floating.waitFor({ state: "hidden" });

    const draft = page.locator("#modal .editor input.base-url");
    await draft.fill("https://unsaved.example/v1");
    const field = await draft.elementHandle();
    approval.resolve();
    await login.locator(".enterprise-account-indicator").waitFor();
    assert.equal(await field.evaluate((e) => e.isConnected && e === document.activeElement), true, "the old editor remains focused in place");
    assert.equal(await draft.inputValue(), "https://unsaved.example/v1");
    assert.deepEqual(calls, [["signin", { server: gateway }], ["refresh", {}]]);
    assert.deepEqual(errors, []);
  });

  test(`${engine}: overlapping enterprise and ordinary provider replies keep both changes`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    for (const first of ["enterprise", "ordinary"]) {
      await t.test(first, async (t) => {
        const approval = Promise.withResolvers(), ordinaryReply = Promise.withResolvers(), enterpriseReply = Promise.withResolvers();
        const page = await browser.newPage({ viewport: { width: 1100, height: 720 }, reducedMotion: "reduce" });
        t.after(async () => { approval.resolve(); ordinaryReply.resolve(); enterpriseReply.resolve(); await page.close(); });
        setPageTimeouts(page);
        const snapshot = (signedIn, ordinaryOff) => ({
          providers: [{ ...relay, off: ordinaryOff }, ...(signedIn ? [{
            id: "aicodex-gateway", name: "AICodex Gateway", models: [model], agents: [], key: {},
          }] : [])], presets: [], excluded: [],
          aicodexGateway: {
            ...empty, configured: true, server: gateway, credentialPresent: signedIn, modelCount: signedIn ? 1 : 0,
          },
          gateway: { url: "http://127.0.0.1:9545", running: true, window: true },
        });
        await page.route("**/*", fixture("en", [], false, "", { primaryRail: true, nativeWindow: true }));
        await page.route("**" + root + "/signin/flow-1", async (route) => { await approval.promise; await route.fallback(); });
        await page.route("**/api/provider/off", async (route) => {
          await ordinaryReply.promise;
          await route.fulfill({ json: snapshot(false, true) });
        });
        await page.route("**" + root + "/refresh", async (route) => {
          await enterpriseReply.promise;
          await route.fulfill({ json: snapshot(true, false) });
        });
        await page.goto("http://magpie.test/?view=providers");
        await page.locator("#enterprise-account-button").click();
        const dialog = page.locator("#enterprise-account-dialog");
        await dialog.locator("#enterprise-account-server").fill(gateway);
        await dialog.locator("#enterprise-account-signin").click();
        await dialog.getByText("Complete sign-in in the authorization window").waitFor();
        await Promise.all([
          page.waitForRequest("**/api/provider/off"),
          page.locator('.provider[data-id="ordinary"]').getByRole("switch").click(),
        ]);
        const refreshing = page.waitForRequest("**" + root + "/refresh");
        approval.resolve();
        await refreshing;
        const indicator = page.locator(".enterprise-account-indicator");
        const ordinary = page.locator('.provider.off[data-id="ordinary"]');
        const card = page.locator('.provider[data-id="aicodex-gateway"]');
        if (first === "ordinary") {
          ordinaryReply.resolve();
          await ordinary.waitFor({ state: "attached" });
          enterpriseReply.resolve();
          await indicator.waitFor();
        } else {
          enterpriseReply.resolve();
          await indicator.waitFor();
          ordinaryReply.resolve();
          await ordinary.waitFor({ state: "attached" });
        }
        assert.equal(await ordinary.count(), 1);
        assert.equal(await indicator.isVisible(), true);
        assert.match(await card.textContent(), /Signed in · 1 models?/i);
      });
    }
  });

  test(`${engine}: cancel still loads models if the sign-in has already committed`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    const poll = Promise.withResolvers();
    t.after(async () => { poll.resolve(); await browser.close(); });
    const page = await browser.newPage({ viewport: { width: 960, height: 620 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    const calls = [];
    let canceled = false;
    await page.route("**/*", fixture("en", calls, false, "", { primaryRail: true, nativeWindow: true }));
    await page.route("**" + root + "/signin/flow-1", async (route) => {
      if (!canceled) await poll.promise;
      await route.fulfill({ json: { state: "done" } });
    });
    await page.route("**" + root + "/signin/flow-1/cancel", async (route) => {
      canceled = true;
      await route.fallback();
    });
    await page.route("**" + root + "/refresh", (route) => {
      calls.push(["refresh", {}]);
      return route.fulfill({ json: {
        providers: [relay], presets: [], excluded: [],
        aicodexGateway: { ...empty, configured: true, server: gateway, credentialPresent: true, modelCount: 1 },
      } });
    });
    await page.goto("http://magpie.test/");
    await page.locator("#enterprise-account-button").click();
    const dialog = page.locator("#enterprise-account-dialog");
    await dialog.locator("#enterprise-account-server").fill(gateway);
    await dialog.locator("#enterprise-account-signin").click();
    await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
    await dialog.getByText("1 authorized model", { exact: false }).waitFor();
    assert.deepEqual(calls, [["signin", { server: gateway }], ["cancel"], ["refresh", {}]]);
  });

  test(`${engine}: the desktop rail stays at the foot alongside the original platform headers`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    for (const [platform, theme] of [["MacIntel", "light"], ["Win32", "light"], ["Linux x86_64", "dark"]]) {
      await t.test(platform, async (t) => {
        const context = await browser.newContext({ viewport: { width: 1120, height: 720 }, reducedMotion: "reduce" });
        t.after(() => context.close());
        await context.addInitScript((name) => Object.defineProperty(Navigator.prototype, "platform", { get: () => name }), platform);
        const page = await context.newPage();
        setPageTimeouts(page);
        const errors = [];
        page.on("pageerror", (error) => errors.push(error.message));
        await page.route("**/*", fixture("zh", [], false, "", { primaryRail: true, theme }));
        await page.goto("http://magpie.test/?view=providers");

        const rail = page.locator("#primary-rail");
        const side = page.locator("#side");
        const tab = page.locator('#nav [data-view="providers"]');
        const login = rail.locator("#enterprise-account-button");
        const settings = rail.locator("#primary-settings");
        const originalSettings = page.locator("#prefs");
        const sideToggle = page.locator("#sideToggle");
        const caption = page.locator("#wincap");
        const dialog = page.locator("#enterprise-account-dialog");
        const isWindows = platform === "Win32";
        const isMac = platform === "MacIntel";

        const checkRail = async (height) => {
          await login.waitFor();
          const [bar, top, bottom] = await Promise.all([rail.boundingBox(), settings.boundingBox(), login.boundingBox()]);
          assert.ok(bar && top && bottom);
          assert.equal(Math.round(bar.width), 54);
          assert.equal(Math.round(top.width), 42);
          assert.equal(Math.round(top.height), 44);
          assert.equal(Math.round(bottom.y - top.y - top.height), 5);
          assert.equal(Math.round(height - bottom.y - bottom.height), 10);
          assert.equal(Math.round(top.x), Math.round(bottom.x));
          assert.deepEqual((await rail.locator("button").allTextContents()).map((s) => s.trim()), ["Agent", "设置", "登录"]);
          assert.equal(await tab.getAttribute("aria-current"), "page");
          assert.equal(await originalSettings.isVisible(), true);
          assert.equal(await caption.isVisible(), isWindows);
          if (isWindows) {
            const close = caption.locator('[data-cap="close"]');
            const pos = await close.boundingBox();
            assert.ok(pos && Math.abs(pos.x + pos.width - page.viewportSize().width) < 1 && Math.abs(pos.y) < 1);
            assert.ok(await close.evaluate((e) => {
              const r = e.getBoundingClientRect();
              return document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) === e;
            }), "the Windows close button is still under the pointer");
          }
          if (isMac) assert.ok((await sideToggle.boundingBox()).x >= 95.5, "the sidebar toggle clears the macOS traffic lights");
          assert.equal(await login.evaluate((e) => getComputedStyle(e).getPropertyValue("--wails-draggable").trim()), "no-drag");
          assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), true);
        };

        await side.waitFor();
        assert.equal(Math.round((await side.boundingBox()).x), 54);
        await checkRail(720);
        await page.setViewportSize({ width: 1040, height: 720 });
        await side.waitFor({ state: "hidden" });
        assert.equal(await page.locator("header.top #nav").count(), 1, "the old top tabs take over once the rail leaves insufficient room");
        await page.setViewportSize({ width: 560, height: 420 });
        await checkRail(420);
        await sideToggle.click();
        await side.waitFor();
        assert.equal(Math.round((await side.boundingBox()).x), 54, "the original sidebar can still be opened manually");
        await sideToggle.click();
        await side.waitFor({ state: "hidden" });

        await login.click();
        await dialog.locator("#enterprise-account-server").waitFor();
        const bounds = await dialog.boundingBox(), bar = await rail.boundingBox();
        assert.ok(bounds.x >= bar.x + bar.width && bounds.x + bounds.width <= 560 && bounds.y >= 0 && bounds.y + bounds.height <= 420,
          "the float stays to the right of the rail and inside the shortest native window");
        await dialog.locator("#enterprise-account-preset").click();
        const company = page.getByRole("menuitemradio", { name: /^联软科技/ });
        await company.waitFor();
        const option = await company.boundingBox();
        assert.ok(option.x >= 0 && option.x + option.width <= 560 && option.y >= 0 && option.y + option.height <= 420,
          "the preset menu is reachable in the shortest native window");
        await company.click();
        assert.equal(await dialog.locator("#enterprise-account-server").inputValue(), leagsoft);
        await page.keyboard.press("Escape");
        await dialog.waitFor({ state: "hidden" });
        assert.deepEqual(errors, []);
      });
    }
  });

  test(`${engine}: a tray panel keeps its own tabs without desktop sign-in controls`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 440, height: 540 }, reducedMotion: "reduce" });
    setPageTimeouts(page);
    const calls = [];
    await page.route("**/*", fixture("en", calls, false, "", { primaryRail: true }));
    await page.goto("http://magpie.test/?mode=panel");
    await page.locator("#ptabs").waitFor();
    assert.equal(await page.locator("#primary-rail").isVisible(), false);
    assert.equal(await page.locator("#enterprise-account-button").isVisible(), false);
    assert.deepEqual(calls, []);
  });

  for (const lang of languages) {
    test(`${engine} ${lang}: the enterprise card signs in, enables, signs out and removes`, async (t) => {
      const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
      t.after(() => browser.close());
      const page = await (await browser.newContext({ viewport: { width: 900, height: 760 }, reducedMotion: "reduce" })).newPage();
      setPageTimeouts(page);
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
    setPageTimeouts(page);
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
    setPageTimeouts(page);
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
    setPageTimeouts(page);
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
    setPageTimeouts(page);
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
      setPageTimeouts(page);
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

  test(`${engine}: shared browser pages keep the original navigation and omit enterprise sign-in`, async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    const page = await browser.newPage({ reducedMotion: "reduce" });
    const calls = [];
    let moduleAsked = false;
    page.on("request", (r) => { if (enterpriseModule(r)) moduleAsked = true; });
    await page.route("**/*", fixture("en", calls, true, "", { primaryRail: true }));
    await page.goto("http://magpie.test/?view=agent-setup");
    await page.waitForFunction(() => !new URLSearchParams(location.search).has("view"));
    assert.equal(await page.locator("#view-agents").isVisible(), true);
    assert.equal(await page.locator("#primary-rail").isVisible(), false);
    await page.goto("http://magpie.test/?view=providers");
    await page.locator("#view-providers:not(.loading)").waitFor();
    if (!await page.locator("#addSheet").isVisible()) await page.locator("#addProvider").click();
    await page.locator('#addSheet [data-pick="custom"]').waitFor();
    assert.equal(await page.locator("#addSheet").getByRole("button", { name: "AICodex Gateway", exact: true }).count(), 0);
    assert.equal(moduleAsked, false);
    assert.deepEqual(calls, []);
  });
}
