import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { generateJobCRD } from "../dist/test/utils/job.js";
import { crdToJob } from "../dist/test/utils/crd.js";

const createJobSource = await readFile(
  new URL("../src/pages/CreateJob.tsx", import.meta.url),
  "utf8",
);

function buildJob(runtimeMode, name = "jo-0123456789abcdef", replicas = {}) {
  return generateJobCRD({
    name,
    type: "Custom",
    headerRole: "actor",
    roles: ["actor", "environment"],
    roleResources: Object.fromEntries(
      ["actor", "environment"].map((role) => [role, {
        role,
        cluster: "cluster-a",
        nodeSelector: "",
        replicas: replicas[role] ?? 1,
        cpu: "1",
        memory: "1Gi",
        gpu: "0",
        devices: [],
        image: "busybox:latest",
        prepareScript: "",
        envs: [],
        mounts: [],
      }]),
    ),
    runtimeMode,
    runScript: "echo ready",
    domain: "",
  });
}

test("edit and clone share the source job's runtime-mode initializer", () => {
  assert.match(createJobSource, /const sourceJob = editJob \?\? cloneJob;/);
  assert.match(
    createJobSource,
    /const \[runtimeMode, setRuntimeMode\] = useState<"persistent" \| "ephemeral">\(\s*sourceJob\?\.runtimeMode === "ephemeral" \? "ephemeral" : "persistent",\s*\);/,
  );
  assert.match(createJobSource, /generateJobCRD\(\{[^]*?runtimeMode,/);
});

for (const [mode, carrierType] of [
  ["ephemeral", "rlinf.io/kubernetes-batchjob"],
  ["persistent", "rlinf.io/kubernetes-statefulset"],
]) {
  for (const action of ["edit", "clone"]) {
    test(`${action} preserves ${mode} mode for every role`, () => {
      const original = buildJob(mode, undefined, { actor: 1, environment: 3 });
      for (const task of original.spec.tasks) {
        assert.deepEqual(task.workload.carrier.parameters, {
          [mode === "ephemeral" ? "completions" : "replicas"]: task.role === "actor" ? 1 : 3,
        });
      }
      const sourceJob = crdToJob(original);
      assert.equal(sourceJob.runtimeMode, mode);
      const result = buildJob(
        sourceJob.runtimeMode,
        action === "edit" ? original.metadata.name : "jo-fedcba9876543210",
        Object.fromEntries(sourceJob.resources.map((resource) => [resource.role, resource.replicas])),
      );
      assert.deepEqual(sourceJob.resources.map((resource) => resource.replicas), [1, 3]);
      for (const task of result.spec.tasks) {
        assert.equal(task.workload.carrier.type, carrierType);
        assert.deepEqual(task.workload.carrier.parameters, {
          [mode === "ephemeral" ? "completions" : "replicas"]: task.role === "actor" ? 1 : 3,
        });
      }
      assert.deepEqual(crdToJob(result).resources.map((resource) => resource.replicas), [1, 3]);
      assert.equal(crdToJob(result).runtimeMode, mode);
    });
  }
}

for (const [name, parameters, expected] of [
  ["completions", { completions: 4 }, 4],
  ["default", {}, 1],
  ["null completions default", { completions: null }, 1],
  ["zero completions", { completions: 0 }, 0],
  ["parallelism is not the count", { completions: 3, parallelism: 1 }, 3],
  ["parallelism alone defaults", { parallelism: 3 }, 1],
  ["replicas are not a fallback", { replicas: 3 }, 1],
  ["replicas do not override completions", { replicas: 3, completions: 4 }, 4],
  ["string count", { completions: "3" }, 1],
  ["negative count", { completions: -1 }, 1],
  ["fractional count", { completions: 1.5 }, 1],
  ["boolean count", { completions: true }, 1],
  ["overflow", { completions: 2147483648 }, 1],
]) {
  test(`BatchJob instance count: ${name}`, () => {
    const original = buildJob("ephemeral");
    for (const task of original.spec.tasks) {
      task.workload.carrier.parameters = parameters;
    }
    assert.deepEqual(crdToJob(original).resources.map((resource) => resource.replicas), [expected, expected]);
  });
}

test("StatefulSet count does not use BatchJob completions", () => {
  const original = buildJob("persistent");
  original.spec.tasks[0].workload.carrier.parameters = { completions: 4 };
  original.spec.tasks[1].workload.carrier.parameters = { replicas: 3, completions: 4 };
  assert.deepEqual(crdToJob(original).resources.map((resource) => resource.replicas), [1, 3]);
});
