# 移动端 Hermes 源码定位

仅 `mobile` 项目的已授权详情查询使用 `errormaps`。服务端在数据库读事务结束后，按事件版本、构建编号、操作系统和字节码位置解析整页帧。原始帧固定为第 1 行，列号等于字节码偏移加 1。成功时仅在响应中附加 `sourceFile`、`sourceLine` 和 `sourceColumn`，行列从 1 开始。缺失、损坏、越界、超出预算或无法确认源码归属时保留原始帧。

## 私有归档

`ERROR_MAPS_DIR` 留空时关闭定位。启用时指定部署独享的绝对路径，服务账号只需读权限。所有路径组件都禁止符号链接，归档不能放在网站、安装包或下载目录内。每个编号只发布同次可信构建的完整归档，禁止覆盖。

```text
<root>/mobile/<version>/<buildId>/
  manifest.json
  mobile/android.hbc.map  # iOS 构建使用 mobile/ios.hbc.map
```

- 清单使用 `schemaVersion: 1`，包含 `buildId`、`brand`、`version`、`commit`、`scriptsSha256` 和单项 `files`。该项包含 `file`、字节码摘要 `sha256` 和映射摘要 `mapSha256`。清单摘要取 `JSON.stringify([buildId, commit, brand, version, [[file, sha256]]])` 的 UTF-8 字节。摘要均为小写十六进制 SHA-256。品牌仅用于归档校验。
- 最终 Hermes 组合映射使用 Source Map v3，包含 `version`、`file`、`sources`、`names`、`mappings`、`x_buildId` 和字节码大小 `x_bytecodeSize`。只接受单行映射。同一偏移取最后一条记录，显式结束的区间不再沿用前一位置。只返回 `index.js`、`App.tsx` 和 `src/` 下的自有 JS/TS 文件。
- 每页最多 400 帧、32 个构建与文件组合，读取总量最多 64 MiB。单份清单最多 1 MiB，映射最多 24 MiB、400 万个区间。每个解析器最多并发处理两页，超限时直接返回原位置。

## 包测试

在服务端项目根目录使用本地 Go 1.26 运行 `go test -mod=readonly -count=1 -race ./internal/errormaps`。测试通过 `t.TempDir()` 创建并清理私有样例。将 `TMPDIR`、`GOTMPDIR`、`GOCACHE` 指向独立临时目录，并设置 `GOPROXY=off` 可隔离输出并禁止依赖下载。
