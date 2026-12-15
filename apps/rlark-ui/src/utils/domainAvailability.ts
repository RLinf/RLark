// 任务详情页的「网络域仍然存在吗」判定。
//
// Domain 对象是网络域 IP 分配的入口：域被删除后，控制器不会再为该任务的 Pod
// 分配网络域 IP，但 Pod 本身照常启动，界面上看不出任何异常。任务详情页因此需要
// 周期性地把任务记录的域名字与当前现存的 Domain 比对一次。
//
// 判定本身是纯函数，页面的周期刷新只负责把每一轮查询结果喂进来。这样
// 「删除后出现告警、同名恢复后告警消失、查询失败不误报且下一轮恢复」这些时序
// 行为可以在测试里逐轮驱动，而不是只对源码做字符串断言。

export interface DomainAvailability {
  /** 这轮判定对应的网络域名；与当前任务不一致时，之前的结果不再有意义。 */
  domain: string;
  /** 引用存在但当前不存在于 Domain 列表中。 */
  missing: boolean;
}

export const NONE_DOMAIN_AVAILABILITY: DomainAvailability = {
  domain: "",
  missing: false,
};

export interface NamedObject {
  metadata?: { name?: string } | null;
}

/**
 * 把一次 Domain 列表查询结果合并进上一轮的判定。
 *
 * - 任务没有网络域：不告警。
 * - 查询失败（`domains` 为 `null`）：无法证明域已被删除，不新增告警；域名不变
 *   时保留上一轮的结论，下一轮查询成功会重新校准。
 * - 查询成功：只要该名字仍在列表中就不告警，否则告警并给出「编辑后重启」入口。
 */
export function nextDomainAvailability(
  previous: DomainAvailability | null | undefined,
  domain: string | undefined,
  domains: NamedObject[] | null,
): DomainAvailability {
  const name = (domain ?? "").trim();
  if (!name) return NONE_DOMAIN_AVAILABILITY;

  if (domains === null) {
    // 查询失败既不能证明域存在，也不能证明它被删除。
    if (previous && previous.domain === name) return previous;
    return { domain: name, missing: false };
  }

  const exists = domains.some((item) => item.metadata?.name === name);
  return { domain: name, missing: !exists };
}

/** 当前是否要展示「网络域已被删除」告警。域名不匹配的历史结果一律不采用。 */
export function isDomainMissing(
  availability: DomainAvailability,
  domain: string | undefined,
): boolean {
  const name = (domain ?? "").trim();
  if (!name) return false;
  return availability.domain === name && availability.missing;
}
