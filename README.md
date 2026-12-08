<div align="center">

# tiny-cut

**A lightweight, anti-freeze, single-track video trimmer and concatenator for Windows x64.**

Built with pure Go ([`mygo`](https://github.com/egoist/mygo) native Direct3D 11 GPU UI + Media Foundation) and FFmpeg.

**English** · [简体中文](docs/README.zh-CN.md)

[![Platform](https://img.shields.io/badge/platform-Windows%2010%2F11%20x64-18181b?style=flat-square)](https://github.com/ygq-future/tiny-cut/releases)
[![Go](https://img.shields.io/badge/Go-1.27+-18181b?style=flat-square&logo=go&logoColor=white)](go.mod)
[![UI](https://img.shields.io/badge/UI-mygo-18181b?style=flat-square)](https://github.com/egoist/mygo)
[![Downloads](https://img.shields.io/github/downloads/ygq-future/tiny-cut/total?style=flat-square&color=18181b)](https://github.com/ygq-future/tiny-cut/releases)

</div>

---

## Why tiny-cut?

Traditional open-source NLEs often burn multi-second **frozen frames** into exports when splicing variable-frame-rate (VFR) or mixed-format recordings. Lightweight cutters, on the other hand, tend to expose raw FFmpeg complexity or struggle with cross-format concatenation.

`tiny-cut` stays intentionally focused on one workflow — **import → trim & reorder on a single magnetic track → export reliably** — with native GPU smoothness and zero encoding guesswork.

## Highlights

- **Anti-Freeze Smart Export Engine** — Outputs one battle-tested standard format (`MP4` · `H.264` + `AAC 48kHz Stereo 192kbps` + `faststart`), enforcing constant frame rate (CFR), automatic resolution letterboxing (`scale` + `pad`), and audio alignment. Auto-selects the best local hardware encoder (`h264_nvenc` → `h264_qsv` → `h264_amf` → `libx264`), with an optional **fast lossless concat (`-c copy`)** toggle whenever all clips are 100% stream-compatible.
- **Single Magnetic Timeline** — Trim edges with live preview, split (`S`), ripple-trim left/right (`Q` / `W`), delete (`D`), drag-to-reorder with smooth magnetic animations, cursor-anchored zoom (`Ctrl + Wheel`), audio half-waveform overlay, and 100-step undo/redo.
- **Media Health Check & One-Click Unify** — Concurrently probes dropped files/folders via `ffprobe` to detect VFR, incompatible containers, or mismatched specs, offering instant remux (`-c copy`) or background hardware-accelerated CFR conversion without blocking editing.
- **Low-Latency Preview & Full-Res Snapshots** — Seamless cross-clip playback, `0.5x–4.0x` variable speed, frame-by-frame stepping, and full-resolution `PNG` / `JPG` frame capture (`Shift + S`).
- **Crash-Safe Auto-Save & Lightweight Projects** — Debounced atomic autosave restores unfinished sessions automatically on next launch. Save/load tiny `.tinycut.json` project files without duplicating source videos.
- **Native Monochrome UI & Bilingual i18n** — Pure Go Direct3D 11 rendering, immersive Windows 11 title bar, instant Dark / Light / System theme switching, tabular monospace timecodes, and `简体中文` / `English` live switching.
- **Built-in FFmpeg Bootstrap & Self-Updater** — Automatically locates `ffmpeg` / `ffprobe` or downloads static Windows binaries in-app with one click; supports SHA-256 verified in-place updates from GitHub Releases.

## Download & Installation

Grab the latest release from [GitHub Releases](https://github.com/ygq-future/tiny-cut/releases):

| Package | File | Data Directory | Best For |
| --- | --- | --- | --- |
| **Standalone EXE** | `tiny-cut-v<ver>-windows-amd64.exe` | `%LOCALAPPDATA%\tiny-cut\` | Everyday single-file use |
| **Portable ZIP** | `tiny-cut-v<ver>-windows-amd64-portable.zip` | `<exe-dir>\data\` | USB drives & zero-residue setups |

> **Portable Mode**: Simply place an empty `portable` file next to `tiny-cut.exe` (included in the Portable ZIP) to isolate all settings, autosaves, logs, and caches inside `<exe-dir>\data\`.

### FFmpeg Dependency

`tiny-cut` looks for `ffmpeg.exe` and `ffprobe.exe` in this order:
1. System `PATH`
2. `<exe-dir>\bin\`
3. `<AppDataDir>\bin\`

If neither is found on first launch, `tiny-cut` provides a **one-click in-app downloader** (or you can install manually via `winget install Gyan.FFmpeg`).

## Keyboard Shortcuts

| Shortcut | Action |
| --- | --- |
| `Space` | Play / Pause |
| `←` / `→` | Seek ±1 second |
| `Ctrl + ←` / `→` | Step ±1 frame (while paused) |
| `Shift + ←` / `→` | Seek ±5 seconds |
| `↑` / `↓` | Volume ±5% |
| `Ctrl + ↑` / `↓` | Playback speed (`0.5x` – `4.0x`) |
| `S` or `Ctrl + K` | Split clip at playhead |
| `Q` / `W` | Ripple-trim left / right of playhead |
| `Delete` / `Backspace` / `D` | Delete selected clip(s) |
| `Ctrl + Wheel` | Zoom timeline at cursor |
| `F` | Fit entire timeline to window |
| `Shift + S` | Save full-resolution frame snapshot |
| `Ctrl + Z` / `Ctrl + Y` | Undo / Redo (100 steps) |
| `Ctrl + S` / `Ctrl + O` | Save / Open `.tinycut.json` project |
| `Ctrl + E` / `Ctrl + ,` | Open Export / Settings panel |

## Development

### Prerequisites

- **OS**: Windows 10 / 11 (`x64`)
- **Go**: `1.27+` (managed via `go.mod`)
- **Quality Tools**: `gopls`, `golangci-lint` (v2)
- **Media Engine**: `ffmpeg` and `ffprobe` in `PATH` (or alongside the binary)

### Build, Test & Package

All build, quality, and packaging workflows are implemented in pure Go under `scripts/ctl`:

```powershell
# Enable local Git hooks (once after clone)
git config core.hooksPath .githooks

# Build binary -> out/bin/tiny-cut.exe
go run ./scripts/ctl build

# Run tests with coverage -> out/coverage/coverage.out
go run ./scripts/ctl test

# Run the unified Quality Gate (format, mod, vet, lsp, lint, test, build, version)
go run ./scripts/ctl quality

# Package standalone EXE, portable ZIP, and SHA256SUMS.txt -> out/dist/
go run ./scripts/ctl pack
```

## Documentation

- [Product Requirements](docs/requirements.md)
- [Architecture & Core File Map](docs/architecture.md)
- [Quality & LSP Contract](docs/quality.md)
- [Implementation Slices](docs/tasks/tiny-cut-v1.md)
