# tiny-cut

A lightweight, clean, anti-freeze single-track video trimmer and concatenator for Windows x64, built with pure Go (`github.com/egoist/mygo` native GPU UI) and FFmpeg.

## Prerequisites

- **OS**: Windows 10 / 11 (x64)
- **Toolchain**: Go `1.27+` (`go.mod` managed), `gopls`, `golangci-lint` (v2)
- **Media Engine**: `ffmpeg` and `ffprobe` available in `PATH` (or alongside the binary)

## Quickstart

```powershell
# Enable local Git hooks (once after clone)
git config core.hooksPath .githooks

# Build binary into out/bin/tiny-cut.exe
go run ./scripts/ctl build

# Run unit tests with coverage into out/coverage/coverage.out
go run ./scripts/ctl test

# Run the unified Quality & LSP Gate
go run ./scripts/ctl quality
```

## Documentation

- Product Requirements: [docs/requirements.md](docs/requirements.md)
- Architecture & Invariants: [docs/architecture.md](docs/architecture.md)
- Quality & LSP Contract: [docs/quality.md](docs/quality.md)
- Implementation Slices: [docs/tasks/tiny-cut-v1.md](docs/tasks/tiny-cut-v1.md)
