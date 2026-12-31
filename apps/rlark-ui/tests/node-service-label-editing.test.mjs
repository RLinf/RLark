import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(
  new URL("../src/components/NodeMetadata.tsx", import.meta.url),
  "utf8",
);

test("node services expose maintained intent but reject one-shot backend edits", () => {
  assert.match(source, /node\.spec\.runtime\?\.type === "Docker"/);
  assert.match(source, /node\.spec\.runtime\?\.type === "Raw"/);
  assert.match(source, /if \(currentService \|\| held\)/);
  assert.match(
    source,
    /disabled=\{service \|\| held \|\| !node\.metadata\.uid\}/,
  );
  assert.match(source, /One-shot metadata editing is unavailable/);
  assert.match(source, /nodesApi\.patchAnnotations/);
});

test("saving node-only administrator metadata never relays backend labels", () => {
  const managementEditor = source.split("type MetadataKind")[0];
  assert.match(
    managementEditor,
    /managementPatch\(current, draft, changed, removed\)/,
  );
  assert.match(managementEditor, /metadata\.annotations\?\.\[key\] !==/);
  assert.doesNotMatch(managementEditor, /window\.confirm|(?<!await )confirm\(/);
  assert.match(
    managementEditor,
    /resourceVersion: current\.metadata\.resourceVersion/,
  );
  assert.doesNotMatch(
    managementEditor,
    /patchLabels|patchAnnotations|nodeLabels:/,
  );
  const admin = readFileSync(
    new URL("../src/admin/AdminPage.tsx", import.meta.url),
    "utf8",
  );
  assert.doesNotMatch(admin, /NodeDetailPanel|sharedProps|const saveLabels/);
});
