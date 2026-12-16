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

RLark exposes a Kubernetes-compatible management API, which can run against the deployed kcp API server or a configured Kubernetes API. Workloads are described as declarative Job and Task resources and executed by data-plane agents. The Kubernetes workload runtime is implemented at preview maturity; Docker and Raw runtimes are planned. See [Core Capabilities](overview/capabilities.md) for the full capability and maturity matrix.

## What's NEW!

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
