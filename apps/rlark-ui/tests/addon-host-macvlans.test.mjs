import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { addonsApi } from "../dist/test/backend.js";

// Render the real forms without adding a component-test framework.
const require = createRequire(import.meta.url);
const source = await readFile(new URL("../src/admin/Addons.tsx", import.meta.url), "utf8");
const compiled = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
}).outputText;
const exports = {};
runInNewContext(compiled, {
  exports,
  require: (name) => name === "../backend" ? { addonsApi } : require(name),
});
const network = "- host_nic: eno1\n  name: device0\n  ip: 172.16.0.0/24";
const advanced = "config:\n  model: franka\n  ros:\n    enabled: true";
const addon = {
  name: "embodied-runtime-device-plugin",
  parameters: [
    { name: "hostMacvlans", displayName: "宿主 macvlan 配置", type: "text" },
    ...["rosEnabled", "cameraEnabled", "ros2Enabled", "webhookEnabled"].map((name) => ({
      name, displayName: name, type: "enum", default: "false", options: ["true", "false"],
    })),
    { name: "chartValues", displayName: "高级配置（YAML）", type: "text" },
  ],
};

test("install and configure forms render catalog hostMacvlans as a textarea", () => {
  const install = renderToStaticMarkup(createElement(exports.AddonInstallPage, {
    addon, clusters: [], lang: "zh", onBack() {}, onInstalled() {},
  }));
  assert.match(install, /宿主 macvlan 配置/);
  assert.match(install, /<textarea/);
  assert.match(install, /高级配置（YAML）/);
  assert.doesNotMatch(install, /使用默认值|Chart|Helm/);
  assert.equal((install.match(/<option value="false" selected="">false<\/option>/g) ?? []).length, 4);
  const configure = renderToStaticMarkup(createElement(exports.AddonConfigPage, {
    addon, installed: { clusterId: "cluster", metadata: { name: addon.name }, spec: { values: { hostMacvlans: network, chartValues: advanced, rosEnabled: "true", cameraEnabled: "false" } } },
    lang: "zh", onBack() {}, onSaved() {},
  }));
  assert.match(configure, /宿主 macvlan 配置/);
  assert.ok(configure.includes(network));
  assert.ok(configure.includes(advanced));
  assert.doesNotMatch(configure, /使用默认值|Chart|Helm/);
  assert.equal((configure.match(/<option value="false" selected="">false<\/option>/g) ?? []).length, 3);
  assert.match(configure, /<option value="true" selected="">true<\/option>/);
  assert.match(configure, /<option value="false" selected="">false<\/option>/);
  const blankSwitches = renderToStaticMarkup(createElement(exports.AddonConfigPage, {
    addon, installed: { clusterId: "cluster", metadata: { name: addon.name }, spec: { values: { rosEnabled: "", cameraEnabled: "", ros2Enabled: "", webhookEnabled: "" } } },
    lang: "zh", onBack() {}, onSaved() {},
  }));
  assert.equal((blankSwitches.match(/<option value="false" selected="">false<\/option>/g) ?? []).length, 4);
  const optionalText = renderToStaticMarkup(createElement(exports.AddonConfigPage, {
    addon: { ...addon, parameters: [{ name: "image", type: "string", default: "example/default-image" }] },
    installed: { clusterId: "cluster", metadata: { name: addon.name }, spec: { values: { image: "" } } },
    lang: "zh", onBack() {}, onSaved() {},
  }));
  assert.ok(!optionalText.includes("example/default-image"));
  const english = renderToStaticMarkup(createElement(exports.AddonInstallPage, {
    addon, clusters: [], lang: "en", onBack() {}, onInstalled() {},
  }));
  assert.doesNotMatch(english, /Use default|Chart|Helm/);
  assert.equal((english.match(/<option value="false" selected="">false<\/option>/g) ?? []).length, 4);
});

test("install and update requests preserve hostMacvlans YAML", async () => {
  globalThis.sessionStorage = { getItem: () => null };
  const requests = [];
  globalThis.fetch = async (input, init) => {
    requests.push({ path: String(input), method: init.method, body: JSON.parse(init.body) });
    return new Response(null, { status: 200 });
  };
  const body = { addonName: addon.name, values: { hostMacvlans: network, chartValues: advanced, rosEnabled: "true", cameraEnabled: "false", ros2Enabled: "false", webhookEnabled: "false" } };
  await addonsApi.install("cluster", body);
  await addonsApi.update("cluster", addon.name, body);
  assert.deepEqual(requests, [
    { path: "/api/v1/clusters/cluster/addons", method: "POST", body },
    { path: `/api/v1/clusters/cluster/addons/${addon.name}`, method: "PUT", body },
  ]);
});
