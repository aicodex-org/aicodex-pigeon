// Run with Node's test runner and Playwright on the module path; see README.md.
// Partner presets can still arrive from the API and back an existing
// provider, but the Add Provider sheet does not advertise them.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");

const assets = path.resolve(__dirname, process.env.MAGPIE_ASSETS || "../assets");

const partner = (id, name, extra = {}) => ({ id, name, icon: "generic", kind: "partner", sponsored: true, chat: `https://api.${id}.example.com/v1`, ...extra });
const partners = [
  partner("acme", "Acme AI", { notes: { en: "Fast relay", zh: "快速中转", "zh-TW": "快速中轉", ja: "高速な中継" },
    // its pages are /go links, named by the host they send the browser to
    added: true, website: "https://usemagpie.ai/go/acme/site", siteHost: "www.acme.example",
    regions: [
      { id: "cn", name: "China", chat: "https://api.acme.example.com/v1", website: "https://usemagpie.ai/go/acme/site/cn", siteHost: "cn.acme.example" },
      { id: "global", name: "Global", chat: "https://global.acme.example.com/v1", website: "https://usemagpie.ai/go/acme/site/global", siteHost: "global.acme.example" },
    ], splitAccounts: true }),
  // The preset must not be paired with the similarly named vendor's preset.
  partner("openai-cn", "New Relay", { new: true, notes: { en: "New sponsored relay" } }),
  partner("zhonly", "China Only", { new: true, langs: ["zh"], notes: { en: "Mainland relay", zh: "国内中转" } }),
];
const presets = [
  { id: "openai", name: "OpenAI", icon: "openai", kind: "vendor", chat: "https://api.openai.example.com/v1" },
  { id: "openrouter", name: "OpenRouter", icon: "openai", kind: "relay", chat: "https://openrouter.example.com/v1", sponsored: true },
];
const providers = [{ id: "acme-work", name: "Acme Work", icon: "generic", preset: "acme", models: [], agents: [], key: { set: true, masked: "sk-…ab12" } }];

function server(lang, partnerPresets, counted) {
  return async (route) => {
    const url = new URL(route.request().url());
    const json = (data) => route.fulfill({ json: data });
    if (url.pathname === "/api/partner") { counted.push(route.request().postDataJSON()); return route.fulfill({ status: 204, body: "" }); }
    if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs = {lang:"${lang}",theme:"light",web:false};` });
    if (url.pathname === "/wails/runtime.js") return route.fulfill({ contentType: "text/javascript", body: "export const Window = {};" });
    if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
    if (url.pathname === "/api/providers") return json({ providers, presets: [...partnerPresets, ...presets], excluded: [], gateway: { running: true, window: true } });
    if (url.pathname === "/api/groups") return json({ groups: [], pools: [] });
    if (url.pathname === "/api/gateway/trace") return json({ routes: [] });
    if (url.pathname.startsWith("/api/")) return json({});
    const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
    const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
    try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404, body: "" }); }
  };
}

const engines = process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"];
const languages = process.env.LANGS?.split(/[ ,]+/) ?? ["en", "zh", "zh-TW", "ja", "de"];

for (const engine of engines) {
  test(engine + ": Add Provider omits partner promotions", async (t) => {
    const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
    t.after(() => browser.close());
    for (const lang of languages) for (const width of [900, 440]) {
      await t.test(lang + " " + width, async (t) => {
        const context = await browser.newContext({ viewport: { width, height: 800 }, reducedMotion: "reduce" });
        t.after(() => context.close());
        const page = await context.newPage();
        const errors = [], counted = [];
        page.on("pageerror", (e) => errors.push(e.message));
        await page.route("**/*", server(lang, partners, counted));
        await page.goto("http://magpie.test/?view=providers");
        const existing = page.locator('#providers .provider[data-id="acme-work"]');
        await existing.waitFor();

        const add = page.locator("#addProvider");
        const nav = page.locator('#nav button[data-view="providers"]');
        if (await nav.count()) assert.equal(await nav.evaluate((b) => b.classList.contains("has-dot")), false);
        assert.equal(await add.evaluate((b) => b.classList.contains("has-new")), false);
        await add.click();

        const sheet = page.locator("#addSheet");
        const labels = await page.evaluate(() => ["Subscriptions", "Vendors", "Relays", "Add it as a custom provider"].map((s) => t(s)));
        const [subscriptions, vendors, relays, custom] = labels;
        assert.deepEqual(await sheet.locator(".kind b").allTextContents(), [subscriptions, vendors, relays]);
        assert.equal(await sheet.locator(".sponsor-me").count(), 0);
        const names = sheet.locator(".tile .n");
        const shown = await names.allTextContents();
        assert(shown.includes("OpenAI"));
        assert(shown.includes("OpenRouter"));
        for (const partner of partners) assert(!shown.includes(partner.name));

        const search = sheet.locator("input.find");
        for (const query of ["Acme AI", "New Relay", "China Only", partners[0].notes[lang] || partners[0].notes.en, "api.acme.example.com"]) {
          await search.fill(query);
          await sheet.getByRole("button", { name: custom }).waitFor();
          assert.deepEqual(await names.allTextContents(), []);
        }
        await search.fill("OpenAI");
        assert.deepEqual(await names.allTextContents(), ["OpenAI"]);
        assert.equal(await sheet.locator('[data-pick="OpenAI"]').getAttribute("title"), "api.openai.example.com");
        assert.deepEqual(counted, []);

        const close = await page.evaluate(() => t("Close"));
        await sheet.getByRole("button", { name: close, exact: true }).click();
        await existing.click();
        const editor = page.locator("#modal .editor");
        await editor.locator(".ehead .note").waitFor();
        assert.equal(await editor.locator(".ehead .note").textContent(), partners[0].notes[lang] || partners[0].notes.en);
        assert.deepEqual(errors, []);
      });
    }
  });
}
