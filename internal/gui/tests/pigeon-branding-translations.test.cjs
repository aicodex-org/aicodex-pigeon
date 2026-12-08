const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { test } = require("node:test");
const { strings } = require("./strings.cjs");

const source = fs.readFileSync(path.resolve(__dirname, "../assets/i18n.js"), "utf8");
const { I18N: translations } = strings();
const page = vm.createContext({ translations });
vm.runInContext(source + `
  for (const [lang, words] of Object.entries(translations)) Object.assign(I18N[lang], words);
  this.language = (lang) => { locale = lang; };
`, page);

for (const lang of ["en", "zh", "zh-TW", "ja", "de"]) {
  test(`${lang}: app and plugin templates use Pigeon and preserve technical values`, () => {
    page.language(lang);
    assert.match(page.t("via magpie"), /Pigeon/);
    assert.match(page.t("Run by the magpie serving the gateway"), /Pigeon/);
    assert.match(page.t("Reported by the app that made it, through POST /v1/magpie/usage/requests: the call went straight to its vendor, not through magpie."), /\/v1\/magpie\/usage\/requests/);
    const serverName = page.t("It has a server called magpie of its own, which magpie leaves as it is");
    assert.match(serverName, /“magpie”/);
    assert.match(serverName, /Pigeon/);
    assert.match(page.t("Configured for Magpie · switch on to move to Pigeon"), /Magpie/);
    assert.equal(page.t("private provider magpie"), "private provider magpie");
    assert.match(page.t("{agent} is connected to magpie", { agent: "custom magpie agent" }), /custom magpie agent.*Pigeon/);
  });
}

test("English agent notices keep literal names and brand the app's prose", () => {
  page.language("en");
  const notice = page.tNotice("In your JetBrains IDE (2026.3, or 2026.2 with the Air plugin), pick Magpie in Air's agent menu — restart the IDE if it isn't listed yet: magpie's models and routing groups are in its model menu.");
  assert.match(notice, /pick “Magpie” in Air's agent menu/);
  assert.match(notice, /Pigeon's models/);
  assert.equal(
    page.tNotice("agy takes magpie's gateway and model only from how it is started — start it with /tmp/magpie/run"),
    "agy takes Pigeon's gateway and model only from how it is started — start it with /tmp/magpie/run",
  );
  assert.match(page.t("start it with magpie serve, or open magpie at login"), /pigeon serve, or open Pigeon/);
});
