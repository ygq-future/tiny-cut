# AGENTS.md

`tiny-cut` is a lightweight Windows x64 single-track video trimmer and concatenator built with pure Go (`github.com/egoist/mygo` native GPU UI + `ui/video` Media Foundation) and external `ffmpeg` / `ffprobe`.

## Canonical Commands
- Sync Dependencies: `go mod download`
- Build Binary: `go run ./scripts/ctl build` (outputs to `out/bin/tiny-cut.exe`)
- Run Tests: `go run ./scripts/ctl test` (coverage written to `out/coverage/coverage.out`)
- Single Package Test: `go test -count=1 ./internal/<pkg>`
- Single Quality Stage: `go run ./scripts/ctl quality --stage <format|mod|vet|lsp|lint|test|build|version>`
- Package Release Zip: `go run ./scripts/ctl pack` (outputs to `out/dist/`)
- **Unified Quality Gate**: `go run ./scripts/ctl quality`

## Repository Topology & Hard Invariants
- **Root Markdown Policy**: Keep ONLY `README.md` and `AGENTS.md` at the repository root. Place all requirements, architecture, quality, ADR, and task docs strictly under `docs/` (`docs/requirements.md`, `docs/architecture.md`, `docs/quality.md`, `docs/adr/`, `docs/tasks/`). Never create hidden planning dot-directories.
- **Unified `out/` Artifact Root**: Route ALL binaries (`out/bin/`), coverage (`out/coverage/`), and release archives (`out/dist/`) strictly inside `out/`. Never run bare `go build` dropping executables at the root.
- **Zero Foreign Runtimes**: All build, quality, packaging, and commit-validation automation stays in pure Go (`scripts/ctl/`). Never introduce Node, Python, or per-subdirectory `.ps1`/`.bat`/`.sh` scripts.
- **Version SSOT**: Root `VERSION` is the single source of truth; build injects it via `-ldflags` into `tiny-cut/internal/app.Version` and `ctl quality --stage version` enforces parity.
- **UI Tokens, Monochrome Aesthetic & i18n SSOT**: Never hardcode hex colors, typography, spacing, animation durations, or raw user-facing text in feature views. Always consume centralized constants from `internal/ui/theme` and strongly-typed keys from `internal/i18n`. **Strict shadcn-style Monochrome Rule**: All primary highlights, active button states, focus rings, switches, and selections MUST be strictly monochrome black/white/neutral zinc (never blue or saturated brand colors); enforced by `TestMonochromeAccentConstraint`.

## Code Retrieval (XERJ)
- XERJ prefix: `"tcut"`
- **Module Navigation**: Before reading source files across a feature, check the Core File Map in [docs/architecture.md](docs/architecture.md) to jump straight to the owning file.
- **Targeted Reading for Large Files (>500 lines)**: Never read large `.go` files end-to-end in 700–800 line chunks. First use a bare `read` (declarations skeleton) or `xerj_def` / `grep` to locate the target symbol and line range, then read only the specific function/block needed.

## Coding & Completion Gate
- Write behavioral tests at public interfaces/seams for every new slice or bug fix.
- During iteration, run narrow checks (`go test -count=1 ./internal/<pkg>` or `go run ./scripts/ctl quality --stage <name>`) instead of repeating the full Quality Gate after every edit. Run `go run ./scripts/ctl quality` **once** on the final tree before handoff (or let the `pre-commit` hook run it once during commit—do not run it manually right before `git commit` if `pre-commit` already enforces the full gate). See [docs/quality.md](docs/quality.md) for the full coverage matrix and debt policy.
- Re-sync XERJ (`xerj autoindex . --prefix tcut --no-graph --code-analyzer code --yes`) after edits and execute `post-impl` convergence before yielding. Never suppress diagnostics or use `--no-verify`.
