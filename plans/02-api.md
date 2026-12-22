# Error Hub API v1

## 上报

唯一入口 `POST /api/v1/events`。发送单个未压缩的 `application/json` 对象，最多 32 KiB，不带查询参数。协议版本只由 URL 定义。产品版本取异常发生时的快照。

三个必填请求头各传一次。

| 请求头 | 值 |
| --- | --- |
| `Content-Type` | `application/json` |
| `X-Project-ID` | `desktop`、`webclient`、`platform` 或 `mobile` |
| `X-Device-ID` | 独立随机生成的 32 位小写十六进制上报设备标识 |

禁止携带 Cookie、授权头、Referer、API Key 或账号请求头。每项目每分钟每个来源地址最多 60 次，总计最多 600 次。接收入口核验 `ERROR_HUB_ALLOWED_HOSTS`，反向代理透传原 Host，覆盖 `X-Real-IP`。

参考[事件样例](../contracts/v1/client.json)。发送前替换 `eventId` 和时间。字段名区分大小写，拒绝额外字段、重复键和 null。

- `eventId` 是 32 位小写十六进制随机编号，同一事件重试复用。
- `occurredAt` 是 Unix 毫秒。已满 30 天或超过未来 5 分钟的事件被拒绝，允许的未来时间按接收时间记录。
- `app` 只含三段数字版本 `version` 和小写 UUID v4 `buildId`。Desktop 自身无法确认构建时可填 `unknown`。
- `runtime` 包含 host、os、arch、process。内嵌 WebClient 可带宿主版本 hostVersion。
- `error` 包含 severity、module、action、code、type、frames。客户端枚举和路径见[校验代码](../internal/desktoperrors/report.go)。frames 和顶层 breadcrumbs 必填，可传空数组，最多各 20 项。帧只含打包文件的安全相对路径、从 1 开始的行号和列号。客户端禁止自由文本。

## Desktop 接入

Desktop 只向构建时匹配的 HTTPS 地址投递。自身故障及服务启动、退出异常归 `desktop`，内嵌聊天归 `webclient`，内置 Platform 自身的 Go 故障归 `platform`。三者共用一个随机设备 ID，宿主为 desktop，系统为 darwin 或 win32。独立运行的 WebClient 和 Platform 不采集、不投递。

顶层可选 `userId`，仅在有 ID 时可附带 `username`。ID 以字母或数字开头，允许 1 至 128 位 ASCII 字母、数字、下划线、冒号和短横线，排除 `app`。姓名最多 256 字节，排除首尾空白、控制字符和 @。仅使用已有的已确认登录信息，ZenMind 取 sub/name，CuteJ 取 data.staffno/data.name。任务发起会话无法确认时匿名。身份只供排查，不用于认证，禁止发送邮箱、头像和凭据。

成功或重复命中已保留的事件 ID 返回 204。首次入库的身份和发生时间不可通过重试覆盖。400 表示协议错误，403 表示项目或权限不匹配，404 表示项目不可用，413 表示过大，415 表示格式错误。超时、408、429、5xx 使用同一个事件 ID 有限退避，遵循 Retry-After。重试保持原始账号归属。

Desktop 加密队列最多保留 50 条待发事件，24 小时过期。配置失效或目标改变时取消请求并清理旧队列和随机标识。登录、退出、换号均不影响已入队事件。

## Platform 与移动 App

内置 Platform 由 Desktop 代发。移动端直接向 `mobile` 发送，独立生成随机设备 ID，禁止携带任何账号字段。两类事件使用独立构建 UUID，禁止 message 和非空 breadcrumbs。移动端只接受匿名事件。Go 使用 service 进程和自有相对文件名、行号、固定列 1。panic 按故障位置聚合，明确的工程故障按固定分类聚合。移动端使用 mobile 主机与 react-native 进程，帧名为 `mobile/android.hbc` 或 `mobile/ios.hbc`，固定第 1 行，列为 Hermes 偏移加 1。JS 问题按平台和构建拆分，数据库故障按平台和故障码跨构建聚合。只有移动端详情读取映射。定位成功时在原帧上附加 `sourceFile`、`sourceLine` 和 `sourceColumn`，其余项目直接返回上报位置。

## 管理台接口

管理请求发送同源 JSON，受保护的接口需要登录 Cookie。问题和统计请求另传 `X-Project-ID`。写操作仅管理员可用，所有账号均可修改自己的密码并退出。响应直接返回 JSON 或 204。

| 请求 | 参数或行为 |
| --- | --- |
| `POST /admin/auth/login` | `username`、`password` |
| `GET /admin/auth/me`、`POST /admin/auth/logout` | 查询当前登录或退出 |
| `PUT /admin/auth/password` | `old`、`new`，更新后重新登录 |
| `GET /admin/projects` | 返回当前账号可见的项目 |
| `PUT /admin/projects/{id}` | 管理员传 `{"enabled":false}` 暂停接收，传 true 恢复 |
| `GET /admin/users`、`POST /admin/users` | 列出或创建只读账号，创建时传 `username`、`password` 和 `project` 项目 ID |
| `DELETE /admin/users/{username}` | 撤销指定只读账号和会话 |
| `GET /admin/issues` | 支持 module、version、os、host、attribution、accountRef、severity、status、eventId 及 page、pageSize，单页最多 100 项 |
| `GET /admin/issues/{id}` | 详情及最多 20 条样本，支持相同筛选条件，不传分页参数 |
| `PUT /admin/issues/{id}` | `{"status":"resolved"}`，也可设置 open、investigating。修改覆盖该问题的所有版本 |
| `GET /admin/issues/{id}/accounts` | 管理员查看所有匹配事件的受影响账号，支持列表筛选和分页 |
| `POST /admin/report-accounts/search` | 管理员按 `{"search":"关键词"}` 搜索当前项目的用户 ID 或部分姓名，最多 20 项 |
| `GET /admin/issues/{id}/history` | 问题状态历史 |
| `GET /admin/stats/daily` | 全项目最近 180 个 UTC 日内的事件数、致命错误数和其中关联账号的数量 |
| `GET /healthz` | 无需登录，检查服务和目录数据库连接 |

`attribution` 取 `anonymous` 或 `associated`，省略表示全部。列表与每日趋势用 `associated` 统计关联账号事件数，每日趋势另含 `associatedFatal`。`accountRef` 为搜索结果或账号列表返回的 `ref`，仅管理员可用。管理员可查看账号的 userId、username、次数和最后发生时间，事件详情中的 account 保留发生时的姓名。只读成员能查看分类和去重数量，无法读取账号字段。
