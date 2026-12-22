# Error Hub

ZenMind 和 CuteJ 共用代码，分别部署服务，各自使用独立的接收地址、数据库和私有源码映射目录。只接收端侧异常，统一使用 `POST /api/v1/events`。

## 第一次使用

将本仓库与 [error-hub-website](https://github.com/linlay/error-hub-website) 克隆到同一父目录，保留默认目录名。以下命令在 `error-hub-server` 中执行。开发环境使用 macOS 或 Linux、Go 1.26、Node.js 22.12 或更高版本、npm 和 make。

```sh
make build
./bin/error-hub
```

1. 打开 [本机管理台](http://127.0.0.1:8188/)，账号为 `admin`。首次启动会在 `data/initial-password.txt` 写入随机密码，权限为 0600。仅在本机查看，改密后请移除该文件。改密会注销该账号的全部会话。
2. 启动时自动初始化 desktop、webclient、platform、mobile 四个项目。管理员可以暂停或恢复接收。
3. 选择项目并打开“接入说明”，查看请求头、接收地址和可试发的示例。
4. 上报后点击“查看异常”，在详情里查看样本、调用位置和状态变化。需要分发查看权限时，可为成员创建限定在单个项目的只读账号。

[管理台预览](plans/preview.png) · [手机预览](plans/preview-mobile.png) · [架构](plans/01-architecture.md) · [上报和管理 API](plans/02-api.md) · [移动端源码定位归档](internal/errormaps/README.md)

## 管理台外观与操作

- 点击登录框右上角的调色板，或登录后打开账号菜单，可以切换语言、背景主题和明暗模式。默认使用通透毛玻璃并跟随系统，也可选择中性平面、暖色纸感或蓝晒图纸。偏好保存在当前浏览器中。
- 异常列表支持按事件编号、版本、级别和状态查询。客户端项目可以按是否关联账号筛选。在“更多筛选”中可选模块、操作系统和宿主，管理员还可按用户 ID 或部分姓名搜索账号。详情中的受影响账号列表支持翻页并可按账号继续筛选。点击趋势图右上角可放大查看当前查询结果的每日分布。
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
| `ERROR_MAPS_DIR` | 空 | 移动端 Hermes 映射私有目录的绝对路径，空值关闭。目录含项目 ID 层级，禁止符号链接 |

客户端不发送授权头。账号标识由客户端提供，仅用于异常排查，不能作为身份凭证。见[客户端接入](plans/02-api.md#desktop-接入)。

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
