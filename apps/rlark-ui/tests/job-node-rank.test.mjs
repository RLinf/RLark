import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import {
  getNodeRank,
  POD_INSTANCE_INDEX_LABEL,
} from "../dist/test/utils/job.js";

const pod = {
  taskName: "training-worker",
  taskNamespace: "agent-a",
  instanceIndex: "0",
};

function task(start, namespace = "agent-a") {
  return {
    metadata: {
      name: pod.taskName,
      namespace,
      annotations: { "rlark.io/ray-node-rank-start": start },
    },
  };
}

test("rank is nodeRankStart plus the reported instance index, including zero", () => {
  assert.equal(getNodeRank(pod, [task("0")]), "0");
  assert.equal(getNodeRank(pod, [task("1")]), "1");
  assert.equal(getNodeRank({ ...pod, instanceIndex: "3" }, [task("5")]), "8");
});

test("rank is independent of pod names and aliases", () => {
  for (const podName of ["training-worker-3", "training-worker-3-random"]) {
    assert.equal(
      getNodeRank(
        { ...pod, podName, instanceIndex: "3", aliases: ["head-0"] },
        [task("1")],
      ),
      "4",
    );
  }
});

test("task association matches namespace as well as name", () => {
  assert.equal(getNodeRank(pod, [task("50", "agent-b"), task("1")]), "1");
  assert.equal(getNodeRank(pod, [task("50", "agent-b")]), "—");
  assert.equal(getNodeRank({ ...pod, taskNamespace: "" }, [task("1")]), "—");
  assert.equal(getNodeRank({ ...pod, taskName: "" }, [task("1")]), "—");
});

test("missing or invalid instance indices are not guessed from pod names or env", () => {
  assert.equal(getNodeRank(undefined, [task("1")]), "—");
  for (const instanceIndex of [undefined, "", "-1", "2abc", "1.5", " 2", "2147483648"]) {
    assert.equal(
      getNodeRank(
        {
          ...pod,
          instanceIndex,
          podName: "training-worker-2",
          env: [{ name: "RLINF_NODE_RANK", value: "99" }],
        },
        [task("1")],
      ),
      "—",
    );
  }
});

test("missing or malformed rank offsets stay unknown", () => {
  assert.equal(getNodeRank(pod, []), "—");
  for (const start of [undefined, "", "3abc", "1.5", "9007199254740992"]) {
    assert.equal(getNodeRank(pod, [task(start)]), "—");
  }
});

test("worker rows read the control-plane instance-index label and use the shared calculation", async () => {
  assert.equal(POD_INSTANCE_INDEX_LABEL, "rlark.io/instance-index");
  const source = await readFile(new URL("../src/pages/Jobs.tsx", import.meta.url), "utf8");
  assert.match(source, /instanceIndex: item\.metadata\?\.labels\?\.\[POD_INSTANCE_INDEX_LABEL\]/);
  assert.match(source, /getNodeRank\(pod, tasks\)/);
  assert.doesNotMatch(source, /pod\.env\?\.find/);
});