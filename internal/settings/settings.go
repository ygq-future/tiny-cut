package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tiny-cut/internal/i18n"
	"tiny-cut/internal/ui/theme"
)

const (
	fileName = "settings.json"
	// MaxRecentProjects caps the persisted recent project path history.
	MaxRecentProjects = 10
)

// ExportDirPolicy controls the default destination directory when exporting.
type ExportDirPolicy string

const (
	ExportDirSource ExportDirPolicy = "source"
	ExportDirLast   ExportDirPolicy = "last"
)

// AfterExportAction controls what happens automatically after a successful export.
type AfterExportAction string

const (
	AfterExportNone   AfterExportAction = "none"
	AfterExportReveal AfterExportAction = "reveal"
	AfterExportPlay   AfterExportAction = "play"
)

// Settings holds persistent user preferences stored in <AppDataDir>\settings.json.
type Settings struct {
	Theme            theme.Mode        `json:"theme"`
	Language         i18n.Language     `json:"language"`
	ClearCacheOnExit bool              `json:"clear_cache_on_exit"`
	CloseToTray      bool              `json:"close_to_tray"`
	AutoCheckUpdates bool              `json:"auto_check_updates"`
	DefaultExportDir ExportDirPolicy   `json:"default_export_dir"`
	AfterExport      AfterExportAction `json:"after_export"`
	LastExportDir    string            `json:"last_export_dir,omitempty"`
	RecentProjects   []string          `json:"recent_projects,omitempty"`
	InspectorOpen    bool              `json:"inspector_open"`
}

// Default returns the canonical default settings.
func Default() Settings {
	return Settings{
		Theme:            theme.ModeDark,
		Language:         i18n.LangAuto,
		ClearCacheOnExit: false,
		CloseToTray:      false,
		AutoCheckUpdates: true,
		DefaultExportDir: ExportDirSource,
		AfterExport:      AfterExportReveal,
		InspectorOpen:    true,
	}
}

// Normalize replaces any empty or unrecognized enum fields with canonical defaults.
func Normalize(s Settings) Settings {
	s.Theme = theme.NormalizeMode(s.Theme)
	s.Language = i18n.NormalizeLanguage(s.Language)

	switch ExportDirPolicy(strings.ToLower(strings.TrimSpace(string(s.DefaultExportDir)))) {
	case ExportDirSource:
		s.DefaultExportDir = ExportDirSource
	case ExportDirLast:
		s.DefaultExportDir = ExportDirLast
	default:
		s.DefaultExportDir = ExportDirSource
	}

	switch AfterExportAction(strings.ToLower(strings.TrimSpace(string(s.AfterExport)))) {
	case AfterExportNone:
		s.AfterExport = AfterExportNone
	case AfterExportReveal:
		s.AfterExport = AfterExportReveal
	case AfterExportPlay:
		s.AfterExport = AfterExportPlay
	default:
		s.AfterExport = AfterExportReveal
	}

	s.LastExportDir = strings.TrimSpace(s.LastExportDir)
	s.RecentProjects = normalizeRecentProjects(s.RecentProjects)

	return s
}

func normalizeRecentPathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(trimmed)))
}

func normalizeRecentProjects(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(list), MaxRecentProjects))
	seen := make(map[string]struct{}, len(list))
	for _, raw := range list {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		key := normalizeRecentPathKey(cleaned)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cleaned)
		if len(out) >= MaxRecentProjects {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RecordRecentProject prepends path to list, deduplicating case/slash-insensitively and capping at MaxRecentProjects.
func RecordRecentProject(list []string, path string) []string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return normalizeRecentProjects(list)
	}
	combined := make([]string, 0, len(list)+1)
	combined = append(combined, filepath.Clean(trimmed))
	combined = append(combined, list...)
	return normalizeRecentProjects(combined)
}

// RemoveRecentProject removes any entry matching path (case/slash-insensitively) from list.
func RemoveRecentProject(list []string, path string) []string {
	targetKey := normalizeRecentPathKey(path)
	if targetKey == "" {
		return normalizeRecentProjects(list)
	}
	out := make([]string, 0, len(list))
	for _, raw := range list {
		if normalizeRecentPathKey(raw) == targetKey {
			continue
		}
		out = append(out, raw)
	}
	return normalizeRecentProjects(out)
}

// FilePath returns the canonical settings.json path inside dataRoot.
func FilePath(dataRoot string) string {
	return filepath.Join(filepath.Clean(dataRoot), fileName)
}

// Load reads and normalizes settings from path.
// If the file does not exist, Default() and a nil error are returned.
// If the file is unreadable or contains invalid JSON, Default() and the error are returned.
func Load(path string) (Settings, error) {
	if path == "" {
		return Default(), errors.New("settings path is empty")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return Default(), fmt.Errorf("read settings %q: %w", path, err)
	}

	s := Default()
	if err := json.Unmarshal(data, &s); err != nil {
		return Default(), fmt.Errorf("parse settings %q: %w", path, err)
	}
	return Normalize(s), nil
}

// Save atomically writes normalized settings to path via a sibling temporary file and rename.
func Save(path string, s Settings) error {
	if path == "" {
		return errors.New("settings path is empty")
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create settings directory %q: %w", dir, err)
	}

	normalized := Normalize(s)
	payload, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal settings: %w", err)
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(dir, "settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(payload); err != nil {
		return fmt.Errorf("write temporary settings file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temporary settings file: %w", err)
	}

	_ = os.Remove(path)
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace settings file %q: %w", path, err)
	}

	success = true
	return nil
}

// DirSize returns the total byte size of all regular files under dir.
// If dir does not exist, it returns 0, nil.
func DirSize(dir string) (int64, error) {
	if dir == "" {
		return 0, nil
	}
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

// ClearDir removes all entries inside dir while keeping dir itself intact.
func ClearDir(dir string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read directory %q: %w", dir, err)
	}
	for _, entry := range entries {
		target := filepath.Join(dir, entry.Name())
		if err := os.RemoveAll(target); err != nil {
			return fmt.Errorf("remove %q: %w", target, err)
		}
	}
	return nil
}
