package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateVersionParity(t *testing.T) {
	if err := validateVersionParity("0.1.0", ""); err != nil {
		t.Fatalf("expected valid canonical version, got error: %v", err)
	}
	if err := validateVersionParity("0.1.0", "v0.1.0"); err != nil {
		t.Fatalf("expected matching release tag, got error: %v", err)
	}
	if err := validateVersionParity("0.1.0", "v0.2.0"); err == nil {
		t.Fatal("expected mismatch error for differing RELEASE_TAG")
	}
	if err := validateVersionParity("invalid", ""); err == nil {
		t.Fatal("expected error for non-semver VERSION")
	}
}

func TestValidateCommitMessage(t *testing.T) {
	valid := []string{
		"chore: bootstrap project skeleton and quality gate\n",
		"feat(timeline): add single-key ripple trim\n\nDetailed body line.\n",
		"fix!: normalize VFR timestamps on export\n# git comment line\n",
		"Merge branch 'main' into feat/preview\n",
		"Revert \"feat: add clip split\"\n",
	}
	for _, msg := range valid {
		if err := validateCommitMessage(msg); err != nil {
			t.Errorf("expected valid commit message %q, got error: %v", msg, err)
		}
	}

	invalid := []string{
		"",
		"# only comments\n",
		"updated stuff\n",
		"unknown: not an allowed type\n",
		"feat: missing blank line\nsecond line immediately\n",
	}
	for _, msg := range invalid {
		if err := validateCommitMessage(msg); err == nil {
			t.Errorf("expected invalid commit message %q to fail", msg)
		}
	}
}

func TestWritePortableZip(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "tiny-cut.exe")
	if err := os.WriteFile(fakeBin, []byte("stub-binary"), 0o600); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	archivePath := filepath.Join(tmp, "tiny-cut-portable.zip")
	if err := writePortableZip(archivePath, fakeBin); err != nil {
		t.Fatalf("writePortableZip failed: %v", err)
	}

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatalf("open portable zip: %v", err)
	}
	defer func() {
		_ = zr.Close()
	}()

	found := make(map[string]bool, len(zr.File))
	for _, f := range zr.File {
		found[f.Name] = true
	}
	if !found["tiny-cut.exe"] {
		t.Error("portable zip missing tiny-cut.exe")
	}
	if !found["portable"] {
		t.Error("portable zip missing portable marker file")
	}
}

func TestBuildLDFlags(t *testing.T) {
	if got, want := buildLDFlags("0.1.0", "windows"), "-H=windowsgui -X tiny-cut/internal/app.Version=0.1.0"; got != want {
		t.Errorf("windows ldflags = %q, want %q", got, want)
	}
	if got, want := buildLDFlags("0.1.0", "linux"), "-X tiny-cut/internal/app.Version=0.1.0"; got != want {
		t.Errorf("linux ldflags = %q, want %q", got, want)
	}
}

func TestWriteSHA256Sums(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "tiny-cut-v0.1.0-windows-amd64.exe")
	bPath := filepath.Join(dir, "tiny-cut-v0.1.0-windows-amd64-portable.zip")
	if err := os.WriteFile(aPath, []byte("exe-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("zip-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	if err := writeSHA256Sums(sumsPath, aPath, bPath); err != nil {
		t.Fatalf("writeSHA256Sums failed: %v", err)
	}

	raw, err := os.ReadFile(sumsPath)
	if err != nil {
		t.Fatal(err)
	}
	sumA := sha256.Sum256([]byte("exe-payload"))
	sumB := sha256.Sum256([]byte("zip-payload"))
	want := hex.EncodeToString(sumA[:]) + "  tiny-cut-v0.1.0-windows-amd64.exe\n" +
		hex.EncodeToString(sumB[:]) + "  tiny-cut-v0.1.0-windows-amd64-portable.zip\n"
	if strings.ReplaceAll(string(raw), "\r\n", "\n") != want {
		t.Fatalf("SHA256SUMS.txt mismatch:\ngot:\n%s\nwant:\n%s", string(raw), want)
	}
}
