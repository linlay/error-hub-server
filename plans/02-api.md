# Error Hub API v1

## 上报

唯一入口 `POST /api/v1/events`。发送单个未压缩的 `application/json` 对象，最多 32 KiB，不带查询参数。协议版本只由 URL 定义。按产品和环境配置项目，产品版本取异常发生时的快照。

| 请求头 | client | service |
| --- | --- | --- |
| `X-Project-ID` | 必填 | 必填 |
| `X-Device-ID` | 必填，报告专用随机标识 | 禁止 |
| `X-Instance-ID` | 禁止 | 必填，服务实例随机标识 |
| `Authorization` | 匿名时省略，认证时发送专用 Bearer | 必须使用对应项目的服务令牌 |

以上标识和 `eventId` 均为 32 位小写十六进制。禁止重复身份头、Cookie、Referer、API Key 和客户端自报账号。代理需保留上报头，覆盖 `X-Real-IP` 并关闭敏感日志。每项目每分钟每来源 60 次、总计 600 次，含错误请求。浏览器跨站上报需由受信宿主或同源代理转发，避免携带页面 Cookie 与 Referer。

请参考自动测试覆盖的[客户端样例](../contracts/v1/client.json)与[后端样例](../contracts/v1/service.json)。发送时替换编号和时间。对象使用精确白名单，拒绝重复键、额外字段和 null。

- `occurredAt` 是 Unix 毫秒。已满 30 天或超过未来 5 分钟的事件被拒绝，允许的未来时间按接收时间记录。
- `app.version` 为客户端三段数字版本。`app.buildId` 为小写 UUID v4 或 `unknown`。客户端可指定 `app.brand` 为 `zenmind`（默认）或 `cutej`。服务端版本和构建编号允许短标识符。
- `runtime.host` 取 desktop、browser、mobile 或服务端的 server。`hostVersion` 可选。`os` 取 darwin、win32、linux、ios、android。`arch` 取 x64、amd64、arm64、unknown。WebClient 使用本项目的 `app.buildId` 与 `process=webclient`，后端使用 `process=service`。
- `error` 包含 severity、module、action、code、type、frames。客户端枚举和路径见[校验代码](../error-hub-server/internal/desktoperrors/report.go)。frames 和顶层 breadcrumbs 必填，可传空数组，最多各 20 项。帧只含打包文件的安全相对路径、从 1 开始的行号和列号。客户端禁止自由文本。后端 breadcrumbs 为空，可附加已脱敏、最多 512 字节的 `error.message`。
- 认证客户端同时在顶层设置 `requireAuth: true`。缺失凭证返回 401。携带凭证时无条件验证。账号只从校验后的凭证取得。匿名事件不携带凭证，`requireAuth` 省略或为 false。

成功或重复命中已保留的事件 ID 返回 204。首次入库的身份和发生时间不可通过重试覆盖。400 表示协议错误，401 表示凭证无效，403 表示项目或权限不匹配，404 表示项目不可用，413 表示过大，415 表示格式错误。超时、408、429、5xx 使用同一个事件 ID 有限退避，遵循 Retry-After。客户端绝不能因错误改用匿名模式。

## Desktop 接入

在 Desktop 配置目录 `config/desktop/error-hub.json` 提供部署参数，重启后在设置的关于页主动选择。示例使用保留域名和虚拟项目 ID。

```json
{
  "endpoint": "https://errors.example.test/api/v1/events",
  "projectId": "11111111111111111111111111111111",
  "audience": "error-hub"
}
```

`audience` 省略时只开放匿名模式。该配置独立于 Transit 设备登记和反馈。未配置目标时不采集。开启关联账号需已验证的原生 OIDC 会话和支持 OAuth Token Exchange 的同源 token 端点。Desktop 请求 `audience`、`scope=errors:write` 和 `project_id`，身份服务必须自行校验项目授权，返回与当前用户及签发者一致的专用 Bearer。不得发送普通业务 Token、ID Token、Refresh Token 或安装私钥给 Error Hub。

Error Hub 用部署指定的 RSA 公钥验证 RS256 JWT，要求 `typ=at+jwt`、`iss`、`aud`、非空 `sub`、`iat`、`exp`、`project_id` 和 `errors:write` 权限，签发到到期最多 15 分钟。可选 `name` 用于展示。仅允许一个受众和 `errors:write` 一个权限。JWT 校验在本地完成，若需即时撤销还需签发方提供在线状态验证。服务端项目令牌只保存在可信后端，禁止打包进本地 Platform 或 Desktop。

Desktop 保留脱敏队列最多 7 天、200 条、2 MiB。401 时重新换票一次，仍失败则暂停等待新的有效会话。退出或切换账号清空关联队列，关闭或改变授权清除旧标识和队列。构建时可设置 `ERROR_HUB_BUILD_ID` 与[私有源码映射归档](../error-hub-server/internal/errormaps/README.md)对齐。

## 管理台接口

管理请求发送同源 JSON，受保护的接口需要登录 Cookie。问题和统计请求另传 `X-Project-ID`。写操作仅管理员可用，所有账号均可修改自己的密码并退出。响应直接返回 JSON 或 204。

| 请求 | 参数或行为 |
| --- | --- |
| `POST /admin/auth/login` | `username`、`password` |
| `GET /admin/auth/me`、`POST /admin/auth/logout` | 查询当前登录或退出 |
| `PUT /admin/auth/password` | `old`、`new`，更新后重新登录 |
| `GET /admin/projects` | 返回当前账号可见的项目 |
| `POST /admin/projects` | `{"name":"worker","environment":"staging","kind":"service"}`，类型为 `service` 或 `client`。返回 `project` 和 `token` |
| `PUT /admin/projects/{id}` | `enabled` 控制接收，`rotate: true` 轮换服务令牌。仅创建和轮换服务令牌时返回明文 |
| `GET /admin/users`、`POST /admin/users` | 列出或创建只读账号，创建时传 `username`、`password` 和 `project` 项目 ID |
| `DELETE /admin/users/{username}` | 撤销指定只读账号和会话 |
| `GET /admin/issues` | 支持 brand、module、version、os、host、authMode、accountRef、severity、status、eventId 及 page、pageSize，单页最多 100 项 |
| `GET /admin/issues/{id}` | 详情及最多 20 条样本，支持相同筛选条件，不传分页参数 |
| `PUT /admin/issues/{id}` | `{"status":"resolved"}`，也可设置 open、investigating。修改覆盖该问题的所有版本 |
| `GET /admin/issues/{id}/accounts` | 管理员查看所有匹配事件的受影响账号，支持列表筛选和分页 |
| `POST /admin/report-accounts/search` | 管理员按 `{"search":"关键词"}` 搜索当前项目账号名称或主体，最多 20 项 |
| `GET /admin/issues/{id}/history` | 问题状态历史 |
| `GET /admin/stats/daily` | 全项目最近 180 个 UTC 日内的事件数、致命错误数和对应的认证子集 |
| `GET /healthz` | 无需登录，检查服务和目录数据库连接 |

`authMode` 取 `anonymous` 或 `authenticated`，省略表示全部。`accountRef` 为搜索结果或账号列表返回的 `ref`，仅管理员可用。两个筛选项只用于客户端项目。只读成员能查看分类和去重数量，无法读取账号字段。
