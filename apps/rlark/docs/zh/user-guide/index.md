# 平台使用指南

## 租户与用户

| 你的角色 | 常用操作 | 手册 |
| --- | --- | --- |
| 租户成员 | 首次登录、切换工作区、修改用户名和密码、查看自己的角色 | [租户工作区与账号](tenant-accounts.md) |
| 租户管理员 | 创建用户、授予或解除管理员权限 | [账号与访问控制](tenant-accounts.md) |
| 平台管理员 | 开通租户、创建首位管理员、分配和回收节点 | [租户生命周期运维](../admin-guide/tenant-operations.md) |

## 使用工作区

登录后，可在[控制台](console.md)查看当前租户，查找[可用节点](clusters-nodes.md)，再[提交和管理任务](jobs.md)。复制任务前，请核对[挂载的存储](storage.md)和[个人 SSH 公钥](ssh-keys.md)。

平台使用指南假设管理员已部署控制面并纳管至少一个数据面集群。部署和运维步骤见[管理员指南](../admin-guide/index.md)。接口路径与字段见[参考手册](../reference/index.md)，请求示例见 [API 示例](../api/examples.md)。
