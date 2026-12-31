// Code generated from api/config/crd/bases. DO NOT EDIT.

import { IObjectMeta } from "@kubernetes-models/apimachinery/apis/meta/v1/ObjectMeta";
import { Model, ModelData, setValidateFunc, createTypeMetaGuard } from "@kubernetes-models/base";
import { ValidateFunc } from "@kubernetes-models/validate";
import { validate } from "../../_schemas/RlinfIoV1alpha1Domain.js";

export interface IDomain {
  /**
   * APIVersion defines the versioned schema of this representation of an object.
   * Servers should convert recognized schemas to the latest internal value, and
   * may reject unrecognized values.
   * More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources
   */
  "apiVersion": "rlinf.io/v1alpha1";
  /**
   * Kind is a string value representing the REST resource this object represents.
   * Servers may infer this from the endpoint the client submits requests to.
   * Cannot be updated.
   * In CamelCase.
   * More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds
   */
  "kind": "Domain";
  "metadata"?: IObjectMeta;
  "spec"?: {
    "cidr"?: string;
    /**
     * DeniedPeerPublicKeyFingerprints manually denies SSH leaf public keys in
     * SHA256 fingerprint format (ssh.FingerprintSHA256). These are fingerprints
     * of Certificate.Key, not the signing CA's SignatureKey. Manual denials
     * remain independent of cluster disablement and survive cluster re-enabling.
     */
    "deniedPeerPublicKeyFingerprints"?: Array<string>;
    /**
     * DisabledClusterIDs identifies clusters denied access to this Domain by
     * stable Cluster business ID, not namespace or display name. Controllers
     * derive peer-key denials from the disabled clusters' current credentials;
     * historical keys are not covered.
     */
    "disabledClusterIDs"?: Array<string>;
    /**
     * ID is the stable network identifier. On canonical objects it is also the Kubernetes lookup key.
     */
    "id"?: string;
    /**
     * SSHCACert is the optional dedicated signing CA's PEM X.509 certificate.
     * It must be configured together with SSHCAKey. When both are absent, the
     * Server's shared client CA is used. Invalid dedicated configuration denies
     * signing and authentication instead of falling back to the shared CA.
     */
    "sshCACert"?: string;
    /**
     * SSHCAKey is the dedicated signing CA's matching PEM private key. It is
     * sensitive signing material: readers of Domain can read this key. It must
     * never be distributed through DomainPeer or exposed in logs.
     */
    "sshCAKey"?: string;
  };
  "status"?: {
    /**
     * Conditions 记录 Domain 的结构化状态结论，当前仅包含 ConditionTypeValidated
     * （Spec.CIDR 是否合法）。它由 Spec 驱动，写入方必须填写 ObservedGeneration。
     */
    "conditions"?: Array<{
      /**
       * lastTransitionTime is the last time the condition transitioned from one status to another.
       * This should be when the underlying condition changed.  If that is not known, then using the time when the API field changed is acceptable.
       */
      "lastTransitionTime": string;
      /**
       * message is a human readable message indicating details about the transition.
       * This may be an empty string.
       */
      "message": string;
      /**
       * observedGeneration represents the .metadata.generation that the condition was set based upon.
       * For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date
       * with respect to the current state of the instance.
       */
      "observedGeneration"?: number;
      /**
       * reason contains a programmatic identifier indicating the reason for the condition's last transition.
       * Producers of specific condition types may define expected values and meanings for this field,
       * and whether the values are considered a guaranteed API.
       * The value should be a CamelCase string.
       * This field may not be empty.
       */
      "reason": string;
      /**
       * status of the condition, one of True, False, Unknown.
       */
      "status": "True" | "False" | "Unknown";
      /**
       * type of condition in CamelCase or in foo.example.com/CamelCase.
       */
      "type": string;
    }>;
    /**
     * IPAllocations 由 Domain 控制器独占写入，其它组件不得修改。该列表规模随
     * Domain CIDR 增长（/16 可达数万条）。
     */
    "ipAllocations"?: Array<{
      /**
       * IP 是该条目占用的 Domain 虚拟 IP。
       */
      "ip"?: string;
      /**
       * Job 是拥有 Task 的 Job 名称。Job 是集群级资源，因此只有名称没有 namespace。
       * 仅当 Task 的 controller ownerReference 可证明归属于 Job 时才填写，否则为空。
       */
      "job"?: string;
      /**
       * Pod 是上报该 IP 的数据面 Pod，形如 namespace/name。
       */
      "pod"?: string;
      /**
       * Task 是归属的控制面 Task，形如 namespace/name。
       */
      "task"?: string;
    }>;
    /**
     * ObservedGeneration 是 Domain 控制器最近一次完成调谐时所观测到的
     * metadata.generation。它是控制器契约而非 API Server 保证：消费者在依据
     * ipAllocations 做判断前，应比较本字段与 metadata.generation 以识别过期状态。
     */
    "observedGeneration"?: number;
  };
}

export class Domain extends Model<IDomain> implements IDomain {
  "apiVersion": IDomain["apiVersion"];
  "kind": IDomain["kind"];
  "metadata"?: IDomain["metadata"];
  "spec"?: IDomain["spec"];
  "status"?: IDomain["status"];

static apiVersion: IDomain["apiVersion"] = "rlinf.io/v1alpha1";
static kind: IDomain["kind"] = "Domain";
static is = createTypeMetaGuard<IDomain>(Domain);

constructor(data?: ModelData<IDomain>) {
  super();

  this.setDefinedProps({
    apiVersion: Domain.apiVersion,
    kind: Domain.kind,
    ...data
  } as IDomain);
}
}


setValidateFunc(Domain, validate as ValidateFunc<IDomain>);
