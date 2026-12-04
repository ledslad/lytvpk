# 文档站构建

文档站是根目录下独立的 VitePress 项目。

## 安装依赖

```powershell
cd docs
npm install
```

## 本地预览

```powershell
npm run docs:dev
```

默认会启动 VitePress 开发服务器，终端会显示访问地址。

## 构建静态站点

```powershell
npm run docs:build
```

构建产物位于：

```text
docs/.vitepress/dist
```

该目录是生成产物，不需要提交到仓库。

## 预览构建产物

```powershell
npm run docs:preview
```

## 项目验证命令

文档站不依赖 Wails 运行时。修改应用代码时，可以按需要运行：

```powershell
go test ./...
wails build
```

`wails build` 在 Windows 上的默认产物为 `build/bin/lytvpk.exe`。自动发布流程通过 `-o "LytVPK 求生工具箱.exe"` 指定发布文件名，ZIP 包内使用该名称。

在受限环境中，`wails build` 可能因为权限问题失败，需要在本机正常权限下重新验证。

## 上游合并记录

- 上游项目：[LaoYutang/lytvpk](https://github.com/LaoYutang/lytvpk)。
- 2026-10-24 合入上游提交 [`b56d50631ba7563568e7be71942ade2b4c6f22b3`](https://github.com/LaoYutang/lytvpk/commit/b56d50631ba7563568e7be71942ade2b4c6f22b3)，并保留本版本的服务器地图同步和两服快捷连接功能。
- 2026-11-29 合入上游 [`14e289c9`](https://github.com/LaoYutang/lytvpk/commit/14e289c90d78faee57b5db9660bb5cb1f6b65e06)。下载任务恢复后继续使用原下载目录及同步保护规则。
- 2026-12-04 合入上游 [`95cc7883`](https://github.com/LaoYutang/lytvpk/commit/95cc78834fef12e14e1fb913df46dac6090111c8)，让工坊列表按需使用合适尺寸的封面缩略图。
