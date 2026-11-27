package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	portableMarkerName = "portable"
	portableDataDir    = "data"
	cacheSubdir        = "cache"
	binSubdir          = "bin"
	logsSubdir         = "logs"
)

// DataPaths holds the resolved runtime directories for tiny-cut.
type DataPaths struct {
	Root     string
	CacheDir string
	BinDir   string
	LogsDir  string
	ExeDir   string
	Portable bool
}

// ResolveDataPaths determines the runtime data root from the executable path and
// LOCALAPPDATA value. If a sibling "portable" marker exists next to exePath,
// all data is isolated under <exe-dir>\data; otherwise %LOCALAPPDATA%\tiny-cut is used.
func ResolveDataPaths(exePath, localAppData string) (DataPaths, error) {
	if exePath == "" {
		return DataPaths{}, errors.New("executable path is empty")
	}

	exeDir := filepath.Dir(filepath.Clean(exePath))
	markerPath := filepath.Join(exeDir, portableMarkerName)

	var root string
	var portable bool

	if _, err := os.Stat(markerPath); err == nil {
		portable = true
		root = filepath.Join(exeDir, portableDataDir)
	} else {
		if localAppData == "" {
			userCfg, cfgErr := os.UserConfigDir()
			if cfgErr != nil || userCfg == "" {
				return DataPaths{}, errors.New("LOCALAPPDATA is not set and user config directory is unavailable")
			}
			localAppData = userCfg
		}
		root = filepath.Join(filepath.Clean(localAppData), Name)
	}

	return DataPaths{
		Root:     root,
		CacheDir: filepath.Join(root, cacheSubdir),
		BinDir:   filepath.Join(root, binSubdir),
		LogsDir:  filepath.Join(root, logsSubdir),
		ExeDir:   exeDir,
		Portable: portable,
	}, nil
}

// ResolveCurrentDataPaths resolves DataPaths for the running executable.
func ResolveCurrentDataPaths() (DataPaths, error) {
	exePath, err := os.Executable()
	if err != nil {
		return DataPaths{}, fmt.Errorf("resolve executable path: %w", err)
	}
	return ResolveDataPaths(exePath, os.Getenv("LOCALAPPDATA"))
}

// EnsureDirs creates Root, CacheDir, BinDir, and LogsDir if they do not already exist.
func (p DataPaths) EnsureDirs() error {
	for _, dir := range []string{p.Root, p.CacheDir, p.BinDir, p.LogsDir} {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %q: %w", dir, err)
		}
	}
	return nil
}
