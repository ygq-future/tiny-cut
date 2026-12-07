# tiny-cut Architecture

`tiny-cut` is a Windows x64 single-track video trimming and concatenation desktop application built in pure Go (`github.com/egoist/mygo` native Direct3D 11 GPU UI + `ui/video` Media Foundation) backed by external `ffmpeg` / `ffprobe`.

## Repository Topology

```text
tiny-cut/
├── cmd/tiny-cut/        # Executable entrypoint (flags, version output, MyGo app bootstrap)
├── internal/
│   └── app/             # Application metadata, version SSOT injection & hollow lifecycle stub
├── scripts/ctl/         # Native Go root runner (build, test, quality, pack, commit validation)
├── docs/
│   ├── requirements.md  # Product requirements & UX specification
│   ├── architecture.md  # This document: boundaries & invariants
│   ├── quality.md       # Unified Quality & LSP Gate contract
│   ├── adr/             # Architecture Decision Records
│   └── tasks/           # Vertical implementation slices
├── .githooks/           # Local Git hook shims (pre-commit, commit-msg)
├── .github/             # CI & Release workflows + release-note template
├── out/                 # [GITIGNORED] Single output root (bin/, coverage/, dist/)
└── VERSION              # Canonical application version SSOT
```

## Planned Module Boundaries (Future Slices)

As vertical slices in [docs/tasks/tiny-cut-v1.md](tasks/tiny-cut-v1.md) are implemented, business packages will live under `internal/` with strict unidirectional dependencies:

- `internal/settings`: Persistent user preferences (`<AppDataDir>\settings.json`) with atomic writes (theme mode, language, cache policy, auto update check, default export directory & post-export action).
- `internal/i18n`: Strongly-typed localization keys (`zh-CN`, `en-US`, system auto-detect) enforced as SSOT with test-verified key parity.
- `internal/applog`: Size-based rolling diagnostic log writer (`tiny-cut.log` + backups), fatal crash output capture (`runtime/debug.SetCrashOutput` archived as `crash-*.log`), dirty-exit detection, panic recovery, and UI-thread freeze watchdog under `<AppDataDir>\logs\`.
- `internal/updater`: Pure-Go GitHub Releases (`ygq-future/tiny-cut`) SemVer update checker, SHA-256 checksum & PE/`--version` verifier, and atomic in-place `.exe` swap + relaunch handoff for both standard and portable distributions.
- `internal/media`: FFmpeg/ffprobe discovery (`PATH` -> `<exe-dir>\bin\` -> `<AppDataDir>\bin\`) & built-in one-click essentials downloader, `ffprobe` inspection, VFR/compatibility diagnosis, thumbnail/filmstrip/audio-waveform extraction, full-resolution frame snapshot capture, remux/CFR preprocessing, and single-standard anti-freeze export pipeline.
- `internal/timeline`: Single magnetic timeline domain model, In/Out trim, split, ripple trim, reorder, and 100-step undo/redo state machine.
- `internal/project`: Lightweight `.tinycut.json` serialization and debounced atomic `autosave.json` crash recovery.
- `internal/ui`: MyGo native GPU layout (`internal/ui/theme` centralized light/dark tokens & typography, immersive `TitleBarHidden` chrome, settings/about/update panel, left media bin, center `ui/video` preview with full-res snapshot action, bottom `ui.Canvas` timeline with synchronized read-only audio waveform lane and 120–180ms transition animations).

## Core File Map (Quick Navigation)

Use this map to jump directly to the owning file before reading code:

| Area | File | Responsibility |
| --- | --- | --- |
| Localization | `internal/i18n/i18n.go` | `Language`, `Key`, locale resolution, `T` / `Tf` lookup |
| Localization | `internal/i18n/keys.go` | Strongly-typed `Key` constants |
| Localization | `internal/i18n/zh.go`, `en.go` | `zh-CN` and `en-US` string catalogs |
| Timeline Domain | `internal/timeline/timeline.go` | Clips, trim, split/merge, reorder, selection, undo/redo snapshots |
| Timeline Domain | `internal/timeline/viewport.go` | Pixels-per-second zoom, scroll clamping, coordinate transforms |
| Timeline State | `internal/ui/timeline.go` | `TimelineState` struct, queries, media cache hooks, render frame snapshot |
| Timeline State | `internal/ui/timeline_edits.go` | Clip insert/delete/trim/split/merge/reorder, undo/redo, project load |
| Timeline State | `internal/ui/timeline_viewport.go` | Zoom, scroll, fit toggle, auto-follow, scrub, viewport animations |
| Timeline Input | `internal/ui/timeline_hittest.go` | Track lane geometry, clip/split hit-testing, reorder slot math, cursor shape |
| Timeline Input | `internal/ui/timeline_gestures.go` | Canvas pointer down/move/up, wheel scroll/zoom, gesture cancellation |
| Timeline Input | `internal/ui/timeline_drag_scroll.go` | Media drag-and-drop, edge auto-scroll, horizontal scrollbar gestures |
| Timeline View | `internal/ui/timeline_view.go` | Top-level `RenderTimeline`, toolbar, FPS control, scrollbar |
| Timeline View | `internal/ui/timeline_view_canvas.go` | Canvas static/dynamic layers, ruler, clip blocks, empty state |
| Timeline View | `internal/ui/timeline_view_overlays.go` | Trim/floating HUD, split point markers/hover, context menu |
| Timeline View | `internal/ui/timeline_view_media.go` | Filmstrip tiles, audio half-waveform, clip header badges |
| Inspector | `internal/ui/inspector.go` | Inspector snapshot collection, pane/header layout, shared card primitives |
| Inspector | `internal/ui/inspector_cards.go` | Preview, clip, media, export, and shortcut cards + formatters |
| Shell & Preview | `internal/ui/shell.go`, `shell_view.go` | Top-level app shell state, keyboard shortcuts, layout composition |
| Shell & Preview | `internal/ui/preview.go` | `ui/video` playback, scrubbing sync, snapshot capture |
| Theme | `internal/ui/theme/theme.go` | Centralized light/dark monochrome palette, typography, spacing, radii |

## Core Invariants

1. **Pure Go / Zero Foreign Runtimes**: Application code, build orchestration, quality checks, and packaging all run strictly on the Go toolchain (`CGO_ENABLED=0` compatible).
2. **Single Artifact Root (`out/`)**: All binaries (`out/bin/`), coverage profiles (`out/coverage/`), and release archives (`out/dist/`) are routed into `out/`.
3. **Version SSOT**: Root `VERSION` is the single source of truth; `scripts/ctl` injects it into `tiny-cut/internal/app.Version` via `-ldflags` and enforces `RELEASE_TAG` parity.
4. **Anti-Freeze Guarantee**: Export defaults to a single canonical CFR H.264 + 48kHz Stereo AAC MP4 pipeline with automatic hardware encoder selection (`h264_nvenc` -> `h264_qsv` -> `h264_amf` -> `libx264`), reserving stream-copy concat strictly for verified identical-spec CFR clips.
5. **Dual Distribution & Portable Data Isolation**: Release packaging emits a standalone executable (`tiny-cut-v<ver>-windows-amd64.exe`), a portable archive (`tiny-cut-v<ver>-windows-amd64-portable.zip` containing `tiny-cut.exe` + a `portable` marker file), and `SHA256SUMS.txt`. When a sibling `portable` marker exists next to the executable, all runtime state (`settings.json`, `autosave.json`, `cache/`, `bin/`, `logs/`) is isolated under `<exe-dir>\data\` instead of `%LOCALAPPDATA%\tiny-cut\`.
6. **UI Tokens, Monochrome Aesthetic & i18n SSOT**: All colors, typography, spacing, radii, animation durations, and user-facing strings live centrally in `internal/ui/theme` and `internal/i18n`. Hardcoded hex colors or raw UI text literals in feature views are forbidden. The entire UI follows a strict shadcn-style monochrome (black/white/neutral zinc) palette—all primary button highlights, active states, focus rings, and selections must remain strictly monochrome with zero blue or saturated accent hues.
