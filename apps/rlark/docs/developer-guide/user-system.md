# Integrating a user system

Gateway uses the tenant store for local accounts when the application database is configured. A standalone Gateway without that database uses the built-in Secret accounts. See [Gateway configuration](../reference/configuration.md) for deployment options and [Using your tenant and account](../user-guide/tenant-accounts.md) for console steps.

## Connect a directory in a custom Gateway build

1. Implement [`access.UserSystemProvider`](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/access/user_provider.go). Use `ResolveIdentity` for authentication, `GetUser` for the current account by stable ID and `ListUsers` for directory records. For an existing `access.UserProvider` with `Authenticate`, `Get` and `List`, pass the result of `access.NewUserSystemProvider(provider)`.
2. Map each account to a stable subject ID shared by memberships and resource creator metadata. If your directory supports duplicate names across tenants, implement the [tenant-aware authentication method](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/access/user_system_provider.go) to resolve the name within the requested workspace. Verify the tenant and subject together.
3. During [Gateway startup](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/gateway.go), pass the implementation through `httpapi.Dependencies.Users` and set `UsersAuthoritative: true` in `InitializeResources`. This option requires a provider and selects it for sign-in and every protected request. With the default value of false, a configured tenant store uses its built-in provider. The stock CLI has no external directory selector.
4. Provision memberships and tenant roles under the same subject IDs in the tenant store. An external identity needs no local user row to pass authentication. With a tenant store, directory `TenantIDs` grant no tenant access. Without one, `TenantIDs` determine ordinary users' resource scope.
5. Decide who manages account creation, renames and passwords. The base interface covers authentication and directory reads. Built-in account operations depend on local storage. Browser SSO and directory synchronization require separate integrations.

Use `access.CapabilitiesOf` on either a direct or adapted provider. Tenant login
(`TenantPasswordAuthenticator`), user administration (`LocalUserAdministrator`) and password changes
(`LocalPasswordChanger`) are independent. When a provider lacks tenant login support, Gateway
passes the complete login name to the directory even with a tenant store. For an ordinary email login
in Tenant MVP, the subject must have exactly one active membership in a visible tenant.
Implement tenant login to select among multiple workspaces. A local directory returns
`User.UsernameChangedAt` so the signed-in profile retains the seven-day rename cooldown.

## Verify identity and tenant scope

Sign in with a directory-only account and request `GET /api/v1/users/me`. Reuse the token after account disablement, a platform role change, a directory outage and recovery. Check the [identity and tenancy contract](tenancy.md) for expected responses. Use the same member name in two tenants with distinct subject IDs. Verify that renaming a member preserves access to their own Jobs and removing membership revokes access to that tenant.
