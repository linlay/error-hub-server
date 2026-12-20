# Error Hub API v1

## 上报入口

- `POST /api/v1/projects/{id}/events` 为推荐地址，`{id}` 是项目设置中的 32 位十六进制项目 ID。
- `POST /api/v1/events` 需提供 `X-Project-ID` 请求头。
- `POST /api/report/errors` 只接受旧版桌面事件，须在项目设置中绑定。全服务最多绑定一个桌面项目，默认不绑定。

每次发送一个未压缩的 `application/json` 对象，不带查询参数，最多 32 KiB。`occurredAt` 是 Unix 毫秒，允许未来 5 分钟内的时钟误差，未来事件按接收时间记录。已满 30 天的事件被拒收。每项目每分钟每个来源最多 60 次、总计 600 次，含错误请求。通过代理时须覆盖 `X-Real-IP` 并配置可信代理。

接收或命中已保留的相同 `eventId` 返回 204。超时、429 和 5xx 时用相同事件 ID 有限退避重试，429 应遵循 `Retry-After`。400 表示字段不合法，401 表示令牌无效，404 表示项目不可用，413 表示超限，415 表示媒体类型或压缩方式错误。

## 服务端项目

在可信服务内设置 `PROJECT_ID` 和 `PROJECT_TOKEN` 环境变量。令牌仅用于上报，请勿放入浏览器、安装包和 URL。以下示例使用 Node.js 向本机试发一条合成事件。

```sh
node --input-type=module <<'JS'
import { randomBytes } from "node:crypto"
const { PROJECT_ID, PROJECT_TOKEN } = process.env
if (!PROJECT_ID || !PROJECT_TOKEN) throw Error("Missing project settings")
const id = () => randomBytes(16).toString("hex")
const event = {
  schemaVersion: 1, eventId: id(), instanceId: id(), occurredAt: Date.now(),
  version: "1.2.0", platform: "linux", module: "queue",
  severity: "error", errorType: "IOError", code: "READ_ERROR",
  message: "Queue read timed out",
  frames: [{file: "internal/worker.go", line: 20, column: 3}]
}
const response = await fetch("http://127.0.0.1:8188/api/v1/projects/" + PROJECT_ID + "/events", {
  method: "POST",
  headers: {"Content-Type": "application/json", Authorization: "Bearer " + PROJECT_TOKEN},
  body: JSON.stringify(event)
})
console.log(response.status)
if (response.status !== 204) process.exitCode = 1
JS
```

- `instanceId` 和 `eventId` 使用 32 位小写十六进制随机值。正式集成中为同一实例复用随机标识，为每次事件生成新 ID。不要用主机名、IP、账号或设备序列号。
- `version`、`platform`、`module`、`errorType`、`code` 是 1 到 64 个字符的标识，以 ASCII 字母或数字开头，可含点、短横线和下划线。按模块、错误类型和错误码归组。`severity` 取 `warning`、`error` 或 `fatal`。
- `message` 可省略，最多 512 字节。包含部分敏感模式或换行时会替换为 `[redacted]`。发送端必须先移除个人信息、凭据和用户输入。`frames` 可省略，最多 20 帧，只传相对路径和从 1 开始的行列。详情见[服务事件校验](../error-hub-server/internal/desktoperrors/service.go)。

## 桌面项目

用户授权后匿名投递，内嵌 WebClient 经 Desktop 转发。禁止携带 Authorization、Cookie、API Key、设备身份请求头或 Referer。匿名请求无法证明客户端身份，统计仅用于排错。使用以下合成样例前请替换 `occurredAt` 和 `eventId`。

```json
{
  "schemaVersion": 1,
  "eventId": "00000000000000000000000000000001",
  "deviceId": "11111111111111111111111111111111",
  "occurredAt": 1797060720000,
  "brand": "zenmind",
  "version": "0.5.83",
  "buildId": "11111111-2222-4333-8444-555555555555",
  "platform": "win32",
  "arch": "x64",
  "process": "main",
  "module": "updates",
  "action": "verify-package",
  "code": "UPDATE_CHECKSUM_MISMATCH",
  "severity": "error",
  "errorType": "Error",
  "frames": [{"file":"main/index.js","line":1,"column":238}],
  "breadcrumbs": ["check-update","download","verify-package"]
}
```

- eventId 与 deviceId 均为 32 位小写十六进制。deviceId 是仅供错误报告使用的随机值，撤销授权即清除。毫秒时间戳。brand 取 zenmind / cutej，platform 取 darwin / win32，arch 取 arm64 / x64。process 取 main / renderer / preload / webclient / worker / service / plugin / gpu / utility。severity 取 warning / error / fatal。module 可取 startup、shell、identity、services、agent-platform、agent-webclient、work-panel、browser-use、plugins、marketplace、kanban、tunnel、updates、conversation-share、pet、unknown。可选 webclientBuildId 仅用于内嵌前端独立构建。
- action 和 breadcrumbs 只使用开发者定义的短动作标识，code 使用大写下划线错误码，errorType 为标准错误类名。frames 最多 20 个应用自有包文件及一基行列，breadcrumbs 最多 20 个动作名，两者允许空数组。仅允许相对路径，禁止用户路径、查询串、协议和路径穿越。没有安全值时使用 unknown、UNKNOWN_ERROR、Error。正式构建的 buildId 必填，无构建信息使用 unknown 且不猜测映射。
- 204 空响应确认已保存或同一 eventId 已接收。客户端超时、429 或 5xx 退避后使用相同 eventId 重试，其他 4xx 丢弃。服务端按 eventId 去重，按品牌、来源进程、模块、操作和错误码归组。具体业务错误 UPDATE_CHECKSUM_MISMATCH、SERVICE_UNAVAILABLE、AUTHENTICATION_FAILED、PERMISSION_DENIED 不因构建或位置变化拆分。其他错误还按异常类型及首帧打包文件、行列区分，忽略文件名中的构建摘要。状态使用 open / investigating / resolved / regressed。首次收到且修正后发生时间晚于解决时间的事件会触发 regressed，重复上报或补发旧事件不会。
- Desktop 的包路径使用 dist-electron/main/index.js、dist-electron/preload/index.js 或 dist-renderer/assets/名称-八位构建摘要.js。内嵌 WebClient 的 webpack 产物使用 js/main.1234abcd.js 或 js/10056.0be8ee7d.chunk.js。仅 process=webclient 且带独立 webclientBuildId 时允许内嵌脚本，并由宿主验证文件清单。服务端按构建目录中的同名映射查找，禁止把 WebClient 路径交给 Desktop 的映射解析器。
- 仅允许[校验代码](../error-hub-server/internal/desktoperrors/report.go)中的 action、breadcrumbs、code 和 errorType 枚举。构建号为小写 UUID v4，版本为点分的三个数字段。兼容省略 `dist-electron/` 的 v1 路径，正式包支持 `dist-electron/main/` 与 `dist-electron/preload/` 下的 .js、.cjs 与 .mjs 脚本及其子目录。路径最多 240 字节，行列范围 1 到 2147483647。宿主按实际构建文件清单核验，服务端接收时仅校验格式，管理员查看详情时精确匹配[私有归档](../error-hub-server/internal/errormaps/README.md)。

## 管理台接口

管理请求发送同源 JSON，受保护的接口需要登录 Cookie。问题和统计请求另传 `X-Project-ID`。写操作仅管理员可用，所有账号均可修改自己的密码并退出。响应直接返回 JSON 或 204。

| 请求 | 参数或行为 |
| --- | --- |
| `POST /admin/auth/login` | `username`、`password` |
| `GET /admin/auth/me`、`POST /admin/auth/logout` | 查询当前登录或退出 |
| `PUT /admin/auth/password` | `old`、`new`，更新后重新登录 |
| `GET /admin/projects` | 返回当前账号可见的项目 |
| `POST /admin/projects` | `{"name":"worker","environment":"staging","kind":"service"}`，类型为 `service` 或 `desktop`。返回 `project` 和 `token` |
| `PUT /admin/projects/{id}` | `enabled` 控制接收，`legacy` 控制桌面旧路径，`rotate: true` 轮换服务令牌。仅创建和轮换服务令牌时返回明文 |
| `GET /admin/users`、`POST /admin/users` | 列出或创建只读账号，创建时传 `username`、`password` 和 `project` 项目 ID |
| `DELETE /admin/users/{username}` | 撤销指定只读账号和会话 |
| `GET /admin/issues` | 支持 brand、module、version、platform、severity、status、eventId 及 page、pageSize，单页最多 100 项 |
| `GET /admin/issues/{id}` | 详情及最多 20 条样本，支持相同筛选条件，不传分页参数 |
| `PUT /admin/issues/{id}` | `{"status":"resolved"}`，也可设置 open、investigating。修改覆盖该问题的所有版本 |
| `GET /admin/issues/{id}/history` | 问题状态历史 |
| `GET /admin/stats/daily` | 全项目最近 180 个 UTC 日内的事件数和致命错误数 |
| `GET /healthz` | 无需登录，检查服务和目录数据库连接 |

`/admin/desktop-errors` 与其详情、状态修改路径保留兼容入口，仍要求当前管理台登录。缺省项目请求头时使用绑定旧路径的桌面项目。
