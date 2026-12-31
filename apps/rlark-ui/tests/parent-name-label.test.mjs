import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

// 控制面把父对象名写成 `sha256.<摘要>` 标签，可读的原名写在 `<label>-name`
// 注解里。浏览器算不出摘要，所以检索一律走 UID 标签，展示一律读注解。
const { crdToJob, parentNameFromLabel } = await import(
  "../dist/test/utils/crd.js"
);

const jobsSource = readFileSync(
  new URL("../src/pages/Jobs.tsx", import.meta.url),
  "utf8",
);
const createJobSource = readFileSync(
  new URL("../src/pages/CreateJob.tsx", import.meta.url),
  "utf8",
);
const clustersSource = readFileSync(
  new URL("../src/pages/Clusters.tsx", import.meta.url),
  "utf8",
);
const nodeWorkloadsSource = readFileSync(
  new URL("../src/utils/nodeWorkloads.ts", import.meta.url),
  "utf8",
);

test("parentNameFromLabel prefers the annotation over the label", () => {
  assert.equal(
    parentNameFromLabel(
      {
        labels: { "rlinf.io/job": "sha256.0123456789abcdef0123456789abcdef" },
        annotations: { "rlinf.io/job-name": "jo-d41977980d9b4ff5" },
      },
      "rlinf.io/job",
    ),
    "jo-d41977980d9b4ff5",
  );
});

test("parentNameFromLabel still reads a legacy verbatim label", () => {
  assert.equal(
    parentNameFromLabel(
      { labels: { "rlinf.io/job": "jo-d41977980d9b4ff5" } },
      "rlinf.io/job",
    ),
    "jo-d41977980d9b4ff5",
  );
});

test("parentNameFromLabel never reports a digest as a name", () => {
  assert.equal(
    parentNameFromLabel(
      { labels: { "rlinf.io/job": "sha256.0123456789abcdef0123456789abcdef" } },
      "rlinf.io/job",
    ),
    "",
  );
  assert.equal(parentNameFromLabel(undefined, "rlinf.io/job"), "");
  assert.equal(parentNameFromLabel({}, "rlinf.io/job"), "");
});

test("crdToJob carries the Job UID so child lookups have a selector value", () => {
  const job = crdToJob({
    apiVersion: "rlinf.io/v1alpha1",
    kind: "Job",
    metadata: { name: "jo-d41977980d9b4ff5", uid: "job-uid-1" },
    spec: { tasks: [] },
  });

  assert.equal(job.uid, "job-uid-1");
});

test("child lookups select by UID label instead of rebuilding a name", () => {
  assert.match(jobsSource, /`rlinf\.io\/job-uid=\$\{job\.uid\}`/);
  assert.match(jobsSource, /`rlark\.io\/task-uid in \(\$\{workerTaskUIDsKey\}\)`/);
  assert.match(createJobSource, /const editUid = editTarget\?\.uid/);
  assert.match(createJobSource, /`rlinf\.io\/job-uid=\$\{editUid\}`/);

  // A name label now holds a digest, so selecting on it can only miss.
  assert.doesNotMatch(jobsSource, /rlinf\.io\/job=\$\{/);
  assert.doesNotMatch(jobsSource, /rlark\.io\/task-name in \(/);
  assert.doesNotMatch(createJobSource, /rlinf\.io\/job=\$\{/);
});

test("job names are displayed from the annotation reader, not the raw label", () => {
  assert.match(
    clustersSource,
    /parentNameFromLabel\(task\?\.metadata, "rlinf\.io\/job"\)/,
  );
  assert.match(
    nodeWorkloadsSource,
    /parentNameFromLabel\(task\.metadata, "rlinf\.io\/job"\)/,
  );
  assert.doesNotMatch(clustersSource, /labels\?\.\["rlinf\.io\/job"\]/);
  assert.doesNotMatch(nodeWorkloadsSource, /labels\?\.\["rlinf\.io\/job"\]/);
});
