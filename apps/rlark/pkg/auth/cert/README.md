# Certificate utilities

## Scope

This package loads and issues X.509 and SSH credentials. Domain helpers validate
inline signing CA material and verify SSH user certificates against explicitly
trusted Domain public keys and leaf-key denials. They do not implement routing,
tenant authorization or SSH proof of private-key possession.

## Interactions and contracts

Server resolves current Domain policy before signing and SSH authentication.
The Domain controller reads public policy through the administrator-only
`POST /api/core/v1/certificates/domain-policy` Server endpoint, using `domainID` and
`clusterID`. Its response contains `publicKeys`, `deniedKeys` and the requesting
cluster's `disabled` flag; it contains no CA private material. This is an internal
controller endpoint, not a Gateway API. See the [operator guide](https://github.com/RLinf/RLark/blob/main/apps/rlark/docs/admin-guide/operations.md).

## Key mechanisms

### Certificate purpose format

New Server-issued identities use a `v1` envelope with `version`, `profile`, one
purpose-specific identity payload and separate `grants`. The issuer constructs
grants; issuance requests cannot supply them. The following purpose contracts
are fixed:

| Profile | Identity payload | Issuer-generated grants | Signing authority |
| --- | --- | --- | --- |
| `admin` | `admin: {}` | Administrator and Kubernetes impersonation passthrough | Shared client CA |
| `peer` | `peer.peerID` | RemoteDialer peer token | Shared client CA |
| `agent` | `agent.clusterID` | Derived namespace, ServiceAccount impersonation and RemoteDialer client ID | Shared client CA |
| `node-service` | `node.tenantID`, `clusterID`, `nodeID`, `runtime` | None | Shared client CA |
| `domain` | `domain.clusterID`, `domainID` | None | Selected Domain CA |
| `ssh-guest` | `sshGuest.subject`, `keyID` | None | Shared client CA |

Omitted node tenant is normalized by Server before signing. Administrator identity
is a role credential, not a per-user identity; peer tokens retain their existing
semantics. Cluster fields preserve existing caller values and namespace resolution;
this format does not migrate business identity or grant new access capabilities.

The envelope is encoded in SSH extension `x-rlark-identity@rlark.io` or X.509
extension OID `1.3.6.1.4.1.99999.33`. Readers validate version, exactly one matching
purpose payload, required fields and purpose-specific grants before projecting to
the existing metadata consumers. Unknown versions/fields and invalid envelopes
are rejected without fallback. Legacy metadata-only credentials remain readable
through their existing extension. Production Server issuance writes only the v1
format; low-level legacy signing remains for compatibility fixtures.

The HTTP API, Server bootstrap and administration CLI use the
`security.CertificateIssue`, `CertificateResult` and `CertificateRevocation`
contracts directly. There is no flattened `ClientID` request shared between users,
clusters and nodes. SSH proof of private-key possession and CA/Domain policy
checks remain separate from identity-format validation.

Dedicated CA configuration is all-or-nothing and checks CA validity, signing
usage and certificate/private-key agreement. Absent configuration uses the shared
client CA.

Server enforces exclusive dedicated CA bindings: reuse across Domains or with a
shared client CA blocks Domain operations, and dedicated issuers cannot authorize
other SSH roles. Binding-read failures reject authentication rather than trusting
the certificate's claimed role.

SSH issuer selection indexes trusted public keys by SHA256 fingerprint
and compares the actual key bytes. The certificate's embedded issuer key is only
a lookup hint. Domain role/identity, user-certificate type, signature and validity
are checked; the leaf-key deny list is independent of the CA trust list.

## Failure and recovery

Routable Pod reports take precedence over terminal/incomplete reports when
resolving allocation Task references. A changed Task reference refreshes Task/Job
metadata without changing a reusable address; unavailable references preserve
recorded metadata. Pod event mapping uses controller-runtime's old-and-new update
mapping, so a Domain move wakes both Domains. Retained address reservations are
not evicted merely because a new differently named Pod exhausts the pool.

Domain Pod-report selection excludes terminal and deleting reports from current
allocation candidates, but retains their namespace for peer lifetime. Duplicate
ready reports for one local identity fail before route/allocation writes; no cache
ordering is used as replacement authority. Allocation candidates are traversed in
stable namespace/report order. Operational consequences are described in the
[operations guide](https://github.com/RLinf/RLark/blob/main/apps/rlark/docs/admin-guide/operations.md#domain-reconciliation-and-address-changes).

Retained peers without active Pods continue policy reconciliation while preserving
routes; this does not create peers for terminal/pending-only namespaces. The Domain
controller publishes `CredentialPolicyReady` independently of CIDR validation.
Its externally visible semantics are defined in the
[API reference](https://github.com/RLinf/RLark/blob/main/apps/rlark/docs/api/reference.md#domain-credential-policy-condition).
For an owned existing peer, current trust keys, denials and desired routing changes
are committed with its old credential before renewal is attempted. Renewal uses
a second write on the updated resource version; signing/validation failure leaves
the newly published policy intact and returns an error. A publication conflict
stops renewal and retries from current state. Policy-read failures make no writes.
Exclusively typed configuration failures use a paced one-minute retry; joined
transient/write errors retain workqueue backoff. Peer failures do not prevent
stale-peer cleanup, and successful subsequent passes restore the condition.

Malformed trust lists and unavailable/invalid policy fail closed. The Domain
controller requires policy support and a nonempty trusted CA list before peer
writes. Existing and newly issued credentials share the same signature, identity,
validity, private-key agreement and denial validation. An existing denied key is
retained with its denial, not automatically replaced; policy failures preserve
stored peer data for retry. Domain key denials cover current keys only; they do
not terminate established sessions.
Disabled clusters without an existing DomainPeer receive no new peer; existing
peers retain credentials and receive policy updates. The Agent's Domain SSH relay
requires both certificate and private key and rejects missing material before
constructing a dialer, without private-key-only fallback. Absence does not itself
identify disablement; the authoritative disabled list remains on Domain.
Peer maintenance checks inline CA material once per pass and reads policy once
per distinct cluster namespace. Namespace failures are aggregated after other
namespaces are attempted; typed shared Domain configuration errors stop the pass.
Policy responses and failures are not cached across passes. The HTTP failure
contract is in the [API reference](https://github.com/RLinf/RLark/blob/main/apps/rlark/docs/api/reference.md#server-domain-credential-policy).
Public-key distribution does not supply SSH host credentials or enable direct
network routes. Inline private material requires restricted resource access.

## Adding or changing an implementation

Run `go test ./apps/rlark/pkg/auth/cert ./apps/rlark/pkg/server ./apps/rlark/pkg/controllermanager/domain -short`.
Include invalid material, issuer/identity mismatch, key denial and recovery tests.
