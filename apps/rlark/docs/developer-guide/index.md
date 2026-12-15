# Developer Guide

This section is for contributors changing RLark itself: the Go control plane and agents, the CRD types and generated clients, the web console, the device runtimes, and the protocols and SDKs between them.

The repository is a monorepo holding the Go control plane and agents under `apps/rlark/`, the embodied-runtime components under `apps/embodied-runtime/`, the web console under `apps/rlark-ui/`, the CRD types and generated clients under `api/`, and the protocols and client SDKs under `proto/` and `sdks/`; the authoritative directory-by-directory description is the ["Code structure" section of the repository `AGENTS.md`](https://github.com/RLinf/RLark/blob/main/AGENTS.md#code-structure).

This section covers design intent, contracts, component boundaries, and the local workflow for changing them. It does not restate implementation mechanics: those are documented in `README.md` files next to the packages they describe, and those package documents are authoritative for how a package currently behaves. Product deployment and cluster onboarding belong in the [Administrator Guide](../admin-guide/index.md); exact schemas, flags, and generated references belong in the [Reference](../reference/index.md). [Technical Architecture](../architecture.md) is a system overview written for every reader, not a contributor-only page.

Developer documentation is API-, CRD-, CLI-, source-, and debugging-first and does not depend on Web UI screenshots. User-facing capabilities must keep UI and API semantics aligned.
