# ZenMind Telemetry API v1

所有 `/api/v1/` 请求使用原始 Host 匹配接收白名单。外部接入请配置 `TELEMETRY_ALLOWED_HOSTS` 并透传原 Host，未授权的域名返回 `403`。

## 异常上报

异常入口 `POST /api/v1/events`。发送单个未压缩的 `application/json` 对象，最多 32 KiB，不带查询参数。协议版本只由 URL 定义。开发和生产分别部署 ZenMind Telemetry，版本取异常发生时的组件版本。

| 请求头 | client | service |
| --- | --- | --- |
| `X-Project-ID` | 必填 | 必填 |
| `X-Device-ID` | 必填，报告专用随机标识 | 禁止 |
| `X-Instance-ID` | 禁止 | 必填，服务实例随机标识 |
| `Authorization` | 匿名时省略，认证时发送专用 Bearer | 必须使用对应项目的服务令牌 |

默认客户端项目的 `X-Project-ID` 固定为 `desktop`、`webclient`、`platform` 或 `mobile`。自定义项目沿用管理台分配的 ID。设备标识、实例标识和 `eventId` 均为 32 位小写十六进制。禁止重复身份头、Cookie、Referer、API Key 和客户端自报账号。代理需保留上报头，覆盖 `X-Real-IP` 并关闭敏感日志。每项目每分钟每来源 60 次、总计 600 次，含错误请求。浏览器跨站上报需由受信宿主或同源代理转发，避免携带页面 Cookie 与 Referer。

请参考自动测试覆盖的[客户端样例](../contracts/v1/client.json)与[后端样例](../contracts/v1/service.json)。发送时替换编号和时间。对象使用精确白名单，拒绝重复键、额外字段和 null。

- `occurredAt` 是 Unix 毫秒。已满 30 天或超过未来 5 分钟的事件被拒绝，允许的未来时间按接收时间记录。
- 默认客户端发送 `eventId`、`occurredAt`、`version`、`os`、`arch` 和 `error`。版本为三段数字，可带与画像相同的预发布后缀。系统取 darwin、win32、linux、ios、android，架构取 x64、amd64、arm64、unknown。
- `error` 包含 severity、module、action、code、type、frames。客户端枚举和路径见[校验代码](../internal/modules/errors/desktoperrors/report.go)。frames 是最多 20 项的数组，每帧只含打包文件的相对路径、从 1 开始的行号和列号。客户端禁止自由文本。内嵌 WebClient 使用 `agent-webclient` 模块和 WebClient 脚本路径，内置 Platform 使用 `agent-platform` 模块和空帧数组。
- 独立服务和原有自定义项目沿用 `app`、`runtime`、`breadcrumbs` 结构。后端 `runtime.host` 为 server，`process` 为 service，`breadcrumbs` 为空，可附加已脱敏、最多 512 字节的 `error.message`。
- 认证客户端同时在顶层设置 `requireAuth: true`。缺失凭证返回 401。携带凭证时无条件验证。账号只从校验后的凭证取得。匿名事件不携带凭证，`requireAuth` 省略或为 false。

成功或重复命中已保留的事件 ID 返回 204。首次入库的身份和发生时间不可通过重试覆盖。400 表示协议错误，401 表示凭证无效，403 表示项目或权限不匹配，404 表示项目不可用，413 表示过大，415 表示格式错误。超时、408、429、5xx 使用同一个事件 ID 有限退避，遵循 Retry-After。客户端绝不能因错误改用匿名模式。

两种异常报文均可在顶层加 `deploymentMode`，取值与系统约束同画像。服务项目只允许显式声明 `standalone_linux`。字段保存在原明细 JSON 中，不参与问题归组。历史事件未声明形态时，仍能在未限制形态的查询中找到。

## Desktop 接入

环境包的 `desktop-init.json` 中使用 `report`。正式构建校验预置的接收地址。以下示例中的域名仅作占位。

```json
{
  "report": {
    "baseUrl": "https://transit.example.test/api/report/",
    "errorEndpoint": "https://errors.example.test/api/v1/events",
    "types": ["device", "feedback", "error"]
  }
}
```

默认不包含 `error`。启用后，用户还须在关于页主动开启。设备登记和反馈使用 `baseUrl`，三个来源共用 `errorEndpoint` 和同一个上报专用随机设备标识。主进程将自身捕获的异常及服务启停失败归入 `desktop`，将预加载桥交接的异常归入 `webclient`，将内置 Platform 的文件交接异常归入 `platform`。只有 Desktop 自身的报告允许关联账号。上报不携带源码、Go 文件路径、构建编号或原始错误文本。

可选的 `report.errorAudience` 省略时只提供匿名模式。开启关联账号需已验证的原生 OIDC 会话和支持 OAuth Token Exchange 的同源 token 端点。Desktop 请求 `audience`、`scope=errors:write` 和 `project_id`，身份服务必须自行校验项目授权，返回与当前用户及签发者一致的专用 Bearer。不得发送普通业务 Token、ID Token、Refresh Token 或安装私钥给 ZenMind Telemetry。

ZenMind Telemetry 用部署指定的 RSA 公钥验证 RS256 JWT，要求 `typ=at+jwt`、`iss`、`aud`、非空 `sub`、`iat`、`exp`、`project_id` 和 `errors:write` 权限，签发到到期最多 15 分钟。可选 `name` 用于展示。仅允许一个受众和 `errors:write` 一个权限。JWT 校验在本地完成，若需即时撤销还需签发方提供在线状态验证。服务端项目令牌只保存在可信后端，禁止打包进本地 Platform 或 Desktop。

Desktop 的加密队列最多保留 24 小时、50 条。401 时重新换票一次，仍失败则暂停等待新的有效会话。退出、切换账号或改为匿名时清空关联事件。关闭上报或更换目标清除旧标识和队列。设备 ID 随本次授权生成，三类事件即使身份模式不同也能按该标识的摘要关联。

## 环境画像

`POST /api/v1/profile`，示例见 [profile.json](../contracts/v1/profile.json)。单个未压缩 JSON 对象，最大 4 KiB。环境与反馈均要求 `Content-Type: application/json` 和单个 `X-Project-ID`，禁止 Cookie、Referer、自报账号头、未知字段、重复键、null 和查询参数。项目暂停后停止接收。每分钟画像最多 600 次/项目、60 次/来源，反馈单独限流至 60 次/项目、10 次/来源。

- 客户端用上报专用的随机 `X-Device-ID`，不要携带凭证。受控服务使用项目令牌和 `X-Instance-ID`，仅限 `standalone_linux`。两种随机标识均为 32 位小写十六进制，主库只存按项目计算的摘要。
- `deploymentMode` 允许 `desktop_bundled`、`standalone_linux`、`browser`、`mobile`，`channel` 允许 `stable`、`beta`、`canary`、`internal`。版本为三段数字，可附加如 `-beta.1` 的预发布后缀。可选 `components` 只接受四个内置项目名。
- `os` 允许 darwin、win32、linux、ios、android。`osVersion` 为一至四段数字，Linux 也允许如 `ubuntu-24.04` 的规范标识。`arch` 允许 arm64、x64、amd64。
- 可选 `toolchains` 按[工具白名单](../internal/modules/profile/profile.go)发送一至四段数字版本。未安装、超时、未探测或无法规范化时省略对应字段，不接受 `none`、命令输出、路径和环境变量。浏览器及移动端不附带工具。检出率的分母是所选范围内上报过画像的安装实例数。
- 客户端应在取得授权后异步探测并缓存 24 小时。服务端从首次接收起按 24 小时窗口去重，版本、组件版本或工具变化仅额外刷新一次。接收成功或已去重均返回 `204`。超过存储容量或限流返回 `429`，遵循 Retry-After。

## 意见反馈

`POST /api/v1/feedback` 仅限客户端项目，请求体最多 16 KiB。匿名提交时只需上述公共请求头，禁止携带设备或实例标识。最小示例为

```json
{"feedbackId":"00000000000000000000000000000010","category":"feature","content":"希望支持快捷切换项目。"}
```

- 每次主动提交生成新的 32 位小写十六进制 `feedbackId`。相同项目同编号同内容重试返回原 `201` 和 `{"feedbackId":"…"}`，内容或账号不一致返回 `409`。
- `category` 取 bug、feature、experience、performance 或 other。正文最多 4096 个 UTF-8 字节，联系方式可选且最多 128 字符。经用户确认后可带 [context 快照](../contracts/v1/feedback.json)，其中 `eventIds` 最多 5 个互异的本项目事件编号。仅支持在管理台按编号跳转。事件过期后可能无匹配结果。
- 如需关联账号，使用对应项目的 `feedback:write` 专票及 `requireAuth: true`，验签要求与异常上报一致。异常专票和业务凭证不可复用。服务端不从联系方式推断身份。
- Desktop 当前的 Transit Hub 登记与反馈报文、凭证和成功状态码不同。需在客户端单独适配并验证新旧版本并行后再切换，禁止仅改 baseUrl。

## 按日使用汇总

`POST /api/v1/usage` 与画像使用相同的身份、项目头和 4 KiB 限制，单独按每项目每分钟 600 次、每来源 60 次限流。请将 [usage.json](../contracts/v1/usage.json) 的 `day` 换成昨天的 UTC 日期。只接收最近 7 个已经结束的 UTC 日。安装标识随请求头发送，禁止在正文中附带身份、命令、参数、精确时刻或文本。

- 必填 `day`、`deploymentMode`、`version`、`os`、`launches` 和 `durationBucket`。启动计数可以为 0。时长分桶为 `<5m`、`5-30m`、`30m-2h`、`>2h`。
- 可选 `modules` 按[模块白名单](../internal/platform/modules.go)发送使用次数。可选 `tools` 仅接受 shell、file、browser、mcp、skill，可选 `funnel` 仅接受 check-update、download、apply-update。工具和漏斗条目须同时包含 `ok`、`fail`。所有计数为 0 到 100 万的整数。
- 工具可附带 `latency`。分桶为 `<1s`、`1-5s`、`5-30s`、`>30s`，总数必须等于该工具的成功数加失败数。未统计耗时直接省略。时长与耗时均将中间分界值归入后一桶，最后一桶严格大于上界。
- 首次接收与重试均为 `204`。同项目、同安装、同 UTC 日以首次成功的汇总为准。当天升级也只提交一份，可按当日最后运行版本归类。计数与去重同事务写入，超过容量或限流返回 `429`。
- 查询支持 `days=7|30|90|180`，默认 30，可选 `version`、`os`、`deploymentMode`。响应的 `from` 和 `to` 包含首尾两日。`bins` 中每项给出 `kind`、`key`、`events` 和 `deviceDays`。同一安装上报三天计三个安装日，模块采用率为使用该模块的安装日占全部安装日之比。工具成功率为成功次数占调用次数之比。

## 只读灰度与版本通道

`POST /api/v1/rollout` 发送 [rollout.json](../contracts/v1/rollout.json)，与使用汇总有相同的大小和独立限流。可额外发送每次新生成的 32 位小写十六进制随机 `nonce`，建议所有接收端使用。客户端需要 `X-Device-ID`，内测账号另带专用 `rollout:read` 短时 JWT。账号只取验签后的 `sub`。服务项目使用 `X-Instance-ID` 和项目令牌，限独立 Linux。禁止携带管理会话和自报账号。

响应为 `200`，未发布时返回 `404`，未启用签名时返回 `503`。不要依据未验签的顶层字段执行任何操作。参见[可运行的 Node.js 验签函数](../contracts/v1/verify-rollout.mjs)。以下示例中 publicKey 由构建时独立预置，body 与实际发送的 UTF-8 正文逐字节相同。

```js
import { verifyRollout } from "./verify-rollout.mjs"

const decision = verifyRollout(envelope, {
  publicKey, projectId, installationId, body, lastVersion
})
const enabled = decision.flags["new-work-panel"] === true
```

1. 将 `signedPayload` 和 `signature` 分别按标准 Base64 解码，用预置的 32 字节 Ed25519 公钥校验原始载荷字节。只解析通过验签的字节，切勿重排或重新序列化后验签。
2. 核对 `projectId` 等于请求头项目值。`requestHash` 为安装标识的 UTF-8 字节、一个零字节、原始请求体依次拼接后的 SHA-256 小写十六进制值。每次使用新 nonce 可将响应绑定到具体请求。
3. `evaluatedAt` 与 `expiresAt` 为 Unix 毫秒，有效期 15 分钟。按项目拒绝低于已接受版本的 `snapshotVersion`。回滚也使用更高的版本号。网络失败或验签失败时沿用仍有效的已验证配置，过期后使用本地默认值。
4. `flags` 只包含布尔值。仅当目标版本更新、规则命中、通道及 OS 和架构精确匹配时才返回 `release`。下载由用户决定，接收端仍需验证实际安装包的 SHA-256 和平台签名。服务器没有安装命令，也不托管安装包。

### 管理草稿和发布

全部 `/admin/rollout/*` 需要管理员会话和单个 `X-Project-ID`。先读 `status` 获得 `revision`，每次修改后重新读取。过期的修订号返回 `409`。单次管理写入上限 32 KiB。

- 保存时 PUT `{"key":"new-work-panel","revision":"…","value":{…}}` 至 `flags`，value 见 [flag.json](../contracts/v1/flag.json)。通道使用 `channels` 和 [channel.json](../contracts/v1/channel.json)，key 等于通道名。示例的 URL 和 SHA-256 仅为占位。删除时 DELETE 相同路径，正文只含 key 和 revision。
- 规则数量为 1 至 10，规则间取并集，单条规则内所有条件均须满足。`percent` 必填，0 至 100 的整数。按项目、开关或通道及安装标识稳定分组。最小和最大版本均包含边界。每条规则最多指定 100 个 subject。条目仅在后台可见。每个通道最多 15 个互异的系统和架构组合。
- POST `simulate` 时在拉取请求正文中追加 `revision`、测试用的 `deviceId` 和可选 `subject`。模拟只返回草稿命中结果，不改变线上内容。POST `publish` 或 `rollback` 时只传 `{"revision":"…"}`。发布成功后返回新版本、时间、操作人和回滚来源版本。回滚保留草稿。
- 发布快照和实际返回给安装实例的决策分别签名。客户端无法从决策中获取规则、内测名单或其他平台的安装包。管理审计只记录操作、目标和标识，不写入私钥、内测名单、模拟输入或更新说明。

## 管理台接口

管理请求发送同源 JSON，受保护的接口需要登录 Cookie。问题、概览、画像、反馈和统计请求另传 `X-Project-ID`。写操作仅管理员可用，所有账号均可修改自己的密码并退出。响应直接返回 JSON 或 204。

| 请求 | 参数或行为 |
| --- | --- |
| `POST /admin/auth/login` | `username`、`password` |
| `GET /admin/auth/me`、`POST /admin/auth/logout` | 查询当前登录或退出 |
| `PUT /admin/auth/password` | `old`、`new`，更新后重新登录 |
| `GET /admin/projects` | 返回当前账号可见的项目，配置创建且尚未发放令牌的服务端项目带有 `tokenPending: true` |
| `POST /admin/projects` | `{"name":"worker","environment":"staging","kind":"service"}`，类型为 `service` 或 `client`。返回 `project` 和 `token` |
| `PUT /admin/projects/{id}` | `enabled` 控制接收。管理员发送 `{"issueToken":true}` 首次领取服务令牌，已领取返回 409。发送 `{"rotate":true}` 轮换并立即作废原令牌。两种操作互斥，明文只在签发时返回 |
| `GET /admin/users`、`POST /admin/users` | 列出或创建只读账号，创建时传 `username`、`password` 和 `project` 项目 ID |
| `DELETE /admin/users/{username}` | 撤销指定只读账号和会话 |
| `GET /admin/issues` | 支持 module、version、os、deploymentMode、host、authMode、accountRef、severity、status、eventId 及 page、pageSize，单页最多 100 项 |
| `GET /admin/issues/{id}` | 详情及最多 20 条样本，支持相同筛选条件，不传分页参数 |
| `PUT /admin/issues/{id}` | `{"status":"resolved"}`，也可设置 open、investigating。修改覆盖该问题的所有版本 |
| `GET /admin/issues/{id}/accounts` | 管理员查看所有匹配事件的受影响账号，支持列表筛选和分页 |
| `POST /admin/report-accounts/search` | 管理员按 `{"search":"关键词"}` 搜索当前项目账号名称或主体，最多 20 项 |
| `GET /admin/issues/{id}/history` | 问题状态历史 |
| `GET /admin/stats/daily` | 全项目最近 180 个 UTC 日内的事件数、致命错误数和对应的认证子集 |
| `GET /admin/overview` | 当前项目近七天画像安装数和近七个 UTC 日异常、致命事件数。另有留存事件中未解决的致命问题数。仅管理员额外看到全部待处理反馈数和已发布且至少一条规则比例大于零的启用开关数 |
| `GET /admin/profiles/summary`、`/admin/profiles/toolchains`、`/admin/profiles/versions` | 画像分布、工具检出与每日版本统计，支持 days=7、30、90 和 deploymentMode。工具或日期内版本超过 12 个时合并尾部计数 |
| `GET /admin/feedback` | 管理员按项目查询。按 category、status、version、os、deploymentMode 和 page 筛选，每页 20 条 |
| `GET /admin/feedback/{id}`、`GET /admin/feedback/{id}/history` | 管理员查看本项目反馈详情和最近 100 次状态变化 |
| `PUT /admin/feedback/{id}` | 管理员提交 `{"status":"planned"}`，状态取 open、triaged、planned、resolved、closed，重复设置相同状态不产生历史 |
| `GET /admin/usage/summary`、`GET /admin/usage/modules` | 本项目使用汇总或仅模块与安装日，详见上文 |
| `GET /admin/rollout/status`、`GET /admin/rollout/key` | 管理员查看草稿、线上配置、最近 50 次发布和修订号，或仅查看验签公钥 |
| `GET /admin/rollout/quality?version=0.6.0` | 本项目近 30 天保留的该版本异常数、致命异常数和有对应版本快照的反馈数 |
| `GET /admin/rollout/flags`、`GET /admin/rollout/channels` | 开关或通道草稿列表。相同路径支持 PUT 保存和 DELETE 删除 |
| `POST /admin/rollout/simulate`、`POST /admin/rollout/publish`、`POST /admin/rollout/rollback` | 模拟草稿、发布全部草稿或恢复上一版。仅管理员可用 |
| `GET /admin/audit` | 仅管理员，跨项目倒序查看管理变更，每页 50 条。传上页末条 seq 作为 before 查询下一页 |
| `GET /healthz` | 无需登录，检查服务和目录数据库连接 |

`authMode` 取 `anonymous` 或 `authenticated`，省略表示全部。`accountRef` 为搜索结果或账号列表返回的 `ref`，仅管理员可用。两个筛选项只用于客户端项目。只读成员能查看分类和去重数量，无法读取账号字段。
