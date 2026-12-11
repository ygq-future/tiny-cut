package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tiny-cut/internal/media"
)

const (
	// FormatVersion is the current tiny-cut project JSON schema version.
	FormatVersion = 1
	// FileExtension is the canonical lightweight project file extension.
	FileExtension = ".tinycut.json"
	// AutosaveFileName is the crash-recovery session file stored under AppDataRoot.
	AutosaveFileName = "autosave.json"
	// DefaultAutosaveDebounce is the debounce delay before writing autosave.json.
	DefaultAutosaveDebounce = 500 * time.Millisecond
)

var (
	// ErrInvalidFormat indicates malformed JSON or missing required project fields.
	ErrInvalidFormat = errors.New("invalid tiny-cut project format")
	// ErrUnsupportedVersion indicates a project file written by a newer unsupported schema version.
	ErrUnsupportedVersion = errors.New("unsupported tiny-cut project version")
	// ErrAssetNotFound indicates the target asset ID is absent from the project document.
	ErrAssetNotFound = errors.New("project asset not found")
	// ErrDuplicateAssetPath indicates another asset in the project already references that file path.
	ErrDuplicateAssetPath = errors.New("duplicate project asset path")
	// ErrMissingFile indicates the referenced media file does not exist or is a directory.
	ErrMissingFile = errors.New("media file does not exist")
)

// Document is the lightweight JSON representation of a tiny-cut project or autosave session.
type Document struct {
	Version          int        `json:"version"`
	TargetFPS        int        `json:"target_fps,omitempty"`
	PlayheadNS       int64      `json:"playhead_ns"`
	ZoomPPS          float64    `json:"zoom_pps,omitempty"`
	ScrollX          float64    `json:"scroll_x,omitempty"`
	Volume           *float64   `json:"volume,omitempty"`
	Muted            bool       `json:"muted,omitempty"`
	PlaybackRate     float64    `json:"playback_rate,omitempty"`
	Playing          bool       `json:"playing,omitempty"`
	PreviewMode      string     `json:"preview_mode,omitempty"`
	ActiveAssetID    string     `json:"active_asset_id,omitempty"`
	AssetPosNS       int64      `json:"asset_pos_ns,omitempty"`
	Assets           []AssetRef `json:"assets"`
	Clips            []ClipRef  `json:"clips"`
	ClearCacheOnExit *bool      `json:"clear_cache_on_exit,omitempty"`
	ExportCount      int        `json:"export_count,omitempty"`
	SavedAt          time.Time  `json:"saved_at,omitzero"`
	ProjectPath      string     `json:"project_path,omitempty"`
	Dirty            bool       `json:"dirty,omitempty"`
}

// AssetRef stores lightweight source and preprocessing cache references for a media pool item.
type AssetRef struct {
	ID               string `json:"id"`
	Path             string `json:"path"`
	Name             string `json:"name,omitempty"`
	DurationNS       int64  `json:"duration_ns,omitempty"`
	PreprocessedPath string `json:"preprocessed_path,omitempty"`
	PreprocessMode   string `json:"preprocess_mode,omitempty"`
}

// ClipRef stores lightweight timeline ordering and non-destructive In/Out cut points.
type ClipRef struct {
	ID               string `json:"id,omitempty"`
	AssetID          string `json:"asset_id"`
	Name             string `json:"name,omitempty"`
	SourceDurationNS int64  `json:"source_duration_ns"`
	SourceInNS       int64  `json:"source_in_ns"`
	SourceOutNS      int64  `json:"source_out_ns"`
}

// AssetFileStatus reports whether an asset's source and preprocessed cache files exist on disk.
type AssetFileStatus struct {
	AssetID          string
	Path             string
	SourceExists     bool
	PreprocessedPath string
	CacheExists      bool
}

// AutosavePath returns the canonical autosave.json path inside dataRoot.
func AutosavePath(dataRoot string) string {
	if strings.TrimSpace(dataRoot) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(dataRoot), AutosaveFileName)
}

// IsProjectFile reports whether path uses the canonical .tinycut.json extension.
func IsProjectFile(path string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(path)), FileExtension)
}

// EnsureProjectExtension ensures path ends with .tinycut.json when non-empty.
func EnsureProjectExtension(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, FileExtension) {
		return trimmed
	}
	if strings.HasSuffix(lower, ".tinycut") {
		return trimmed + ".json"
	}
	return trimmed + FileExtension
}

// DisplayName returns the base filename of a project path, or "" if empty.
func DisplayName(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	return filepath.Base(trimmed)
}

// ClearsCacheOnExit reports whether this project requests cache cleanup on application exit.
// Projects default to keeping their preprocessing cache; a project that has exported
// successfully always retains it.
func (d Document) ClearsCacheOnExit() bool {
	if d.HasExported() {
		return false
	}
	return d.ClearCacheOnExit != nil && *d.ClearCacheOnExit
}

// SetClearCacheOnExit stores the per-project cache cleanup preference.
func (d *Document) SetClearCacheOnExit(on bool) {
	v := on
	d.ClearCacheOnExit = &v
}

// HasExported reports whether this project has completed at least one successful export.
func (d Document) HasExported() bool {
	return d.ExportCount > 0
}

// RecordExportSuccess increments the project export count and keeps this project's cache on exit.
func (d *Document) RecordExportSuccess() {
	d.ExportCount++
	d.SetClearCacheOnExit(false)
}

// Clone returns a deep copy of Document.
func (d Document) Clone() Document {
	cp := d
	if d.Volume != nil {
		v := *d.Volume
		cp.Volume = &v
	}
	if d.ClearCacheOnExit != nil {
		v := *d.ClearCacheOnExit
		cp.ClearCacheOnExit = &v
	}
	if d.Assets != nil {
		cp.Assets = make([]AssetRef, len(d.Assets))
		copy(cp.Assets, d.Assets)
	}
	if d.Clips != nil {
		cp.Clips = make([]ClipRef, len(d.Clips))
		copy(cp.Clips, d.Clips)
	}
	return cp
}

// HasContent reports whether the document contains at least one asset or clip.
func (d Document) HasContent() bool {
	return len(d.Assets) > 0 || len(d.Clips) > 0
}

// ShouldAutosave reports whether the document holds workspace content or dirty project edits worth preserving for crash recovery.
func (d Document) ShouldAutosave() bool {
	return d.HasContent() || (strings.TrimSpace(d.ProjectPath) != "" && d.Dirty)
}

// Save atomically writes doc as indented JSON to path via a sibling temporary file and rename.
func Save(path string, doc Document) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return errors.New("project path is empty")
	}

	normalized := normalizeDocument(doc)
	normalized.Version = FormatVersion

	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create project directory %q: %w", dir, err)
	}

	payload, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal project: %w", err)
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(dir, ".tinycut-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary project file: %w", err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		if !success {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(payload); err != nil {
		return fmt.Errorf("write temporary project file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("sync temporary project file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temporary project file: %w", err)
	}

	if err := os.Rename(tmpPath, trimmed); err != nil {
		return fmt.Errorf("replace project file %q: %w", trimmed, err)
	}

	success = true
	return nil
}

// SaveProjectFile saves a user-facing .tinycut.json file without autosave-only session metadata.
func SaveProjectFile(path string, doc Document) error {
	target := EnsureProjectExtension(path)
	if target == "" {
		return errors.New("project path is empty")
	}
	cleanDoc := doc.Clone()
	cleanDoc.ProjectPath = ""
	cleanDoc.Dirty = false
	if cleanDoc.SavedAt.IsZero() {
		cleanDoc.SavedAt = time.Now().UTC()
	}
	return Save(target, cleanDoc)
}

// Load reads, parses, and validates a tiny-cut project or autosave JSON file.
func Load(path string) (Document, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return Document{}, errors.New("project path is empty")
	}

	data, err := os.ReadFile(trimmed)
	if err != nil {
		return Document{}, fmt.Errorf("read project %q: %w", trimmed, err)
	}

	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return Document{}, fmt.Errorf("%w: %w", ErrInvalidFormat, err)
	}
	if doc.Version <= 0 {
		return Document{}, fmt.Errorf("%w: missing or invalid version %d", ErrInvalidFormat, doc.Version)
	}
	if doc.Version > FormatVersion {
		return Document{}, fmt.Errorf("%w: version %d (supported <= %d)", ErrUnsupportedVersion, doc.Version, FormatVersion)
	}

	return normalizeDocument(doc), nil
}

func normalizeDocument(doc Document) Document {
	zoomPPS := doc.ZoomPPS
	if math.IsNaN(zoomPPS) || math.IsInf(zoomPPS, 0) || zoomPPS <= 0 {
		zoomPPS = 0
	}
	scrollX := doc.ScrollX
	if math.IsNaN(scrollX) || math.IsInf(scrollX, 0) || scrollX < 0 {
		scrollX = 0
	}

	var volPtr *float64
	if doc.Volume != nil && !math.IsNaN(*doc.Volume) && !math.IsInf(*doc.Volume, 0) {
		v := min(max(*doc.Volume, 0), 1)
		volPtr = &v
	}
	rate := doc.PlaybackRate
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		rate = 0
	} else {
		rate = min(max(rate, 0.5), 4.0)
	}
	previewMode := strings.TrimSpace(doc.PreviewMode)
	activeAssetID := strings.TrimSpace(doc.ActiveAssetID)
	assetPosNS := max(doc.AssetPosNS, 0)
	if previewMode != "asset" || activeAssetID == "" {
		previewMode = ""
		activeAssetID = ""
		assetPosNS = 0
	}

	out := Document{
		Version:          doc.Version,
		TargetFPS:        media.NormalizeTargetFPS(doc.TargetFPS),
		PlayheadNS:       max(doc.PlayheadNS, 0),
		ZoomPPS:          zoomPPS,
		ScrollX:          scrollX,
		Volume:           volPtr,
		Muted:            doc.Muted,
		PlaybackRate:     rate,
		Playing:          doc.Playing,
		PreviewMode:      previewMode,
		ActiveAssetID:    activeAssetID,
		AssetPosNS:       assetPosNS,
		ClearCacheOnExit: doc.ClearCacheOnExit,
		ExportCount:      max(doc.ExportCount, 0),
		SavedAt:          doc.SavedAt,
		ProjectPath:      strings.TrimSpace(doc.ProjectPath),
		Dirty:            doc.Dirty,
	}
	if out.ClearCacheOnExit != nil {
		v := *out.ClearCacheOnExit
		out.ClearCacheOnExit = &v
	}
	if out.ExportCount > 0 {
		out.SetClearCacheOnExit(false)
	}

	assets := make([]AssetRef, 0, len(doc.Assets))
	byID := make(map[string]struct{}, len(doc.Assets))
	byPathKey := make(map[string]struct{}, len(doc.Assets))
	for _, a := range doc.Assets {
		id := strings.TrimSpace(a.ID)
		p := strings.TrimSpace(a.Path)
		if id == "" || p == "" {
			continue
		}
		if _, dup := byID[id]; dup {
			continue
		}
		key := media.NormalizePathKey(p)
		if _, dup := byPathKey[key]; dup {
			continue
		}
		byID[id] = struct{}{}
		byPathKey[key] = struct{}{}

		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = filepath.Base(p)
		}
		assets = append(assets, AssetRef{
			ID:               id,
			Path:             filepath.Clean(p),
			Name:             name,
			DurationNS:       max(a.DurationNS, 0),
			PreprocessedPath: strings.TrimSpace(a.PreprocessedPath),
			PreprocessMode:   strings.TrimSpace(a.PreprocessMode),
		})
	}
	out.Assets = assets

	clips := make([]ClipRef, 0, len(doc.Clips))
	for _, c := range doc.Clips {
		assetID := strings.TrimSpace(c.AssetID)
		if _, ok := byID[assetID]; !ok {
			continue
		}
		srcIn := max(c.SourceInNS, 0)
		srcOut := max(c.SourceOutNS, 0)
		if srcOut <= srcIn {
			continue
		}
		srcDur := max(c.SourceDurationNS, srcOut)
		clips = append(clips, ClipRef{
			ID:               strings.TrimSpace(c.ID),
			AssetID:          assetID,
			Name:             strings.TrimSpace(c.Name),
			SourceDurationNS: srcDur,
			SourceInNS:       srcIn,
			SourceOutNS:      srcOut,
		})
	}
	out.Clips = clips
	if out.ActiveAssetID != "" {
		if _, ok := byID[out.ActiveAssetID]; !ok {
			out.PreviewMode = ""
			out.ActiveAssetID = ""
			out.AssetPosNS = 0
		}
	}
	return out
}

// CheckAssetFiles verifies on-disk availability of each asset's source and optional preprocessed cache.
func CheckAssetFiles(doc Document) []AssetFileStatus {
	statuses := make([]AssetFileStatus, 0, len(doc.Assets))
	for _, a := range doc.Assets {
		statuses = append(statuses, AssetFileStatus{
			AssetID:          a.ID,
			Path:             a.Path,
			SourceExists:     regularFileExists(a.Path),
			PreprocessedPath: a.PreprocessedPath,
			CacheExists:      nonEmptyFileExists(a.PreprocessedPath),
		})
	}
	return statuses
}

// RelocateAsset updates an asset's source path to newPath after verifying the target file exists
// and is not already claimed by another asset in doc.
func RelocateAsset(doc *Document, assetID, newPath string) error {
	if doc == nil {
		return errors.New("project document is nil")
	}
	trimmedPath := strings.TrimSpace(newPath)
	if !regularFileExists(trimmedPath) {
		return fmt.Errorf("%w: %q", ErrMissingFile, trimmedPath)
	}
	cleaned := filepath.Clean(trimmedPath)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	newKey := media.NormalizePathKey(cleaned)

	targetIdx := -1
	for i := range doc.Assets {
		if doc.Assets[i].ID == assetID {
			targetIdx = i
			continue
		}
		if media.NormalizePathKey(doc.Assets[i].Path) == newKey {
			return fmt.Errorf("%w: %q", ErrDuplicateAssetPath, cleaned)
		}
	}
	if targetIdx < 0 {
		return fmt.Errorf("%w: %q", ErrAssetNotFound, assetID)
	}

	newName := filepath.Base(cleaned)
	doc.Assets[targetIdx].Path = cleaned
	doc.Assets[targetIdx].Name = newName
	doc.Assets[targetIdx].PreprocessedPath = ""
	doc.Assets[targetIdx].PreprocessMode = ""

	for i := range doc.Clips {
		if doc.Clips[i].AssetID == assetID {
			doc.Clips[i].Name = newName
		}
	}
	return nil
}

// RemoveAsset removes assetID and all clips referencing it from doc.
func RemoveAsset(doc *Document, assetID string) (removedAsset bool, removedClips int) {
	if doc == nil || strings.TrimSpace(assetID) == "" {
		return false, 0
	}

	keptAssets := make([]AssetRef, 0, len(doc.Assets))
	for _, a := range doc.Assets {
		if a.ID == assetID {
			removedAsset = true
			continue
		}
		keptAssets = append(keptAssets, a)
	}
	doc.Assets = keptAssets

	keptClips := make([]ClipRef, 0, len(doc.Clips))
	for _, c := range doc.Clips {
		if c.AssetID == assetID {
			removedClips++
			continue
		}
		keptClips = append(keptClips, c)
	}
	doc.Clips = keptClips
	return removedAsset, removedClips
}

func regularFileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func nonEmptyFileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}
