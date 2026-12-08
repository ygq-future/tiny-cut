<div align="center">

# tiny-cut

**轻量、精致、零冻帧的 Windows x64 单轨视频裁剪与拼接工具。**

基于纯 Go（[`mygo`](https://github.com/egoist/mygo) 原生 Direct3D 11 GPU UI + Media Foundation）与 FFmpeg 构建。

[English](../README.md) · **简体中文**

[![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-18181b?style=flat-square)](https://github.com/ygq-future/tiny-cut/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-18181b?style=flat-square&logo=go&logoColor=white)](../go.mod)
[![UI](https://img.shields.io/badge/UI-mygo-18181b?style=flat-square)](https://github.com/egoist/mygo)
[![Downloads](https://img.shields.io/github/downloads/ygq-future/tiny-cut/total?style=flat-square&color=18181b)](https://github.com/ygq-future/tiny-cut/releases)

</div>

---

## 为什么做 tiny-cut？

传统开源非线性剪辑软件在处理可变帧率（VFR）或多格式混拼素材时，极易在成片中烧录长达数秒的**画面定格、声音照常**冻帧；而轻量化工具往往界面繁杂、暴露底层 FFmpeg 参数或难以稳定完成跨格式拼接。

`tiny-cut` 刻意聚焦于一条极简工作流——**导入素材 → 单轨裁剪与排序 → 稳定拼接导出**——提供原生 GPU 级别的丝滑交互体验，零编码决策负担。

## 核心特性

- **防冻帧智能导出引擎** — 内置经过验证的唯一标准输出格式（`MP4` · `H.264` + `AAC 48kHz Stereo 192kbps` + `faststart`），强制恒定帧率（CFR）、自动等比补黑边（`scale` + `pad`）与音频统一重采样。自动探测本机最优硬件编码器（`h264_nvenc` → `h264_qsv` → `h264_amf` → `libx264`），并在所有片段编码参数完全一致时提供**极速无损直拼（`-c copy`）**开关。
- **单一磁性时间线** — 边拖边看的首尾修剪、切分（`S`）、单键波纹裁剪（`Q` / `W`）、删除（`D`）、带平滑让位动画的拖拽排序、以鼠标为中心的缩放（`Ctrl + 滚轮`）、只读半透明音轨半波形带，以及 100 步完整撤销/重做。
- **素材健康体检与一键转统一格式** — 拖入文件或文件夹后并发调用 `ffprobe` 探测 VFR、不兼容容器与跨规格混拼风险，支持秒级转封装（`-c copy`）或后台硬件加速 CFR 转码，不中断当前剪辑。
- **低延迟预览与全分辨率截帧** — 跨片段无缝连播、`0.5x–4.0x` 变速播放、暂停态单帧步进，以及原始完整分辨率 `PNG` / `JPG` 截帧保存（`Shift + S`）。
- **崩溃自动恢复与轻量工程文件** — 实时防抖原子暂存，异常退出后下次启动自动无感续剪；支持保存/打开极简 `.tinycut.json` 工程文件，不拷贝原始大视频。
- **原生黑白双色 UI 与双语切换** — 纯 Go Direct3D 11 渲染、Windows 11 沉浸式标题栏、深色 / 浅色 / 跟随系统即时切换、等宽时间码，以及 `简体中文` / `English` 实时切换。
- **内置 FFmpeg 一键补齐与自动更新** — 自动探测本机 `ffmpeg` / `ffprobe`，缺失时支持应用内一键下载静态包；支持基于 GitHub Releases 与 SHA-256 校验的一键原地更新。

## 下载与安装

前往 [GitHub Releases](https://github.com/ygq-future/tiny-cut/releases) 下载最新版本：

| 分发形态 | 文件名 | 数据目录 | 适用场景 |
| --- | --- | --- | --- |
| **标准独立版（EXE）** | `tiny-cut-v<ver>-windows-amd64.exe` | `%LOCALAPPDATA%\tiny-cut\` | 日常单文件直接运行 |
| **便携版（Portable ZIP）** | `tiny-cut-v<ver>-windows-amd64-portable.zip` | `<exe-dir>\data\` | U 盘随身携带、零系统残留 |

> **便携模式**：只需在 `tiny-cut.exe` 同级目录放置一个空的 `portable` 文件（便携版压缩包已内置），所有设置、暂存、日志与缓存都将严格隔离在 `<exe-dir>\data\` 中。

### FFmpeg 依赖

`tiny-cut` 按以下顺序自动查找 `ffmpeg.exe` 与 `ffprobe.exe`：
1. 系统 `PATH`
2. `<exe-dir>\bin\`
3. `<AppDataDir>\bin\`

首次启动若未检测到 FFmpeg，软件会展示引导层，支持**应用内一键下载**（也可通过 `winget install Gyan.FFmpeg` 手动安装）。

## 快捷键速查

| 快捷键 | 功能 |
| --- | --- |
| `Space` | 播放 / 暂停 |
| `←` / `→` | 后退 / 前进 1 秒 |
| `Ctrl + ←` / `→` | 暂停时后退 / 前进 1 帧 |
| `Shift + ←` / `→` | 后退 / 前进 5 秒 |
| `↑` / `↓` | 音量 ±5% |
| `Ctrl + ↑` / `↓` | 播放倍速（`0.5x` – `4.0x`） |
| `S` 或 `Ctrl + K` | 在播放头处切分片段 |
| `Q` / `W` | 波纹裁掉左侧 / 右侧 |
| `Delete` / `Backspace` / `D` | 删除选中片段 |
| `Ctrl + 滚轮` | 以鼠标位置为中心缩放时间轴 |
| `F` | 轨道一键适应窗口 |
| `Shift + S` | 保存全分辨率截帧 |
| `Ctrl + Z` / `Ctrl + Y` | 撤销 / 重做（100 步） |
| `Ctrl + S` / `Ctrl + O` | 保存 / 打开 `.tinycut.json` 工程 |
| `Ctrl + E` / `Ctrl + ,` | 打开导出面板 / 设置面板 |

## 本地开发

### 环境要求

- **操作系统**：Windows 10 / 11（`x64`）
- **Go**：`1.27+`（由 `go.mod` 管理）
- **质量工具**：`gopls`、`golangci-lint`（v2）
- **媒体引擎**：`PATH` 中（或可执行文件同级 `bin/` 下）可用的 `ffmpeg` 与 `ffprobe`

### 构建、测试与打包

所有构建、质量门禁与打包流程均采用纯 Go 实现，位于 `scripts/ctl`：

```powershell
# 启用本地 Git 钩子（克隆后执行一次）
git config core.hooksPath .githooks

# 构建可执行文件 -> out/bin/tiny-cut.exe
go run ./scripts/ctl build

# 运行单元测试并生成覆盖率 -> out/coverage/coverage.out
go run ./scripts/ctl test

# 运行统一质量门禁（format, mod, vet, lsp, lint, test, build, version）
go run ./scripts/ctl quality

# 打包独立 EXE、便携版 ZIP 与 SHA256SUMS.txt -> out/dist/
go run ./scripts/ctl pack
```

## 相关文档

- [项目需求规格书](requirements.md)
- [架构设计与核心文件映射](architecture.md)
- [质量门禁与 LSP 契约](quality.md)
- [V1 实现切片清单](tasks/tiny-cut-v1.md)
