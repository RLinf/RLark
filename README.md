<div align="center">
  <img src="apps/rlark/docs/images/logo-en.png" alt="RLark Logo" width="400" />
</div>

<div align="center">
  <a href="README.md"><img src="https://img.shields.io/badge/lang-English-blue.svg" /></a>
  <a href="README.zh-CN.md"><img src="https://img.shields.io/badge/语言-简体中文-red.svg" /></a>
  <a href="https://rlark.readthedocs.io/en/latest/"><img src="https://img.shields.io/badge/Documentation-Read%20the%20Docs-8A2BE2?logo=readthedocs&logoColor=white" alt="Documentation" /></a>
  <a href="https://rlark.readthedocs.io/zh-cn/latest/"><img src="https://img.shields.io/badge/中文文档-Read%20the%20Docs-red?logo=readthedocs&logoColor=white" alt="中文文档" /></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&style=flat-square" alt="Go Version" />
  <img src="https://img.shields.io/badge/TypeScript-React-3178C6?logo=typescript&style=flat-square" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Kubernetes-kcp-326CE5?logo=kubernetes&style=flat-square" alt="Kubernetes" />
  <br />
  <a href="https://github.com/RLinf/misc/blob/main/pic/wechat.jpg?raw=true"><img src="https://img.shields.io/badge/WeChat%20Group-green?logo=wechat" alt="WeChat Group" /></a>
  <a href="https://github.com/RLinf/misc/blob/main/pic/slack.jpg?raw=true"><img src="https://badgen.net/badge/icon/Slack%20Channel?icon=slack&amp;label&amp;color=4A154B&amp;labelColor=4A154B" alt="Slack Channel" /></a>
  <a href="https://github.com/RLinf/misc/blob/main/pic/discord.jpg?raw=true"><img src="https://img.shields.io/badge/Discord%20Community-5865F2?logo=discord&amp;logoColor=white" alt="Discord Community" /></a>
</div>

<h1 align="center">
  <sub>RLark — Cross-Cluster Embodied Intelligence Cloud-Native Platform</sub>
</h1>

Manage cross-cluster embodied intelligence workloads through a unified cloud-native platform spanning cloud GPU training, cross-cluster collaboration, and edge device deployment across heterogeneous resources such as GPU clusters, robot arms, sensors, and cameras.

> **Explore the complete documentation on [Read the Docs](https://rlark.readthedocs.io/en/latest/)** — start with the [Quick Start](https://rlark.readthedocs.io/en/latest/quickstart/), then continue with the [platform user guide](https://rlark.readthedocs.io/en/latest/user-guide/) or [administrator guide](https://rlark.readthedocs.io/en/latest/admin-guide/).

## What's NEW!

- [2026/11] 🎉 **RLark v0.1.0 is released** — the first public version of a cloud-native platform that manages embodied intelligence workloads across clusters: cloud GPU training, cross-cluster collaboration, and edge device deployment behind one Kubernetes-compatible API. See the [release notes](https://github.com/RLinf/RLark/releases/tag/v0.1.0) and [CHANGELOG.md](CHANGELOG.md).
- [2026/11] 🔥 **Cross-cluster Pod networking** — a TUN device plus gVisor netstack and multiplexed SSH relay connect Pods across clusters without inbound reachability or NAT traversal, so a cloud GPU training Job and an edge robot arm talk to each other directly. Doc: [Networking and Security](https://rlark.readthedocs.io/en/latest/admin-guide/network-security/).
- [2026/11] 🔥 **Declarative Job and Task orchestration** — a Job splits into Tasks and is driven through `Pending → Running → Succeeded/Failed`, Workflows order Jobs as a DAG, and data-plane agents reconcile workloads onto Kubernetes with restart-safe, idempotent apply. Doc: [Core Concepts](https://rlark.readthedocs.io/en/latest/concepts/).
- [2026/11] 🔥 **One-click local evaluation** — deploy a control plane with two kind data planes, schedule a Job across them, and verify cross-cluster connectivity from either the CLI or the web console. Doc: [Quick Start](https://rlark.readthedocs.io/en/latest/quickstart/).
- [2026/09] RLark is now open-source.

## Key Capabilities

- **Embodied AI Workload Orchestration**: From cloud GPU training (RL/LLM) to edge deployment (robot arm, sensor, camera), unified declarative Job/Task abstraction across the full pipeline
- **Multi-Runtime Data Plane** — Kubernetes supports cloud GPU training and edge device workloads. Docker offers an opt-in preview for single-host UniversalPod groups. Raw execution is planned. See the [capability matrix](apps/rlark/docs/overview/capabilities.md).
- **Cross-Cluster Resource Abstraction**: Unify multi-site GPU clusters and edge devices via Domain (virtual network domain) and Node (compute node) CRDs, with the control plane running on kcp
- **Declarative Training Jobs**: Job/Task abstraction with declarative distributed training and Ray cluster definition
- **Cross-Cluster Pod Networking**: Virtual network based on TUN devices + gVisor netstack + SSH tunnels, enabling Pod-to-Pod communication without NAT traversal — cloud GPUs and edge robots communicate directly
- **Certificate System**: Dual-layer X.509 + SSH certificates for Agent access, Domain-scoped cross-cluster forwarding authentication, and user SSH authentication
- **Observability**: Prometheus metrics, real-time Pod log streaming, and web management UI

## Roadmap

See the [RLark Roadmap](ROADMAP.md) for planned runtime, account management, and custom workload resource improvements.

## Architecture Overview

![System Architecture](apps/rlark/docs/images/architecture.png)

## Quick Start

Follow the [Quick Start Guide on Read the Docs](https://rlark.readthedocs.io/en/latest/quickstart/) to choose one of the verified flows:

- **One-click CLI**: deploy the control plane and two kind data-plane clusters, then verify cross-cluster Pod networking.
- **UI-based flow**: create clusters and a Domain in the web console, deploy two kind data planes, schedule a Job across them, and verify connectivity.

## Documentation

The complete, searchable, and versioned documentation is published on **[Read the Docs](https://rlark.readthedocs.io/en/latest/)**. Use these rendered guides as the primary entry points:

| Guide | Description |
|-------|-------------|
| [Quick Start](https://rlark.readthedocs.io/en/latest/quickstart/) | Verified one-click and UI-based local deployment flows |
| [Core Concepts](https://rlark.readthedocs.io/en/latest/concepts/) | Domain, Job, Task, and other concepts |
| [Platform User Guide](https://rlark.readthedocs.io/en/latest/user-guide/) | Web console, clusters, jobs, storage, and SSH keys |
| [Administrator Guide](https://rlark.readthedocs.io/en/latest/admin-guide/) | Control plane, data plane, networking, security, and operations |
| [Developer Guide](https://rlark.readthedocs.io/en/latest/developer-guide/) | Local development, project layout, debugging, and extensions |
| [API Reference](https://rlark.readthedocs.io/en/latest/api/reference/) | Gateway REST API routes and behavior |
| [Architecture](https://rlark.readthedocs.io/en/latest/architecture/) | Components, interactions, and data flows |

Repository-specific references remain available alongside the code:

| Reference | Description |
|-----------|-------------|
| [Embodied Runtime](apps/embodied-runtime/README.md) | Robot (ROS) and camera hardware management on edge nodes |
| [Web UI](apps/rlark-ui/README.md) | Frontend management console |
| [Gateway](apps/rlark-gateway/README.md) | Independent REST API application |
| [Administration](apps/rlarkadm/README.md) | Independent deployment and upgrade tools |
| [Python SDK](sdks/embodied-runtime-python/README.md) | Python client for robot/camera gRPC services |
| [Go SDK](sdks/embodied-runtime-go/README.md) | Go client for embodied-runtime gRPC stubs |
| [Proto Definitions](proto/embodied-runtime/README.md) | gRPC service definitions for embodied-runtime |

> Prefer Chinese? Visit the **[中文 Read the Docs 站点](https://rlark.readthedocs.io/zh-cn/latest/)**.

## Tech Stack

- **Language**: Go (control plane/agent) + TypeScript (frontend)
- **Orchestration**: Kubernetes (kcp + kind)
- **Networking**: TUN device + gVisor netstack + SSH tunnel
- **Certificates**: X.509 mTLS + SSH certificates
- **Database**: PostgreSQL (Bun ORM)
- **Monitoring**: Prometheus
- **Frontend**: React + Vite + TypeScript

## Project Status and Community Participation

RLark is evolving quickly. The core team is strengthening the architecture, expanding core capabilities, and improving stability. As we refine module boundaries, runtime abstractions, and interfaces, upcoming releases may include substantial refactoring and breaking changes.

We welcome your participation at this early stage. Here are three ways you can help shape RLark.

- Try RLark and share how you use it, what works well, and where you run into difficulties.
- [Open an issue](https://github.com/RLinf/RLark/issues) to report a bug, request a feature, or suggest an improvement.
- Join technical discussions about the architecture and the direction of the project.

**Planning a substantial feature or architectural change?** Please open an issue to discuss your approach with the core team before investing significant development time. We can flag overlapping work and upcoming design changes early, so you can avoid unnecessary rework.

The core team leads development during this phase. As the codebase changes, we may need to be selective about which external pull requests we review and merge. We cannot guarantee a prompt response or review, especially when a proposal touches an area undergoing redesign.

As the architecture stabilizes, we plan to expand community collaboration in three ways.

- **Open technical proposals (RFCs)** will give community members a way to participate in discussions and decisions about major features and architecture.
- **A more transparent [roadmap](ROADMAP.md)** will make project priorities and development progress easier to follow.
- **Clearer contribution and review processes** will help contributors find suitable tasks, understand the guidelines, and know what to expect during review.

Our goal is for RLark to grow into a community-driven open-source project. Thank you for your interest, understanding, and support. We look forward to building infrastructure for embodied intelligence together with developers, researchers, and industry partners.

## Contributing

See the [contribution guide](CONTRIBUTING.md) for development and review steps and the [code of conduct](CODE_OF_CONDUCT.md) for community standards.

## License

RLark is licensed under the [Apache License 2.0](LICENSE).
