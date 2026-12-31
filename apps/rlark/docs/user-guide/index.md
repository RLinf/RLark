# Platform User Guide

## Tenants and users

| Your role | Common tasks | Guide |
| --- | --- | --- |
| Tenant member | Sign in, switch workspaces, change your username or password, and check your role | [Tenant workspaces and accounts](tenant-accounts.md) |
| Tenant administrator | Create users and grant or remove administrator access | [Account and access management](tenant-accounts.md#manage-access-within-a-tenant) |
| Platform operator | Provision a tenant and its first administrator, allocate nodes and reclaim them | [Tenant lifecycle operations](../admin-guide/tenant-operations.md) |

## Use your workspace

After signing in, check your tenant in the [console](console.md), find [available nodes](clusters-nodes.md), then [submit and manage Jobs](jobs.md). Before cloning a Job, check its [storage mounts](storage.md) and your [personal SSH keys](ssh-keys.md).

These guides assume an administrator has deployed the control plane and onboarded at least one data-plane cluster. See the [Administrator Guide](../admin-guide/index.md) for deployment and operations, the [Reference](../reference/index.md) for API paths and fields, and [API Examples](../api/examples.md) for sample requests.
