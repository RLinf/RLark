# 接入用户系统

配置应用库后，Gateway 使用租户存储中的本地账号。未配置应用库的独立 Gateway 使用 Secret 中的内置账号。部署选项见 [Gateway 配置](../reference/configuration.md)，控制台操作见[使用租户工作区和个人账号](../user-guide/tenant-accounts.md)。

## 在自定义 Gateway 构建中接入目录

1. 实现 [`access.UserSystemProvider`](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/access/user_provider.go)。用 `ResolveIdentity` 校验凭据，`GetUser` 按稳定 ID 查询当前账号，`ListUsers` 返回目录记录。已有的 `access.UserProvider`（`Authenticate`、`Get`、`List`）需先调用 `access.NewUserSystemProvider(provider)` 适配。
2. 将账号映射到稳定主体 ID，成员关系与资源创建者使用同一 ID。如果目录支持跨租户同名，请实现[按租户认证的方法](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/access/user_system_provider.go)，在指定工作区内解析成员名，同时核对租户与主体。
3. 在 [Gateway 启动装配](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/gateway.go)阶段调用 `InitializeResources`，将实现传给 `httpapi.Dependencies.Users` 并设置 `UsersAuthoritative: true`。启用此选项必须提供目录，登录与每次受保护请求都会使用它。选项默认为 false，已配置的租户存储此时使用内置账号提供者。标准 CLI 没有外部目录选择开关。
4. 在租户存储中按同一主体 ID 配置成员关系和租户角色。外部账号无需对应的本地用户记录即可通过身份校验。配置租户存储后，目录的 `TenantIDs` 不授予租户权限。未配置租户存储时，普通用户的资源范围由 `TenantIDs` 决定。
5. 明确账号创建、改名和密码修改的归属。基础接口只覆盖身份认证和目录读取。内置账号操作依赖本地存储，浏览器 SSO 和目录同步需单独集成。

通过 `access.CapabilitiesOf` 查询直接接入或经适配的提供方能力。租户登录（`TenantPasswordAuthenticator`）、账号管理（`LocalUserAdministrator`）和修改密码（`LocalPasswordChanger`）相互独立。提供方没有租户登录能力时，即使配置了租户存储，Gateway 也将完整登录名传给目录。租户 MVP 下，使用邮箱登录的普通账号须在可见租户中恰好拥有一个有效成员身份。需要选择多个工作区时，请实现租户登录能力。本地目录通过 `User.UsernameChangedAt` 返回改名时间，供个人资料显示七天改名冷却期。

## 验证身份与租户范围

使用仅存在于目录中的账号登录并访问 `GET /api/v1/users/me`。复用同一令牌检查停用、平台角色变化、目录故障和恢复，核对[身份与租户契约](tenancy.md)中的应答。另用两个租户的同名成员验证稳定 ID 不同，改名后仍能管理本人创建的任务，移除成员关系后相应租户的访问权失效。
