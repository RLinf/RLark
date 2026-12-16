import assert from "node:assert/strict";
import test from "node:test";
import {
  NONE_DOMAIN_AVAILABILITY,
  isDomainMissing,
  nextDomainAvailability,
} from "../dist/test/utils/domainAvailability.js";

const domains = (...names) => names.map((name) => ({ metadata: { name } }));

// 任务详情页按周期把每一轮 Domain 查询结果喂给这个判定，因此「删除 / 恢复 /
// 查询失败后恢复」必须能在连续多轮之间正确演进，而不是只在打开页面时算一次。
const refresh = (previous, domain, list) =>
  nextDomainAvailability(previous, domain, list);

test("does not warn when the referenced domain still exists", () => {
  const state = refresh(
    NONE_DOMAIN_AVAILABILITY,
    "my-domain",
    domains("my-domain"),
  );
  assert.equal(state.missing, false);
  assert.equal(isDomainMissing(state, "my-domain"), false);
});

test("does not warn when the job has no network domain", () => {
  const state = refresh(
    NONE_DOMAIN_AVAILABILITY,
    undefined,
    domains("my-domain"),
  );
  assert.equal(state.missing, false);
  assert.equal(isDomainMissing(state, undefined), false);
  assert.equal(isDomainMissing(state, ""), false);
});

test("warns after the domain is deleted while the detail page is open", () => {
  const opened = refresh(
    NONE_DOMAIN_AVAILABILITY,
    "my-domain",
    domains("my-domain"),
  );
  assert.equal(isDomainMissing(opened, "my-domain"), false);

  const afterDelete = refresh(opened, "my-domain", domains());
  assert.equal(isDomainMissing(afterDelete, "my-domain"), true);
});

test("clears the warning when a domain with the same name is recreated", () => {
  const deleted = refresh(NONE_DOMAIN_AVAILABILITY, "my-domain", domains());
  assert.equal(isDomainMissing(deleted, "my-domain"), true);

  const restored = refresh(deleted, "my-domain", domains("my-domain"));
  assert.equal(isDomainMissing(restored, "my-domain"), false);
});

test("never reports a warning from a failed query", () => {
  const failedFirst = refresh(NONE_DOMAIN_AVAILABILITY, "my-domain", null);
  assert.equal(isDomainMissing(failedFirst, "my-domain"), false);
});

test("recovers from a failed first query once a later query succeeds", () => {
  // 打开详情页时查询失败：不能误报，但也不能就此放弃。
  const failed = refresh(NONE_DOMAIN_AVAILABILITY, "my-domain", null);
  assert.equal(isDomainMissing(failed, "my-domain"), false);

  // 下一轮查询成功且域已不存在，告警必须出现。
  const afterRetry = refresh(failed, "my-domain", domains("other-domain"));
  assert.equal(isDomainMissing(afterRetry, "my-domain"), true);
});

test("keeps the previous conclusion while a query keeps failing", () => {
  const deleted = refresh(NONE_DOMAIN_AVAILABILITY, "my-domain", domains());
  assert.equal(isDomainMissing(deleted, "my-domain"), true);

  // 域确实已被删除，后续查询失败不应把告警抹掉（否则会掩盖真实故障）。
  const stillFailing = refresh(deleted, "my-domain", null);
  assert.equal(isDomainMissing(stillFailing, "my-domain"), true);

  // 再次查询成功且域确实恢复时，告警才消失。
  const restored = refresh(stillFailing, "my-domain", domains("my-domain"));
  assert.equal(isDomainMissing(restored, "my-domain"), false);
});

test("ignores a stale result computed for a different domain name", () => {
  const otherDomain = refresh(
    NONE_DOMAIN_AVAILABILITY,
    "old-domain",
    domains(),
  );
  assert.equal(isDomainMissing(otherDomain, "old-domain"), true);
  // 任务改绑到另一个域后，旧名字的结论不能套用到新名字上。
  assert.equal(isDomainMissing(otherDomain, "new-domain"), false);
});
