# Quality Contract & Gate (`tiny-cut`)

## Canonical Quality Gate Command

```powershell
go run ./scripts/ctl quality
```

Single-stage execution (for fast iteration):

```powershell
go run ./scripts/ctl quality --stage <format|mod|vet|lsp|lint|test|build|version>
```

Output follows **quiet-on-success** hygiene: passing stages print one-line `[PASS]` markers; any failure (or `--verbose`) dumps full captured `stdout`/`stderr` and exits nonzero.

---

## Prerequisites & Pinned Toolchain

- **Go**: `go.mod` (`1.27.x`, auto-managed via Go toolchain directive)
- **gopls**: `v0.23.0` (local LSP batch analyzer)
- **golangci-lint**: `v2.15.0` (configured via `.golangci.yml` v2 schema)
- **Local Git Hooks Activation** (after fresh clone):
  ```powershell
  git config core.hooksPath .githooks
  ```

### Version Selection Evidence (Web Search Recorded: 2026-11-25)

| Tool / Dependency | Host Installed | Latest Stable (Verified) | Primary Source | Selection & Retention Basis |
| :--- | :--- | :--- | :--- | :--- |
| `github.com/egoist/mygo` | `v0.10.0` | `v0.10.0` | https://github.com/egoist/mygo/releases | Latest stable pure-Go desktop UI framework with Windows D3D11 + Media Foundation `ui/video`. |
| `golangci-lint` | `v2.15.0` | `v2.15.0` (Oct 2026) | https://github.com/golangci/golangci-lint/releases | Latest stable v2 release compiled with `go1.27.4` for full export-data v5 compatibility. |
| `gopls` | `v0.23.0` | `v0.24.0` (Oct 2026) | https://github.com/golang/tools/releases?q=gopls | Retained host-installed `v0.23.0` for local/CI parity; `v0.24.0` available as future upgrade. |

---

## Capability Coverage Matrix

| Capability | Provider / Config | Command / Task | Scope | Enforcement Phase / Severity | Status / Evidence |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Formatting check | `gofmt -l` | `ctl quality --stage format` | All owned `*.go` files | Pre-commit & CI / Error (non-mutating) | Verified |
| Dependency / manifest consistency | `go mod verify` + `go mod tidy -diff` | `ctl quality --stage mod` | `go.mod`, `go.sum` | Pre-commit & CI / Error (non-mutating) | Verified |
| Syntax / compile / type check | Go compiler (`go build`, `go vet`) | `ctl quality --stage vet`, `build` | `./...`, `./cmd/tiny-cut` | Pre-commit & CI / Error | Verified |
| Language server (LSP) batch diagnostics | `gopls check -severity=hint` | `ctl quality --stage lsp` | All owned `*.go` files | Pre-commit & CI / Error on any warning/info/hint | Verified |
| Lint / static analysis / unused / deprecated | `golangci-lint v2` (`.golangci.yml`) + `staticcheck` (`SA1019` etc.) | `ctl quality --stage lint` | `./...` | Pre-commit & CI / Error | Verified |
| Tests | `go test -count=1 -coverprofile=out/coverage/coverage.out` | `ctl quality --stage test` | `./...` | Pre-commit & CI / Error | Verified (bootstrap smoke tests; product tests added per slice) |
| Build validation | `go build -o out/bin/tiny-cut.exe` | `ctl quality --stage build` | `./cmd/tiny-cut` | Pre-commit & CI / Error | Verified |
| Application version consistency | `VERSION` SSOT + `ctl` `--version` & `RELEASE_TAG` check | `ctl quality --stage version` | `VERSION`, binary, `RELEASE_TAG` | Pre-commit & Release CI / Error | Verified |
| Commit message validation | `ctl commit-msg` / `commit-range` (Conventional Commits) | `.githooks/commit-msg` & CI PR job | Commit message / PR range | Commit-msg hook & CI / Error | Verified locally; remote CI pending |
| Git hooks | `.githooks/pre-commit`, `.githooks/commit-msg` | `core.hooksPath=.githooks` | Local commits | Local commit | Verified locally |
| CI Quality Gate | `.github/workflows/ci.yml`, `release.yml` | `go run ./scripts/ctl quality` | `windows-latest` | Push/PR/Tag | Configured; remote execution pending push |

---

## Diagnostic Limits & Historical Debt Policy

- **Zero-Suppression Policy**: Never disable linters with `//nolint`, bypass hooks with `--no-verify`, or lower `gopls` severity below `hint`.
- **Historical Debt**: Greenfield repository starts at zero diagnostics. Any future unavoidable compatibility exception must be narrowly scoped with reason, owner, and removal condition documented here.
- **Bootstrap Test Note**: Initial smoke tests verify `internal/app` metadata and `scripts/ctl` validators; every vertical slice in `docs/tasks/tiny-cut-v1.md` must add real seam-level behavioral tests before completion.
