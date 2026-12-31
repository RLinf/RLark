import assert from "node:assert/strict";
import test from "node:test";
import { createJobRefresh } from "../dist/test/utils/jobRefresh.js";

test("slow initial and subsequent requests survive multiple refresh ticks", async () => {
  const refresh = createJobRefresh();
  for (let i = 0; i < 2; i++) {
    let signal, finish;
    const pending = refresh.run((s) => {
      signal = s;
      return new Promise((resolve) => { finish = resolve; });
    });
    assert.equal(refresh.run(assert.fail), pending);
    assert.equal(refresh.run(assert.fail), pending);
    assert.equal(signal.aborted, false);
    finish();
    await pending;
  }
});

test("filter cleanup aborts stale work and late completion cannot unlock the next request", async () => {
  const refresh = createJobRefresh();
  let oldSignal, releaseOld, releaseNew;
  const old = refresh.run((s) => {
    oldSignal = s;
    return new Promise((resolve) => { releaseOld = resolve; });
  });
  refresh.cancel();
  assert.ok(oldSignal.aborted);
  const next = refresh.run(() => new Promise((resolve) => { releaseNew = resolve; }));
  releaseOld();
  await old;
  assert.equal(refresh.run(assert.fail), next);
  releaseNew();
  await next;
  await assert.rejects(refresh.run(async () => { throw Error("offline"); }), /offline/);
  let directory;
  await refresh.run(async (s) => { directory = s; });
  refresh.cancel();
  assert.ok(directory.aborted);
});
