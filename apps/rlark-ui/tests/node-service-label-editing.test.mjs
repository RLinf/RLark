import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../src/admin/AdminPage.tsx", import.meta.url), "utf8");

test("node-only backend label controls are disabled in both editors", () => {
  for (const value of ["value", "v", "ctx.newLabelKey", "ctx.newLabelValue"]) {
    assert.match(source, new RegExp(`value=\\{${value.replaceAll(".", "\\.")}\\}\\s+disabled=\\{serviceOnly\\}`));
  }
  assert.equal((source.match(/disabled=\{serviceOnly\}\s+onClick=\{ctx\.onAddLabel\}/g) ?? []).length, 2);
});

test("saving node-only administrator metadata never relays backend labels", () => {
  assert.match(source, /originalNode\?\.spec\.runtime\?\.type === "Docker"/);
  assert.match(source, /originalNode\?\.spec\.runtime\?\.type === "Raw"/);
  assert.match(source, /if \(!serviceOnly && Object\.keys\(labelPatch\)\.length > 0\) \{\s*await nodesApi\.patchLabels/);
  assert.match(source, /await nodesApi\.patch\(\s*nodeName,\s*\{ metadata: \{ annotations: annotationPatch \} \}/);
});
