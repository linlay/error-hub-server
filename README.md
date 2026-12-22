# Error Hub

独立的错误收集与排查服务。客户端可匿名上报或通过 SSO 专用凭证关联账号，后端服务使用项目令牌。所有项目使用统一入口 `POST /api/v1/events`。管理台提供问题归组、版本筛选、趋势、样本、状态历史和可选的源码定位。首版面向单机部署。

## 第一次使用

此版本使用全新协议和数据库结构。请使用空的 `DATA_DIR` 或本版创建的数据目录，已有开发数据请另行保存。

将本仓库与 [error-hub-website](https://github.com/linlay/error-hub-website) 克隆到同一父目录，保留默认目录名。以下命令在 `error-hub-server` 中执行。开发环境使用 macOS 或 Linux、Go 1.26、Node.js 22.12 或更高版本、npm 和 make。

```sh
make build
./bin/error-hub
```

1. 打开 [本机管理台](http://127.0.0.1:8188/)，账号为 `admin`。首次启动会在 `data/initial-password.txt` 写入随机密码，权限为 0600。仅在本机查看，改密后请移除该文件。改密会注销该账号的全部会话。
2. 创建项目，客户端按品牌、环境和名称区分。例如为同一个服务分别创建 `staging` 与 `production` 两个项目。首次启动为空库，下面的预览来自自动测试。
3. 复制上报地址及 `X-Project-ID`。服务端项目还须保存仅展示一次的令牌。接入说明给出了可直接试发的请求。若遗失令牌，在项目设置里轮换并更新发送端。
4. 上报后点击“查看异常”，在详情里查看样本、调用位置和状态变化。需要分发查看权限时，可为成员创建限定在单个项目的只读账号。

[管理台预览](plans/preview.png) · [手机预览](plans/preview-mobile.png) · [架构与迁移记录](plans/01-architecture.md) · [上报和管理 API](plans/02-api.md) · [源码定位归档](internal/errormaps/README.md)

## 管理台外观与操作

- 点击登录框右上角的调色板，或登录后打开账号菜单，可以切换语言、背景主题和明暗模式。默认使用通透毛玻璃并跟随系统，也可选择中性平面、暖色纸感或蓝晒图纸。偏好保存在当前浏览器中。
- 异常列表支持按事件编号、版本、级别和状态查询。客户端项目可以按上报身份筛选。在“更多筛选”中可选模块、操作系统和宿主，管理员还可搜索账号。详情中的受影响账号列表支持翻页并可按账号继续筛选。点击趋势图右上角可放大查看当前查询结果的每日分布。
- 手机上点击右上角的菜单切换页面，在表格内左右滑动查看其他列。修改密码和退出登录位于账号菜单中。

## 运行参数

| 环境变量 | 默认值 | 用法 |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8188` | HTTP 监听地址 |
| `DATA_DIR` | `data` | 相对路径从进程工作目录解析，部署时建议使用绝对路径 |
| `INITIAL_ADMIN_PASSWORD` | 空 | 仅在没有账号时生效。指定初始密码后跳过密码文件生成，重启不会重置密码。初始密码、新建账号和修改密码均要求至少 8 个字符，最多 72 字节 |
| `COOKIE_SECURE` | `false` | 使用 HTTPS 访问管理台时设为 `true` |
| `ERROR_HUB_ALLOWED_HOSTS` | 空 | 仅收集入口，逗号分隔完整 Host（含显式端口），不支持通配符。默认仅 localhost、127.0.0.1、[::1]。反向代理须透传原 Host，不能用转发头代替。 |
| `TRUSTED_PROXIES` | 空 | 逗号分隔的最后一跳代理 CIDR，仅信任会覆盖 `X-Real-IP` 的代理。直接访问时留空 |
| `ERROR_HUB_SSO_ISSUER` | 空 | 受信任的签发者，须与令牌中的 `iss` 完全一致 |
| `ERROR_HUB_SSO_AUDIENCE` | 空 | 专供异常上报的受众，例如 `error-hub` |
| `ERROR_HUB_SSO_PUBLIC_KEY` | 空 | RSA 公钥 PEM 文件路径，至少 2048 位。容器需只读挂载公钥 |
| `ERROR_MAPS_DIR` | 空 | 桌面端源码映射私有目录的绝对路径，空值关闭。目录含项目 ID 层级，禁止符号链接 |

三个 SSO 变量须一起配置。全部留空时，匿名和服务接收正常，客户端携带凭证会得到 401。Desktop 的匿名投递方式与其他客户端的凭证要求见[客户端接入](plans/02-api.md#desktop-接入)。

生产接入应使用 HTTPS，限制管理端访问范围。参见 [Nginx 示例](deploy/nginx.conf.example)。不要把密码、令牌、数据库、用户日志或映射归档放进版本库。备份时先停服务，再完整复制数据目录并限制访问。源码映射独立备份。

## 容器运行

使用 Docker Compose 2.17 或更高版本。Compose 将相邻的 `../error-hub-website` 作为独立构建上下文。单独构建镜像可运行 `docker buildx build --build-context website=../error-hub-website --load -t error-hub:0.1.0 .`。

```sh
docker compose up --build -d
docker compose exec error-hub cat /data/initial-password.txt
```

第二条命令只在私有终端中用于首次登录。Compose 使用命名卷 `error-hub-data`，与直接运行时的本地数据目录相互独立。端口默认只发布到本机，可用 `ERROR_HUB_PORT` 更改。挂载映射时增加只读卷并在容器内配置 `ERROR_MAPS_DIR`。

## 开发与验证

只开发 API 时，可单独克隆本仓库，运行 `make test` 或 `go run ./cmd/error-hub`。嵌入管理网页的构建和浏览器测试需要相邻的前端仓库。

- `make run` 构建 React 管理台并嵌入 Go 二进制后启动。运行时不需要 Node.js。
- `make test` 运行 Go 竞态测试和静态检查。`make check` 还会构建并运行真实浏览器回归。测试使用临时目录和独立端口。
- macOS 优先使用已安装的 Chrome。也可以设置 `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH`，或在已安装依赖的 `error-hub-website` 中执行 `npx playwright install chromium`。
- 分开调试时，在 `error-hub-server` 中执行 `go run ./cmd/error-hub` 启动 API。在另一个终端进入 `error-hub-website`，运行 `npm ci` 和 `npm run dev`。Vite 将请求转发至本机 8188。请使用独立的开发数据目录。

### Desktop 匿名接入

部署时设置 ERROR_HUB_ALLOWED_HOSTS，例如 errors.example.org，保留 Nginx 的 Host 透传。按品牌和环境分别创建启用的 client 项目 zenmind-desktop 和 agent-webclient。向同一入口发送 v1，使用 X-Project-Name、X-Environment 和随机 X-Device-ID，不携带 Cookie 或授权头。管理查询、原客户端及服务令牌协议继续使用 X-Project-ID。

两种选择方式混用、重复或缺项返回 400。找不到、停用或项目类型不符返回 404，目录故障返回 503。接收和重复均返回 204，不自动创建或回退。客户端的 app.brand、环境与名称共同标识业务，停用时保留项目。数据库重建后客户端无法识别同名同环境的替换，禁止把该组合复用于其他业务。

### 旧项目目录升级

新库直接启动。旧库先停写，完整备份 DATA_DIR（含项目库和 SQLite 日志），在隔离目录恢复并校验完整性、事件数、问题状态和授权，再在隔离构建机上用现有 Node.js 22.22 或以上版本执行 `node deploy/migrate-brands.mjs /path/to/copy`。只传恢复副本的目录。脚本使用内置 SQLite，服务镜像不包含迁移工具。单品牌客户端保留原编号，服务项目保持空品牌。缺库、无品牌证据或多个品牌会回滚整次变更。先人工核实，混存项目按品牌拆分并核对数据和权限，禁止猜测默认品牌。核对通过后才能切换目录。回滚前保留切换后的数据，恢复原版本和完整备份。
