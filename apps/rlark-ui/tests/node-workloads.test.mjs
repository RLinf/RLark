import assert from "node:assert/strict";
import test from "node:test";

import {
  canOpenWorkerTerminal,
  buildNodeWorkloads,
  nodeWorkloadKey,
} from "../dist/test/utils/nodeWorkloads.js";

test("node terminals require a matching creator on the business console", () => {
  const pod = { crName: "pod-1", creatorID: "u-owner" };
  assert.equal(canOpenWorkerTerminal(pod, "u-owner", false), true);
  assert.equal(canOpenWorkerTerminal(pod, "u-other", false), false);
  assert.equal(canOpenWorkerTerminal(pod, undefined, false), false);
  assert.equal(canOpenWorkerTerminal({ crName: "pod-1" }, "u-owner", false), false);
  assert.equal(canOpenWorkerTerminal(pod, undefined, true), true);
  assert.equal(canOpenWorkerTerminal({ crName: "" }, "u-owner", true), false);
});

function task(name, job) {
  return { metadata: { name, labels: job ? { "rlinf.io/job": job } : {} } };
}

function pod({ namespace = "agent-a", node, taskName, phase = "Running" }) {
  return {
    metadata: { namespace, name: `${taskName ?? "pod"}-${node}-${phase}` },
    spec: { taskName },
    status: { phase, node },
  };
}

test("keys workloads by namespace and name so equal node names do not collide", () => {
  const workloads = buildNodeWorkloads(
    [task("rollout-a", "job-a"), task("rollout-b", "job-b")],
    [
      pod({ namespace: "agent-a", node: "node-1", taskName: "rollout-a" }),
      pod({ namespace: "agent-b", node: "node-1", taskName: "rollout-b" }),
    ],
  );

  assert.deepEqual(workloads["agent-a/node-1"], {
    jobs: ["job-a"],
    workers: 1,
  });
  assert.deepEqual(workloads["agent-b/node-1"], {
    jobs: ["job-b"],
    workers: 1,
  });
});

test("counts non-terminal pods and deduplicates their jobs", () => {
  const workloads = buildNodeWorkloads(
    [task("rollout-a", "job-b"), task("rollout-c", "job-a")],
    [
      pod({ node: "node-1", taskName: "rollout-a" }),
      pod({ node: "node-1", taskName: "rollout-a" }),
      pod({ node: "node-1", taskName: "rollout-c" }),
      pod({ node: "node-1", taskName: "rollout-a", phase: "Pending" }),
      pod({ node: "node-2", taskName: "rollout-a", phase: "Failed" }),
      pod({ node: "node-2", taskName: "rollout-a", phase: "Succeeded" }),
    ],
  );

  assert.deepEqual(workloads["agent-a/node-1"], {
    jobs: ["job-a", "job-b"],
    workers: 4,
  });
  assert.equal(workloads["agent-a/node-2"], undefined);
});

// Controllers write the Job name as a digest label plus a readable annotation.
// Tasks written before the digest existed still carry the verbatim name in the
// label, and a Task that only carries the digest has no readable name at all.
test("resolves job names from the annotation, the legacy label, or not at all", () => {
  const annotated = {
    metadata: {
      name: "rollout-annotated",
      labels: { "rlinf.io/job": "sha256.0123456789abcdef0123456789abcdef" },
      annotations: { "rlinf.io/job-name": "job-annotated" },
    },
  };
  const digestOnly = {
    metadata: {
      name: "rollout-digest",
      labels: { "rlinf.io/job": "sha256.fedcba9876543210fedcba9876543210" },
    },
  };

  const workloads = buildNodeWorkloads(
    [annotated, task("rollout-legacy", "job-legacy"), digestOnly],
    [
      pod({ node: "node-1", taskName: "rollout-annotated" }),
      pod({ node: "node-1", taskName: "rollout-legacy" }),
      pod({ node: "node-1", taskName: "rollout-digest" }),
    ],
  );

  // The digest-only Task still contributes a Worker, but contributes no Job
  // name: a digest is never shown as a name.
  assert.deepEqual(workloads["agent-a/node-1"], {
    jobs: ["job-annotated", "job-legacy"],
    workers: 3,
  });
});

test("still counts workers for pods whose Task mirror is missing", () => {
  const workloads = buildNodeWorkloads(
    [],
    [pod({ node: "node-1", taskName: "unknown" })],
  );

  assert.deepEqual(workloads["agent-a/node-1"], { jobs: [], workers: 1 });
});

test("nodeWorkloadKey matches the key produced from pods", () => {
  assert.equal(
    nodeWorkloadKey({ metadata: { name: "node-1", namespace: "agent-a" } }),
    "agent-a/node-1",
  );
});
