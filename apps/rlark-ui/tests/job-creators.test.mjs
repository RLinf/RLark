import assert from "node:assert/strict";
import test from "node:test";
import { crdToJob } from "../dist/test/utils/crd.js";
import {
  creatorKey,
  creatorName,
  creatorOptions,
  loadCreatorNames,
} from "../dist/test/utils/jobCreators.js";

const job = Object.freeze(
  crdToJob({
    metadata: {
      name: "test",
      labels: { "rlark.io/tenant-id": "te-a" },
      annotations: {
        "rlark.io/created-by": "u-1",
        "rlark.io/created-by-username": "before",
      },
    },
  }),
);
const member = {
  tenantId: "te-a",
  subjectId: "u-1",
  username: "after",
  status: "Active",
  subjectType: "User",
};
const read = (jobs, fn) =>
  loadCreatorNames(jobs, fn, new AbortController().signal);

test("renames historical Job labels and keeps filter selection and snapshot intact", async () => {
  const names = await read([job], async () => ({ items: [member] }));
  const key = creatorKey(job);
  assert.equal(creatorName(job, names), "after");
  assert.deepEqual(creatorOptions([job, job], names), [
    { value: key, label: "after" },
  ]);
  assert.equal(creatorOptions([job], new Map())[0].value, key);
  assert.equal(job.owner, "before");
  assert.equal(job.creatorID, "u-1");
});

test("matches tenant and user IDs, keeps homonyms separate and batches by tenant", async () => {
  const other = { ...job, tenantID: "te-b" };
  const otherUser = { ...job, creatorID: "u-2" };
  const calls = [];
  const names = await read([job, job, other, otherUser], async (id) => {
    calls.push(id);
    return {
      items: [
        member,
        { ...member, tenantId: "te-b", username: "other" },
        { ...member, tenantId: "te-b", subjectId: "u-2", username: "wrong" },
      ],
    };
  });
  assert.deepEqual(calls.sort(), ["te-a", "te-b"]);
  assert.deepEqual(
    [job, other, otherUser].map((j) => creatorName(j, names)),
    ["after", "other", "before"],
  );
  const options = creatorOptions([job, other], new Map());
  assert.equal(new Set(options.map((o) => o.label)).size, 2);
  assert.equal(new Set(options.map((o) => o.value)).size, 2);
});

test("membership lookup failure, inactive and missing users fall back and recover", async () => {
  const legacy = { ...job, creatorID: undefined };
  const fallback = await read([job], async () => {
    throw Error("offline");
  });
  assert.equal(creatorName(job, fallback), "before");
  assert.equal(creatorName({ ...job, owner: "" }, fallback), "u-1");
  for (const items of [
    [],
    [{ ...member, status: "Removed" }],
    [{ ...member, username: "  " }],
    [{ ...member, subjectType: "ServiceAccount" }],
  ]) {
    assert.equal(
      creatorName(job, await read([job], async () => ({ items }))),
      "before",
    );
  }
  const live = await read([job, legacy], async () => ({ items: [member] }));
  assert.equal(creatorName(job, live), "after");
  assert.equal(creatorName(legacy, live), "before");
  assert.equal(crdToJob({ metadata: {} }).tenantID, "default");
});
test("an interrupted refresh drops late directory responses", async () => {
  const controller = new AbortController();
  const names = await loadCreatorNames(
    [job],
    async () => {
      controller.abort();
      return { items: [member] };
    },
    controller.signal,
  );
  assert.equal(names.size, 0);
});

test("a reused username does not move a filter to the new account", async () => {
  const reused = { ...job, creatorID: "u-2" };
  const recent = { ...job, owner: "after" };
  const names = await read([job, recent, reused], async () => ({
    items: [member, { ...member, subjectId: "u-2", username: "before" }],
  }));
  assert.equal(creatorKey(job), creatorKey(recent));
  assert.notEqual(creatorKey(job), creatorKey(reused));
  assert.deepEqual(creatorOptions([job, recent, reused], names), [
    { value: creatorKey(job), label: "after" },
    { value: creatorKey(reused), label: "before" },
  ]);
});

test("one unavailable tenant does not hide names from other tenants", async () => {
  const other = { ...job, tenantID: "te-b" };
  const names = await read([job, other], async (id) => {
    if (id === "te-b") throw Error("unavailable");
    return { items: [member] };
  });
  assert.equal(creatorName(job, names), "after");
  assert.equal(creatorName(other, names), "before");
});
