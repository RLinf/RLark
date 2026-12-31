# Operations and Troubleshooting

## Domain SSH credentials and emergency denial

New Server issuance uses a versioned identity with fixed fields for each purpose
(`admin`, `peer`, `agent`, `node-service`, `domain`, `ssh-guest`). Existing legacy
credentials remain readable; newly issued credentials require readers supporting
v1. Upgrade certificate-consuming Agents and Servers before issuing/replacing
credentials with the new format. Do not assume mixed-version operation: older
readers cannot parse newly issued identities. Rolling back a reader may require
restoring compatible credentials from protected backups; this change does not
provide a legacy issuance switch. Existing public issuance/revocation JSON and CLI
flags are unchanged. See the [purpose-format contract](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/auth/cert/README.md).

Domain `spec.sshCACert` and `spec.sshCAKey` optionally contain a dedicated PEM
X.509 CA certificate and matching RSA private key used to sign SSH user
certificates. Both absent selects the Server's shared `rlark-client-ca`.
Configure both together; invalid, expired or mismatched material blocks signing
and Domain SSH authentication rather than falling back. Updating the CA causes
the controller to replace peer credentials on reconciliation.
CA pairing and material checks run in the program, not in CRD CEL validation;
the API can store incomplete configuration, but signing and authentication reject it.

A dedicated CA key is bound exclusively to its Domain. Reusing that key for
another Domain or a shared client CA blocks Domain signing/authentication.
Certificates issued by a dedicated Domain CA cannot authenticate as SSH guests
or other roles. Server reads authoritative CA bindings for these checks; a
certificate's claimed role or Domain does not establish its issuer's authority.

**Domain contains sensitive CA private material.** Anyone with Domain read access
can obtain its signing key, including through generic Kubernetes/Gateway reads.
Restrict Domain read/write permissions, backups and persistence access to trusted
operators. Do not put private keys in logs or public manifests. DomainPeer carries
only leaf credentials and `sshCAPublicKeys`, never the CA private key. Its readers
can still obtain leaf private keys. Installing a dedicated CA does not establish
complete network isolation or authenticate the target sidecar.

To disable a cluster within a Domain, configure `spec.disabledClusterIDs` using
the Cluster resource's business ID (its current resource name). Membership is
resolved using `Cluster.spec.agentNamespace`; ambiguous or missing mappings
block policy resolution. New credentials are denied for disabled clusters.
For a disabled cluster, the controller does not create a missing DomainPeer.
An existing peer keeps its credentials and continues receiving policy updates;
re-enabling the cluster allows creation or credential renewal on reconciliation.
The Agent's Domain SSH relay rejects a missing certificate or private key with a
credential-missing error instead of attempting private-key-only authentication.
Missing credentials alone do not prove disablement; check the Domain's disabled
cluster list and controller errors to distinguish disablement from bad configuration.

Policy configuration errors are reported as requiring configuration correction,
with a fixed reason such as CA conflict or unresolved cluster; API/backend outages
are reported as temporarily unavailable. See the [policy error contract](../api/reference.md#server-domain-credential-policy).
Both preserve existing peer data. Periodic reconciliation continues so corrections
to Domain, Cluster or peer dependencies can recover without a controller restart;
retries alone do not repair invalid configuration.
Each peer-maintenance pass checks inline Domain CA material once and reads policy
separately for each cluster namespace. A namespace failure does not prevent peer
updates in the other namespaces; the pass still reports failure for retry. Shared
Domain configuration errors (invalid/conflicting CA, invalid manual fingerprint,
or unavailable Domain) stop the remaining peer updates in that pass. Policy data
is not cached across passes, and periodic retries remain enabled.
`spec.deniedPeerPublicKeyFingerprints` holds manual leaf-key denials in OpenSSH
`SHA256:...` format, computed from the leaf public key, not the CA key.

The controller publishes the union of manual denials and disabled clusters'
current peer-key fingerprints to every DomainPeer's
`spec.deniedPeerPublicKeyFingerprints`; the cluster list is not distributed.
Removing a cluster from `disabledClusterIDs` removes only its derived denial,
not a manual denial. Manual denial does not trigger automatic replacement of the
denied key. Historical keys are not tracked. Do not delete a disabled peer as a
recovery action: its current certificate provides the key-denial evidence.

Server applies current Domain policy at new SSH authentication. Existing SSH
transports/channels are not forcibly closed and can continue opening channels;
this is not immediate session eviction. Policy propagation to DomainPeer is
event-driven with a periodic one-minute reconciliation request. Policy/API
failure denies new authentication/signing and leaves existing peer data intact;
restore the inputs/API and reconciliation retries. CA validity and policy
verification can be reused locally, but direct cross-cluster routing is not
enabled by these fields. CA issuer lookup uses SSH `SignatureKey`; trust comes
from management-plane configuration, never an untrusted peer's supplied CA.

The controller checks existing and newly issued credentials with the same rules:
private-key agreement, certificate validity and signature, trusted issuer, Domain
identity and leaf-key denial. A signer without policy support, or a policy without
trusted CA keys, blocks peer creation/update and preserves stored data for retry;
it does not allow an unchecked credential. Denied existing keys remain in place
with the published denial rather than being automatically replaced.

## Health Check Flow

### Domain reconciliation and address changes

Pod reports without both Node and local IP do not receive routes or new peers.
Terminal or deleting reports keep their namespace known, but do not compete with
a ready replacement for an allocation. A replacement with the same management
namespace/local namespace/Pod name reuses its retained address, while its UID,
node, local IP and aliases refresh the route. Different cluster namespaces have
independent Pod identities even when local names match.

If two nonterminal, nondeleting reports with Node and IP claim the same local Pod
identity, Domain's `CredentialPolicyReady` condition shows `False` with reason
`PodIdentityConflict` (see the [condition contract](../api/reference.md#domain-credential-policy-condition)), and reconciliation leaves allocations and
routes unchanged, while continuing policy/credential maintenance for existing
peers. Remove or correct the stale report; the controller does not choose one by
cache ordering. Missing Task metadata does not by itself remove a
reported Pod's route. When the last report leaves a namespace (including a Domain
change), its attributable peer is removed; retained allocations may support later
recreation. For a namespace that still has ready Pods, terminal or removed replicas
are omitted from its published current routes.
If a ready replacement reports a different Task, the retained address's Task/Job
metadata follows that replacement; terminal old reports do not override it.
Retained allocations reserve addresses even after Pod deletion, so scaling down
does not immediately make every address available to differently named replicas.
If this exhausts a small pool, expand the CIDR with the address-change precautions
below; the controller does not silently evict retained reservations on exhaustion.

Existing peers whose namespace contains only terminal or not-yet-ready Pods keep
their stored routes, but still receive CA and denial updates. No peer is created
solely for those Pods. Route retention does not suspend credential-policy checks.

Changing a Domain CIDR retains usable allocations within the new range and
reassigns active Pods whose old address is outside it or is no longer usable.
Invalid and out-of-range retained allocations are removed. This updates management
allocations and peer routes; it does not restart Pods or reconfigure a running
sidecar's local address. Plan workload restart/recreation when changing addresses;
CIDR changes are not a seamless network migration.

For a false `CredentialPolicyReady`, inspect its reason and controller errors:
correct configuration conflicts or restore the policy/signing API and retry.
Condition semantics and freshness are defined in the
[API reference](../api/reference.md#domain-credential-policy-condition).
Configuration-only failures receive a one-minute recheck (with production jitter);
API/write or mixed failures use error backoff. Stale-peer cleanup is attempted
even if another namespace fails. Signing failure retains the old credential but
does not delay publication of newly read CA keys and denials to an existing peer.
The old credential may no longer be trusted after rotation; restore signing to
complete renewal. Repair inputs and reconciliation recovers without discarding
committed allocations.

Check the system from control plane to data plane in this order:

1. **Service Health**: Verify all components are running
2. **Database and kcp**: Check database connectivity and kcp availability
3. **Gateway Authentication**: Verify Gateway API is accessible and accepting requests
4. **Agent Heartbeat**: Confirm agents are connected and reporting
5. **Resource Synchronization**: Verify nodes, resources, and labels are synced
6. **Kubernetes Events**: Check for errors and warnings
7. **Workload Logs**: Review Task and Worker logs
8. **SSH Tunnel Connectivity**: Verify cross-cluster networking

## Common Issues

### Control Plane

| Symptom | Check | Resolution |
|---------|-------|------------|
| Gateway returns 503 | `kubectl get pods -n rlark-system` | Restart unhealthy pods |
| Database connection errors | `kubectl logs -n rlark-system deploy/rlark-server` | Verify db-config.yaml credentials |
| kcp not responding | `kubectl get pods -n rlark-system -l app=kcp` | Check kcp pod logs, restart if needed |

### Agent

| Symptom | Check | Resolution |
|---------|-------|------------|
| Agent not connecting | `kubectl logs -n rlark-system deploy/rlark-agent` | Verify TLS certificates and server address |
| Agent heartbeat missing | Check network connectivity to control plane | Verify firewall rules, DNS resolution |
| Nodes not appearing | `kubectl get nodes -l rlark.io/cluster-id` | Verify node labels are applied |

### Jobs

| Symptom | Check | Resolution |
|---------|-------|------------|
| RLark Job stuck in Pending | `kubectl describe jobs.rlinf.io <name>` | Check nodeSelector matches available nodes |
| Task not created | Check controller-manager logs | Verify Job namespace matches node namespace |
| Worker fails to start | `kubectl describe pod <worker-name>` | Check image pull, resource availability |
| Cross-cluster network fails | Check Domain CRD and SSH tunnels | Verify DomainPeer resources, restart network-sidecar |

#### Main has exited but a Job auxiliary is still running

First check the [sidecar requirements for ephemeral tasks](../user-guide/jobs.md#sidecar-requirements-for-ephemeral-tasks). Agent-driven TERM applies only in non-native sidecar mode to ordinary auxiliaries of an RLark-managed Job, not to init sidecars or persistent workloads. It treats every non-main ordinary container as following main and does not coordinate independently completing work containers.

1. Check the cluster Agent's configured sidecar mode and its startup log's `nativeSidecarContainers` value. The TERM path is active only when that value is false. On a cluster without native support, select `--sidecar-containers=disabled` if automatic inference is unsuitable, then restart the Agent; forcing `enabled` does not add support. Native mode also leaves existing ordinary-container Pods outside this path.
2. Inspect the local Pod with `kubectl --kubeconfig <data-plane-kubeconfig> describe pod <pod-name> -n <workload-namespace>`. Confirm that `main` is currently terminated and identify running ordinary auxiliaries. Each target image must provide `sh` and `kill`, and its PID 1 must handle or forward SIGTERM. Use a network-sidecar image with the signal handler; upgrading only the Agent does not update an existing container's binary.
3. Check the Agent logs for exec failures and verify its local credentials:

   ```bash
   # Use the same local API credentials as the cluster Agent.
   kubectl --kubeconfig <agent-local-kubeconfig> auth can-i create pods/exec -n <workload-namespace>
   ```

   Custom minimal-RBAC installations need this rule on the Agent's local Role/ClusterRole, with a binding that covers the workload namespace; do not grant it to business Pod ServiceAccounts:

   ```yaml
   - apiGroups: [""]
     resources: ["pods/exec"]
     verbs: ["create"]
   ```

Missing tools or exec permission produces an error; successful exec only confirms that the command ran. Inspect each auxiliary's actual termination and exit code: nonzero exit can fail the Job, and ignoring TERM can keep it running. The Agent does not escalate to SIGKILL or force a successful result. Job completion TTL cannot unblock a non-terminal Job. Implementation details are in the [Agent README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md#ordinary-job-container-shutdown).

#### A Worker cannot reach the Head alias

An alias reaches a Worker through three hops, and each hop can be inspected independently. The alias is published only for a scheduled, non-terminal Pod that has reported both a Node and a local IP; a terminal or deleting report keeps its namespace but stops competing for an allocation.

1. **Declared and reported.** Confirm the management Pod's `spec.aliases` contains the alias, and that the alias is the value the Pod template declared: the Ray adapter derives the Head alias from the task name, so a name change produces a different alias.
2. **Published to peers.** Confirm the participating namespace's `DomainPeer.spec.pods` lists the alias with the domain IP it should resolve to. A missing entry means the Domain controller has not accepted the report; check Domain reconciliation and any `PodIdentityConflict` reason rather than editing the peer.
3. **Synchronized into the Pod.** Inspect the Worker's `/etc/hosts` and confirm `<alias>.rlark-domain` maps to the same domain IP, inside the `# BEGIN rlark sidecar` region. NodeServer serves `GET /get_hosts` and `GET /watch_hosts` on the local Unix socket; when the sidecar cannot watch, it falls back to polling. A hosts file that is empty or lacks `localhost` is treated as invalid and left unmodified, so a broken base file blocks every update.

Propagation is asynchronous: a replaced Head reaches the alias only after the new Pod reports, the DomainPeer is updated, and the sidecar rewrites its managed region. Waiting is the correct fix during that window. The mechanism is described in the [network package README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/README.md#key-mechanisms).

#### Placement reports no matching Node

Gateway rejects a Job with a placement error that names the Task template and the selector. Its reason distinguishes three causes that need different fixes, so resolve the reason before acting.

```bash
# Does the Node carry observed labels at all?
kubectl get nodes.rlinf.io <node> -o jsonpath='{.status.observedNodeLabels}'

# Was the field pruned on write, or never written?
kubectl get nodes.rlinf.io <node> -o jsonpath='{.status}' | grep -c observedNodeLabels
```

- `unreported` — the selector uses a native Kubernetes label and the tenant has Nodes without `status.observedNodeLabels`. This has two causes and the message alone cannot tell them apart:
  - The installed `nodes.rlinf.io` CRD predates the Agent image and prunes the field on write. Every Node stays empty no matter how long you wait. Compare the CRD schema with the Agent version and run `rlarkadm upgrade`, which reinstalls the CRDs; replacing component images alone does not update them.
  - The CRD is current but the data-plane Agent has not reported yet. Nodes populate on the next reporting cycle, so retrying after a short wait is enough. Check `kubectl logs -n rlark-system deploy/rlark-agent` for reporting errors if the field stays empty.
  - An empty `status.observedNodeLabels` on every Node is consistent with both causes. If `kubectl get crd nodes.rlinf.io -o jsonpath='{.spec.versions[0].schema.openAPIV3Schema.properties.status.properties.observedNodeLabels}'` returns nothing, the field is missing from the installed schema and the CRD is too old.
- `nomatch` — the labels were reported and the selector matched nothing. The Node labels differ from the selector; inspect `kubectl get nodes.rlinf.io -o custom-columns=NAME:.metadata.name,CITY:.status.observedNodeLabels` and correct the selector or the Node labels.
- `excluded` — the selector matched Nodes but Pod-native constraints removed all of them. Review `nodeName`, host labels, resource requests, GPU requests, and affinity in the Task template.

Do not answer every placement failure with `rlarkadm upgrade`. Only an outdated CRD needs it; a wrong selector or an unschedulable Node does not.

### Storage

| Symptom | Check | Resolution |
|---------|-------|------------|
| PVC stuck in Pending | `kubectl describe pvc <name>` | Check StorageClass exists and provisioner is running |
| Mount fails | Check hostPath exists on node | Verify path permissions and node availability |
| Object storage unreachable | Check storage provider configuration | Verify endpoint, credentials, and network |

### Diagnostics Collection

When collecting diagnostics for issue reports:

```bash
# Component versions
rlark-server --version
rlark-agent --version

# Pod status
kubectl get pods -n rlark-system -o wide

# Recent events
kubectl get events -n rlark-system --sort-by='.lastTimestamp' | tail -50

# Component logs
kubectl logs -n rlark-system deploy/rlark-server --tail=100
kubectl logs -n rlark-system deploy/rlark-agent --tail=100
kubectl logs -n rlark-system deploy/rlark-controller-manager --tail=100

# Resource status
kubectl get nodes -o wide
kubectl get jobs.rlinf.io -A
kubectl get domains -A
```

!!! warning "Diagnostic data safety"
    Record component versions and timestamps when collecting diagnostics. Never include tokens, private keys, or generated credentials in issue reports. Redact passwords from configuration files before sharing.

## Tenants and local accounts

Use the built-in `admin` in the Admin Console to create tenants, assign nodes, and manage infrastructure across tenants. To submit a workload or open a Worker terminal, sign in to the Platform Console with a separate account that belongs to the target tenant. See [Jobs](../user-guide/jobs.md). In a fresh default tenant, `user` holds the ordinary Member role and the Owner is unassigned. To delegate tenant administration, assign a tenant user as Owner through the tenant ownership transfer API. The platform administrator cannot receive membership or ownership.

A platform operator can supply `ownerUsername` and `initialPassword` at tenant creation. The local account, temporary credential, tenant and Owner membership commit together. Omitting the password selects an existing Owner. A tenant Owner can supply `initialPassword` when adding a new member.

An optional tenant description accepts up to 200 Unicode code points on creation or edit. For a new local account or a password change, enter 8–20 characters using at least three of these four groups: A–Z, a–z, 0–9 and `.~!@#$%^&*-_+=`. Only characters from these groups are accepted. Existing accounts can sign in with their stored passwords.

New tenant names are unique ignoring case. Existing duplicate names require an explicit rename by ID. Renaming an account preserves its user ID and is limited to once in seven days.

When changing a membership, refresh the member list after HTTP 409 and check the current roles before retrying. Adding an existing member leaves their roles intact. Transfer ownership to promote the new owner and demote the other owners together.

See [Tenant lifecycle operations](tenant-operations.md) for the scope of suspension and the account and allocation exceptions. The state, suspension policy, reason and audit event are saved together. A second suspension request returns 409 and preserves the first policy. Recording `StopRunning` does not stop existing workloads. Check their actual state separately.

Before releasing a Node allocation, stop new submissions and wait for existing Tasks and Workers to leave the Node. Gateway retains the allocation and returns 409 if it observes occupancy. Dispatch that starts after the check can still race with release.

The tenant overview counts Jobs and Workflows still present in the management API, including finished objects until deletion begins. Allow up to 30 seconds for a successful read to refresh. If the statistics cannot be read, the overview returns 503.
