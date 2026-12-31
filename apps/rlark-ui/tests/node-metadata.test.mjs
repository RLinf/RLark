import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  assertSameNode,
  feedbackReasonLabel,
  managementFields,
  managementOverridePresent,
  managementPatch,
  managementValue,
  managementValueWithoutOverride,
  metadataFeedbackStatus,
  metadataStateLabel,
  nodeLabelsRevision,
  reservedMetadataKey,
  resolveNodeCategories,
  sameStringMap,
} from "../dist/test/utils/nodeMetadata.js";
import { getNodeCategories } from "../dist/test/utils/nodeVisibility.js";

const node = {
  metadata: {
    name: "node-a",
    namespace: "scope",
    uid: "uid-a",
    annotations: { "rlark.io/city": "" },
  },
  spec: {},
  status: { observedNodeLabels: { "rlark.io/city": "legacy-city" } },
};
test("maintenance feedback labels preserve unknown states and English machine values", () => {
  assert.equal(metadataStateLabel("Applied", true), "已应用");
  assert.equal(metadataStateLabel("Pending", true), "等待应用");
  assert.equal(metadataStateLabel("Conflict", true), "归属冲突");
  assert.equal(metadataStateLabel("Failed", true), "应用失败");
  assert.equal(metadataStateLabel("Applied", false), "Applied");
  assert.equal(metadataStateLabel("FutureState", true), "FutureState");
});
test("management clearing preserves explicit emptiness and untouched fields", () => {
  assert.equal(managementValue(node, "rlark.io/city"), "");
  assert.deepEqual(
    managementPatch(
      node,
      { "rlark.io/city": "", unrelated: "x" },
      new Set(["rlark.io/city"]),
    ),
    {},
  );
  assert.deepEqual(
    managementPatch(
      { ...node, metadata: { ...node.metadata, annotations: {} } },
      { "rlark.io/city": "" },
      new Set(["rlark.io/city"]),
    ),
    { "rlark.io/city": "" },
  );
  const annotations = Object.fromEntries(
    ["cloud", "edge", "robot"].map((category) => [
      `rlark.io/node-category-${category}`,
      "false",
    ]),
  );
  assert.deepEqual(
    getNodeCategories({
      ...node,
      metadata: { ...node.metadata, annotations },
      status: { observedNodeLabels: { "rlark.io/node-category": "cloud" } },
    }),
    ["unknown"],
  );
});
test("management properties include region and removing an override restores compatibility reads", () => {
  assert.ok(managementFields.some((field) => field.key === "rlark.io/region"));
  const withRegion = {
    ...node,
    metadata: {
      ...node.metadata,
      annotations: { "rlark.io/region": "" },
      labels: { "rlark.io/region": "legacy-region" },
    },
    status: { observedNodeLabels: { "rlark.io/region": "observed-region" } },
  };
  assert.equal(managementValue(withRegion, "rlark.io/region"), "");
  assert.equal(managementOverridePresent(withRegion, "rlark.io/region"), true);
  assert.equal(
    managementValueWithoutOverride(withRegion, "rlark.io/region"),
    "legacy-region",
  );
  assert.deepEqual(
    managementPatch(withRegion, { "rlark.io/region": "legacy-region" }, new Set(), new Set(["rlark.io/region"])),
    { "rlark.io/region": null },
  );
  const removed = {
    ...withRegion,
    metadata: { ...withRegion.metadata, annotations: {} },
  };
  assert.equal(managementValue(removed, "rlark.io/region"), "legacy-region");
});
test("reserved metadata stays read-only and object-instance identity is checked", () => {
  assert.equal(sameStringMap({ a: "1", b: "2" }, { b: "2", a: "1" }), true);
  assert.equal(sameStringMap({ a: "" }, {}), false);
  for (const key of [
    "skip-sync",
    "rlark.io/x",
    "sub.rlark.io/x",
    "k8s.io/x",
    "kubernetes.io/x",
  ])
    assert.equal(reservedMetadataKey(key), true);
  for (const key of ["business", "example.com/x", "notrlark.io/x"])
    assert.equal(reservedMetadataKey(key), false);
  assertSameNode(node, structuredClone(node));
  for (const metadata of [
    { uid: "replacement" },
    { uid: undefined },
    { namespace: "other" },
  ])
    assert.throws(() =>
      assertSameNode(node, {
        ...node,
        metadata: { ...node.metadata, ...metadata },
      }),
    );
});

test("shared Go compatibility fixtures match frontend description and category parsing", () => {
  const fixtures = JSON.parse(
    readFileSync(
      new URL(
        "../../rlark/pkg/nodemetadata/testdata/compatibility.json",
        import.meta.url,
      ),
      "utf8",
    ),
  );
  for (const fixture of fixtures) {
    if (fixture.key) {
      const result = managementValueResult(fixture.node, fixture.key);
      assert.equal(result.value, fixture.value, fixture.name);
      assert.equal(result.exists, fixture.exists, fixture.name);
    } else {
      const resolution = resolveNodeCategories(fixture.node);
      assert.equal(Boolean(resolution.error), Boolean(fixture.invalid), fixture.name);
      if (!fixture.invalid) {
        assert.deepEqual(
          resolution.categories,
          fixture.categories ?? [],
          fixture.name,
        );
      }
    }
  }
});

// Import through nodeMetadata's description semantics without exposing another
// parser: managementValue("") is intentionally indistinguishable from absent
// only to callers that ignore exists, so use the structured helper below.
import { descriptionValue as managementValueResult } from "../dist/test/utils/nodeMetadata.js";

test("shared Go revision vectors match frontend canonical revision hashing", () => {
  const fixtures = JSON.parse(
    readFileSync(
      new URL(
        "../../rlark/pkg/nodemetadata/testdata/revisions.json",
        import.meta.url,
      ),
      "utf8",
    ),
  );
  for (const fixture of fixtures) {
    assert.equal(
      nodeLabelsRevision(fixture.map ?? undefined),
      fixture.revision,
      fixture.name,
    );
  }
});

test("feedback freshness requires generation, desired revision, applied revision and observedAt", () => {
  const feedbackNode = {
    metadata: { name: "n", namespace: "s", uid: "u", generation: 4 },
    spec: { nodeLabels: { b: "2", a: "1" } },
  };
  const desired = nodeLabelsRevision(feedbackNode.spec.nodeLabels);
  const base = {
    observedGeneration: 4,
    desiredRevision: desired,
    appliedRevision: desired,
    state: "Applied",
    reason: "Applied",
    observedAt: "2026-12-17T04:00:00Z",
  };
  assert.equal(
    metadataFeedbackStatus(feedbackNode, "labels", undefined).reason,
    "missing-feedback",
  );
  assert.equal(metadataFeedbackStatus(feedbackNode, "labels", base).current, true);
  assert.equal(
    metadataFeedbackStatus(feedbackNode, "labels", {
      ...base,
      observedGeneration: 3,
    }).reason,
    "stale-generation",
  );
  assert.equal(
    metadataFeedbackStatus(feedbackNode, "labels", {
      ...base,
      desiredRevision: "wrong",
    }).reason,
    "stale-desired",
  );
  assert.equal(
    metadataFeedbackStatus(feedbackNode, "labels", {
      ...base,
      appliedRevision: "wrong",
    }).reason,
    "stale-applied",
  );
  assert.equal(
    metadataFeedbackStatus(feedbackNode, "labels", {
      ...base,
      observedAt: "",
    }).reason,
    "missing-observed-at",
  );
  const pending = metadataFeedbackStatus(feedbackNode, "labels", {
    ...base,
    state: "Pending",
    appliedRevision: "older",
  });
  assert.equal(pending.current, true);
  assert.match(feedbackReasonLabel("stale-desired", true), /revision/);
  assert.match(feedbackReasonLabel("missing-feedback", false), /no feedback/i);
});
