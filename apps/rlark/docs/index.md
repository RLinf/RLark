---
hide:
  - toc
---

<div align="center">
  <img src="images/logo-en.png" alt="RLark Logo" width="400" />
</div>

<div align="center" markdown>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&style=flat-square" alt="Go Version" />
  <img src="https://img.shields.io/badge/TypeScript-React-3178C6?logo=typescript&style=flat-square" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Kubernetes-kcp-326CE5?logo=kubernetes&style=flat-square" alt="Kubernetes" />
</div>


<h1 align="center">
  <sub>RLark — Cross-Cluster Embodied Intelligence Cloud-Native Platform</sub>
</h1>

Manage cross-cluster embodied intelligence workloads through a unified cloud-native platform spanning cloud GPU training, cross-cluster collaboration, and edge device deployment across heterogeneous resources such as GPU clusters, robot arms, sensors, and cameras.

RLark exposes a Kubernetes-compatible management API, which can run against the deployed kcp API server or a configured Kubernetes API. Workloads are described as declarative Job and Task resources and executed by data-plane agents. Kubernetes execution and restricted local Docker UniversalPod execution are preview capabilities; Raw execution is planned. See [Core Capabilities](overview/capabilities.md) for the capability and maturity matrix.

## What's NEW!

- [2026/11] 🎉 **RLark v0.1.0 is released** — the first public version of a cloud-native platform that manages embodied intelligence workloads across clusters: cloud GPU training, cross-cluster collaboration, and edge device deployment behind one Kubernetes-compatible API. See the [release notes](https://github.com/RLinf/RLark/releases/tag/v0.1.0) and [CHANGELOG.md](https://github.com/RLinf/RLark/blob/main/CHANGELOG.md).
- [2026/11] 🔥 **Cross-cluster Pod networking** — a TUN device plus gVisor netstack and multiplexed SSH relay connect Pods across clusters without inbound reachability or NAT traversal, so a cloud GPU training Job and an edge robot arm talk to each other directly. Doc: [Networking and Security](admin-guide/network-security.md).
- [2026/11] 🔥 **Declarative Job and Task orchestration** — a Job splits into Tasks and is driven through `Pending → Running → Succeeded/Failed`, Workflows order Jobs as a DAG, and data-plane agents reconcile workloads onto Kubernetes with restart-safe, idempotent apply. Doc: [Core Concepts](concepts.md).
- [2026/11] 🔥 **One-click local evaluation** — deploy a control plane with two kind data planes, schedule a Job across them, and verify cross-cluster connectivity from either the CLI or the web console. Doc: [Quick Start](quickstart.md).
- [2026/09] RLark is now open-source.

## Architecture Overview

This is a simplified view of the main control-plane and data-plane components. See [Technical Architecture](architecture.md) for the detailed design.

<div style="max-width: 85%; margin: 0 auto;">
  <img src="images/architecture.svg" alt="System Architecture" style="width: 100%;">
</div>

## Where to Start

| If you are | Start here |
|------------|------------|
| Evaluating RLark | [Core Capabilities](overview/capabilities.md) for what works today, then [Core Concepts](concepts.md) for the resource model |
| Deploying RLark for the first time | [Quick Start](quickstart.md) for a verified local walkthrough |
| Running jobs on an existing platform | [Platform User Guide](user-guide/index.md) |
| Joining a tenant or managing team members | [Tenant workspaces and accounts](user-guide/tenant-accounts.md) |
| Connecting an organization’s account directory | [Integrating a user system](developer-guide/user-system.md) |
| Operating a production deployment | [Administrator Guide](admin-guide/index.md) and the [Complete Deployment Reference](deployment.md) |
| Changing RLark itself | [Developer Guide](developer-guide/index.md) |
| Looking up an API, CLI flag, or CRD field | [Reference](reference/index.md) |

## Quick Start

Deploy a local control plane and two kind data-plane clusters, then verify cross-cluster Pod networking with either the one-click CLI script or the UI-based flow — see the [Quick Start Guide](quickstart.md) for prerequisites and step-by-step instructions.

## Tech Stack

- **Language**: Go (control plane/agent) + TypeScript (frontend)
- **Management API**: Kubernetes-compatible (deployed kcp API server or a configured Kubernetes API)
- **Networking**: TUN device + gVisor netstack + SSH tunnel
- **Certificates**: X.509 mTLS + SSH certificates
- **Database**: PostgreSQL (Bun ORM)
- **Monitoring**: Prometheus
- **Frontend**: React + Vite + TypeScript
