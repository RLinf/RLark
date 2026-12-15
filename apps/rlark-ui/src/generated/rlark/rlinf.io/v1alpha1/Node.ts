// Code generated from api/config/crd/bases. DO NOT EDIT.

import { IObjectMeta } from "@kubernetes-models/apimachinery/apis/meta/v1/ObjectMeta";
import { Model, ModelData, setValidateFunc, createTypeMetaGuard } from "@kubernetes-models/base";
import { ValidateFunc } from "@kubernetes-models/validate";
import { validate } from "../../_schemas/RlinfIoV1alpha1Node.js";

export interface INode {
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
  "kind": "Node";
  "metadata"?: IObjectMeta;
  /**
   * NodeSpec contains only management-owned durable desired state. Agents must not
   * write this section; administrative APIs own Unschedulable and Operations.
   * Runtime-specific identity and operation policy is enforced by administrative
   * APIs and authenticated service/reconciliation logic, not type-dependent CEL.
   * Direct management API writes may save unsupported intent without granting
   * authenticated access or execution support.
   */
  "spec"?: {
    /**
     * AgentType is a reserved compatibility field for the Node access form.
     *
     * Deprecated: use Runtime.Type for new integrations. This field must remain in
     * the API and generated CRD while non-Kubernetes runtime implementations are
     * incomplete, so existing resources and clients retain their declared intent.
     */
    "agentType"?: "Kubernetes" | "Docker" | "Raw";
    /**
     * Identity is set by the management API or control plane when the Node is registered.
     */
    "identity"?: {
      /**
       * Domain is the owning Domain identifier.
       */
      "domain"?: string;
      /**
       * ID is the stable RLark business identity of the Node.
       */
      "id"?: string;
      /**
       * Owner is the management principal or controller that owns the Node.
       */
      "owner"?: string;
      /**
       * Tenant is the owning tenant identifier, independent of Kubernetes namespace placement.
       */
      "tenant"?: string;
    };
    /**
     * NodeAnnotations is durable backend annotation intent, separate from
     * management metadata.annotations. Only proven-owned keys may be released.
     * Gateway and reconcilers validate names, reserved domains and the payload
     * budget before effects; values are unrestricted annotation strings.
     */
    "nodeAnnotations"?: {
      [key: string]: string;
    };
    /**
     * NodeLabels is the administrator's desired RLark-managed node label set.
     * Backends apply these labels without adopting unrelated existing labels.
     * Removing a key releases only labels proven to belong to this contract.
     * An omitted map with no prior ownership leaves backend labels untouched.
     * Label syntax and reserved domains are validated by Gateway and backend
     * reconcilers before effects. Direct management API writes can store invalid
     * intent, but reconcilers must not apply it. Avoid unbounded map CEL rules.
     */
    "nodeLabels"?: {
      [key: string]: string;
    };
    /**
     * Operations contains uniquely identified one-shot maintenance or drain requests.
     */
    "operations"?: Array<{
      /**
       * ID is a stable operation identifier supplied by the requester. It is
       * required and must be non-empty: an operation without an identity cannot be
       * tracked, reported, or retried idempotently, so it is rejected at the API
       * boundary rather than dropped by each consumer.
       */
      "id": string;
      /**
       * Type selects the requested one-shot operation.
       */
      "type": "Drain" | "EnterMaintenance";
    }>;
    /**
     * Runtime is the management-selected runtime reference for this Node.
     */
    "runtime"?: {
      /**
       * Name identifies the runtime instance or provider configuration.
       */
      "name"?: string;
      /**
       * Type identifies the configured runtime implementation.
       */
      "type"?: "Kubernetes" | "Docker" | "Raw";
    };
    /**
     * Unschedulable durably blocks placement of new workloads without stopping existing ones.
     */
    "unschedulable"?: boolean;
  };
  /**
   * NodeStatus separates Agent-observed facts from Node Controller-derived lifecycle
   * conclusions. Job and scheduler components consume this status read-only.
   *
   * Each writer owns a disjoint set of fields:
   *   - The control-plane Node Controller owns Phase, Conditions, DrainOperations,
   *     LastHeartbeatTime and LastStatusChangeTime.
   *   - The data-plane observation writer owns Node-local facts, including
   *     ObservedNodeLabels, ObservedNodeAnnotations, capability and workload observations.
   *   - Backend metadata reconcilers own NodeLabelsStatus and NodeAnnotationsStatus.
   *
   * Writers patch only their owned fields. The label reconciler additionally uses
   * an optimistic lock to avoid publishing against a changed management object.
   */
  "status"?: {
    /**
     * ActiveWorkloads is the Agent-observed bounded summary of current workloads.
     */
    "activeWorkloads"?: {
      "pending"?: number;
      /**
       * RLarkManaged is the count of Pods on this Node that are managed by RLark
       * (identified by the RLark task-management annotations). Agent populates it
       * so that controllers can distinguish "Agent hasn't scanned the node yet"
       * from "the node genuinely has zero RLark-managed workloads", which matters
       * for deciding whether a Node Drain operation can complete.
       */
      "rlarkManaged"?: number;
      "running"?: number;
      "stopping"?: number;
      "total"?: number;
    };
    /**
     * Addresses are Agent-observed node addresses.
     */
    "addresses"?: Array<{
      /**
       * The node address.
       */
      "address": string;
      /**
       * Node address type, one of Hostname, ExternalIP or InternalIP.
       */
      "type": string;
    }>;
    /**
     * NodeAgentService is a local management service observation. ReceivedAt and
     * SessionID are assigned by Server; they are not client-provided health claims.
     */
    "agentService"?: {
      "architecture"?: string;
      "executionReason": string;
      /**
       * ExecutionSupported is reported by the assembled execution provider, not
       * inferred from backend reachability or the runtime name.
       */
      "executionSupported": boolean;
      "healthy": boolean;
      "os"?: string;
      "reason": string;
      "receivedAt": string;
      "sequence": number;
      "sessionID": string;
      "version"?: string;
    };
    /**
     * Allocatable is the Kubernetes Node's scheduler-declared capacity after system reservations.
     * Schedulers use this value, together with Used, for placement decisions.
     */
    "allocatable"?: {
      [key: string]: number | string;
    };
    /**
     * NodeBackendObservation records a probe, independently of execution support.
     */
    "backendObservation"?: {
      "reason": string;
      "state": "NotConfigured" | "Available" | "Unavailable";
      "type": "Kubernetes" | "Docker" | "Raw";
      "version"?: string;
    };
    /**
     * CapabilitySnapshot is the Agent-observed structured capability declaration.
     * Transient capability availability is reported by readiness Conditions.
     */
    "capabilitySnapshot"?: {
      "devices"?: Array<{
        /**
         * Available is allocatable capacity less than non-terminal Pod resource requests.
         */
        "available"?: number;
        /**
         * Category is the Kubernetes extended resource name, for example "nvidia.com/gpu".
         */
        "category": string;
        /**
         * Count is the capacity reported by the Kubernetes Node.
         */
        "count"?: number;
      }>;
      /**
       * NodeNetworkCapability describes Node-local networking features supported by the runtime.
       */
      "network"?: {
        "crossCluster"?: boolean;
        "hostNetwork"?: boolean;
        "serviceExposure"?: boolean;
      };
      /**
       * NodeOperationsCapability is reserved for operations whose support is observed locally.
       */
      "operations"?: {
        "exec"?: boolean;
        "logs"?: boolean;
        "terminal"?: boolean;
      };
      /**
       * NodeRuntimeCapability describes the runtime and workload kinds the Agent can run.
       */
      "runtime"?: {
        /**
         * Type identifies the runtime implementation.
         */
        "type"?: "Kubernetes" | "Docker" | "Raw";
        /**
         * Version is the runtime implementation version.
         */
        "version"?: string;
        /**
         * WorkloadKinds lists the workload kinds supported by this runtime.
         */
        "workloadKinds"?: Array<string>;
      };
      /**
       * NodeStorageCapability is reserved for storage support observed locally on the Node.
       */
      "storage"?: {
        "storageClasses"?: Array<string>;
        "volumeTypes"?: Array<string>;
      };
    };
    /**
     * Capacity is the Kubernetes Node's physical resource inventory. It is an informational upper bound,
     * not the schedulable capacity.
     */
    "capacity"?: {
      [key: string]: number | string;
    };
    /**
     * Conditions are calculated only by the Node Controller from desired state and Agent facts.
     * They are observation-driven and therefore carry no per-condition
     * ObservedGeneration; use the status-level ObservedGeneration to tell whether
     * they already reflect the latest Spec.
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
     * DiskPressure is the raw kubelet observation used by the Node Controller to derive ResourcePressure.
     */
    "diskPressure"?: boolean;
    /**
     * DrainOperations is the Node Controller's bounded summary of requested drain operations.
     */
    "drainOperations"?: Array<{
      "blocked"?: number;
      "completed"?: boolean;
      "operationID": string;
      "waiting"?: number;
    }>;
    /**
     * Events is a bounded node-agent-reported diagnostic event summary.
     */
    "events"?: Array<{
      "count"?: number;
      "lastTime"?: string;
      "message"?: string;
      "objectKind"?: string;
      "objectName"?: string;
      "reason": string;
      "source"?: string;
      "type": string;
    }>;
    /**
     * KubernetesCordoned is the raw observation of the local Kubernetes Node's
     * spec.unschedulable reported by the Agent. RLark does not manage that field:
     * a cordoned Kubernetes Node conceals placement from every Pod, not only RLark
     * workloads, so the Agent reports the observation and the Node Controller
     * derives the KubernetesCordoned condition from it without changing RLark's own
     * placement decision. Absence means the Agent has not reported the value.
     */
    "kubernetesCordoned"?: boolean;
    /**
     * KubernetesNodeUID is the Agent-observed UID of the local Kubernetes Node object.
     * It identifies one Node incarnation and is used to correlate Node Drain requests.
     */
    "kubernetesNodeUID"?: string;
    /**
     * KubernetesReady is the raw Kubernetes Node Ready observation reported by the Agent.
     */
    "kubernetesReady"?: boolean;
    /**
     * LastHeartbeatTime is the Agent heartbeat renewal the Node Controller read
     * from the coordination Lease. It is republished through the control-plane
     * clock so that it stays comparable across Nodes, and it only ever moves
     * forward. Agents must not write it.
     */
    "lastHeartbeatTime"?: string;
    /**
     * LastStatusChangeTime is the latest time an Agent-observed or controller-derived state changed.
     */
    "lastStatusChangeTime"?: string;
    /**
     * NodeAnnotationsStatus is owned exclusively by the backend annotation reconciler.
     */
    "nodeAnnotationsStatus"?: {
      "appliedRevision"?: string;
      "desiredRevision"?: string;
      "message"?: string;
      "observedAt": string;
      "observedGeneration"?: number;
      "reason"?: string;
      /**
       * NodeAnnotationsState describes the outcome of applying backend annotations.
       */
      "state": "Pending" | "Applied" | "Conflict" | "Failed";
    };
    /**
     * NodeInfo is Agent-reported operating system, architecture, Agent, and runtime version information.
     */
    "nodeInfo"?: {
      "agentVersion"?: string;
      "architecture"?: string;
      "kernelVersion"?: string;
      "operatingSystem"?: string;
      "runtimeVersion"?: string;
    };
    /**
     * NodeLabelsStatus is owned exclusively by the backend label reconciler.
     */
    "nodeLabelsStatus"?: {
      "appliedRevision"?: string;
      "desiredRevision"?: string;
      "message"?: string;
      "observedAt": string;
      "observedGeneration"?: number;
      "reason"?: string;
      /**
       * NodeLabelsState describes the outcome of applying the desired node labels.
       */
      "state": "Pending" | "Applied" | "Conflict" | "Failed";
    };
    /**
     * NodeServiceSessionID is the Server-owned publication fence for node-only
     * observations. It is a digest, never the credential or session token.
     */
    "nodeServiceSessionID"?: string;
    /**
     * ObservedNodeAnnotations is the backend annotation dictionary, never
     * management metadata. Kubernetes reports native Node annotations except
     * RLark's private ownership records. Docker/Raw report private Agent state.
     * Absence means unobserved; an empty map means no observed annotations.
     */
    "observedNodeAnnotations"?: {
      [key: string]: string;
    };
    /**
     * ObservedNodeLabels is the Agent-observed label dictionary read from the
     * local Kubernetes Node object. It is the user-facing source of truth for
     * what labels are actually present on the data-plane Node. RLark currently
     * writes only RLark-owned system labels (rlark.io/\*) to metadata.labels on
     * the management Node CR; other labels found there are not the data-plane
     * label set. Frontends and operator consoles should display
     * ObservedNodeLabels, not metadata.labels.
     */
    "observedNodeLabels"?: {
      [key: string]: string;
    };
    /**
     * Phase is a concise lifecycle summary calculated only by the Node Controller.
     */
    "phase"?: "Registering" | "Online" | "Degraded" | "Offline" | "Cordoned" | "Draining";
    /**
     * PullProgress is node-agent-reported progress for in-flight image pulls.
     */
    "pullProgress"?: Array<{
      "downloaded": number;
      "image": string;
      "message"?: string;
      "speed": number;
      "status": string;
      "total": number;
    }>;
    /**
     * Storage is a bounded monitoring snapshot and must not be used for placement or capacity decisions.
     */
    "storage"?: {
      "availableBytes"?: number;
      "capacityBytes"?: number;
      "usedBytes"?: number;
    };
    /**
     * Used is the sum of non-terminal Pod resource requests already allocated for scheduling.
     * It is not actual runtime utilization.
     */
    "used"?: {
      [key: string]: number | string;
    };
  };
}

export class Node extends Model<INode> implements INode {
  "apiVersion": INode["apiVersion"];
  "kind": INode["kind"];
  "metadata"?: INode["metadata"];
  "spec"?: INode["spec"];
  "status"?: INode["status"];

static apiVersion: INode["apiVersion"] = "rlinf.io/v1alpha1";
static kind: INode["kind"] = "Node";
static is = createTypeMetaGuard<INode>(Node);

constructor(data?: ModelData<INode>) {
  super();

  this.setDefinedProps({
    apiVersion: Node.apiVersion,
    kind: Node.kind,
    ...data
  } as INode);
}
}


setValidateFunc(Node, validate as ValidateFunc<INode>);
