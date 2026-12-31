# Release Notes / Changelog

Published versions, release notes and downloads are listed on [GitHub Releases](https://github.com/RLinf/RLark/releases). The [changelog](https://github.com/RLinf/RLark/blob/main/CHANGELOG.md) records the changes and upgrade instructions for each version.

## Development Compatibility

| Source | Control plane / Agent | Kubernetes data plane | kcp | PostgreSQL | Status |
|--------|-----------------------|-----------------------|-----|------------|--------|
| `main` | Build all RLark components from the same commit | 1.31 (kind development environment) | 0.30 | 15 | Development only; no upgrade guarantee |

Other combinations are unverified. Keep the control plane and all Agents on the same commit; mixed RLark revisions are unsupported.

- [Repository commit history](https://github.com/RLinf/RLark/commits/main/)
