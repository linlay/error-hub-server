# Error Hub API v1

## 上报

唯一入口 `POST /api/v1/events`。发送单个未压缩的 `application/json` 对象，最多 32 KiB，不带查询参数。协议版本只由 URL 定义。按产品和环境配置项目，产品版本取异常发生时的快照。

| 请求头 | client | service |
| --- | --- | --- |
| `X-Project-ID` | 与名称和环境二选一，认证客户端必填 | 必填 |
| `X-Project-Name`、`X-Environment` | 仅匿名客户端可同时提供 | 禁止 |
| `X-Device-ID` | 必填，报告专用随机标识 | 禁止 |
| `X-Instance-ID` | 禁止 | 必填，服务实例随机标识 |
| `Authorization` | 匿名时省略，认证时发送专用 Bearer | 必须使用对应项目的服务令牌 |

项目 ID、设备 ID、实例 ID 和 `eventId` 均为 32 位小写十六进制。禁止重复身份头、Cookie、Referer、API Key 和客户端自报账号。代理需保留上报头，覆盖 `X-Real-IP` 并关闭敏感日志。每项目每分钟每来源 60 次、总计 600 次，含错误请求。浏览器跨站上报需由受信宿主或同源代理转发，避免携带页面 Cookie 与 Referer。

请参考自动测试覆盖的[客户端样例](../contracts/v1/client.json)与[后端样例](../contracts/v1/service.json)。发送时替换编号和时间。对象使用精确白名单，拒绝重复键、额外字段和 null。

- `occurredAt` 是 Unix 毫秒。已满 30 天或超过未来 5 分钟的事件被拒绝，允许的未来时间按接收时间记录。
- `app.version` 为客户端三段数字版本。`app.buildId` 为小写 UUID v4 或 `unknown`。客户端必须提供与登记项目相符的 `app.brand`，仅用于分类，不能用于认证。服务端版本和构建编号允许短标识符。
- `runtime.host` 取 desktop、browser、mobile 或服务端的 server。`hostVersion` 可选。`os` 取 darwin、win32、linux、ios、android。`arch` 取 x64、amd64、arm64、unknown。WebClient 使用本项目的 `app.buildId` 与 `process=webclient`，后端使用 `process=service`。
- `error` 包含 severity、module、action、code、type、frames。客户端枚举和路径见[校验代码](../internal/desktoperrors/report.go)。frames 和顶层 breadcrumbs 必填，可传空数组，最多各 20 项。帧只含打包文件的安全相对路径、从 1 开始的行号和列号。客户端禁止自由文本。后端 breadcrumbs 为空，可附加已脱敏、最多 512 字节的 `error.message`。
- 按名称和环境上报时，`requireAuth: true` 返回 400。使用项目 ID 的认证客户端同时在顶层设置 `requireAuth: true`。缺失凭证返回 401。携带凭证时无条件验证。账号只从校验后的凭证取得。匿名事件不携带凭证，`requireAuth` 省略或为 false。

成功或重复命中已保留的事件 ID 返回 204。首次入库的身份和发生时间不可通过重试覆盖。400 表示协议错误，401 表示凭证无效，403 表示项目或权限不匹配，404 表示项目不可用，413 表示过大，415 表示格式错误。超时、408、429、5xx 使用同一个事件 ID 有限退避，遵循 Retry-After。客户端绝不能因错误改用匿名模式。

## Desktop 接入

正式 Desktop 以品牌发布包中的 HTTPS 地址和环境为准，配置生效后自动匿名发送。仅开发版可使用 `http://127.0.0.1:8188/api/v1/events`。按真实来源发送项目名 `zenmind-desktop` 或 `agent-webclient`，后者仅用于内嵌页面。服务启动失败和异常退出归前者。两者携带相同环境名，使用各自版本和构建编号定位源码。

入口按部署的 `ERROR_HUB_ALLOWED_HOSTS` 核验 Host。不接受两种选择方式混用、缺项或重复。按品牌、名称与环境匹配已有启用的 client，目录异常返回 503。停用后保留项目。重建数据库时客户端无法识别同名同环境的新项目，不能将该组合用于另一业务。

Desktop 加密队列最多保留 50 条待发事件，24 小时过期。配置失效或目标改变时取消请求并清理旧队列和随机标识。登录和退出不影响匿名投递。

## Platform 与移动 App

按品牌和环境创建 client 项目 `agent-platform`、`zenmind-react-app`。Desktop 代发内置 Platform 事件，移动端独立发送。原有项目 ID 入口保留。项目类型和名称决定字段校验，不信任请求体自报的来源。

两类事件使用独立构建 UUID，禁止 message、账号和非空 breadcrumbs。Go 使用 service 进程和自有相对文件名、行号、固定列 1。panic 按故障位置聚合，明确的工程故障按固定分类聚合。移动端使用 mobile 主机与 react-native 进程，帧名为 `mobile/android.hbc` 或 `mobile/ios.hbc`，固定第 1 行，列为 Hermes 偏移加 1。JS 问题按平台和构建拆分，数据库故障按平台和故障码跨构建聚合。映射只在管理详情请求时读取。

## 使用项目 ID 的认证客户端

Error Hub 用部署指定的 RSA 公钥验证 RS256 JWT，要求 `typ=at+jwt`、`iss`、`aud`、非空 `sub`、`iat`、`exp`、`project_id` 和 `errors:write` 权限，签发到到期最多 15 分钟。可选 `name` 用于展示。仅允许一个受众和 `errors:write` 一个权限。JWT 校验在本地完成，若需即时撤销还需签发方提供在线状态验证。服务端项目令牌只保存在可信后端，禁止打包进本地 Platform 或 Desktop。

## 管理台接口

管理请求发送同源 JSON，受保护的接口需要登录 Cookie。问题和统计请求另传 `X-Project-ID`。写操作仅管理员可用，所有账号均可修改自己的密码并退出。响应直接返回 JSON 或 204。

| 请求 | 参数或行为 |
| --- | --- |
| `POST /admin/auth/login` | `username`、`password` |
| `GET /admin/auth/me`、`POST /admin/auth/logout` | 查询当前登录或退出 |
| `PUT /admin/auth/password` | `old`、`new`，更新后重新登录 |
| `GET /admin/projects` | 返回当前账号可见的项目 |
| `POST /admin/projects` | `{"name":"worker","environment":"staging","kind":"service"}`，类型为 `service` 或 `client`。后者必填 `brand`，服务项目品牌留空。返回 `project` 和 `token` |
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
