package applog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	defaultMaxSizeBytes = 2 * 1024 * 1024 // 2 MiB per log file
	defaultMaxBackups   = 5               // active + 5 rotated files (~12 MiB cap)
)

// RotatingWriter is a thread-safe size-based rolling file writer.
type RotatingWriter struct {
	path       string
	maxSize    int64
	maxBackups int

	mu     sync.Mutex
	file   *os.File
	size   int64
	closed bool
}

// NewRotatingWriter opens or creates logPath for append and rotates files when
// a write would exceed maxSize bytes, retaining up to maxBackups rotated files.
func NewRotatingWriter(logPath string, maxSize int64, maxBackups int) (*RotatingWriter, error) {
	if strings.TrimSpace(logPath) == "" {
		return nil, errors.New("log path is empty")
	}
	if maxSize <= 0 {
		maxSize = defaultMaxSizeBytes
	}
	if maxBackups <= 0 {
		maxBackups = defaultMaxBackups
	}
	cleanPath := filepath.Clean(logPath)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	w := &RotatingWriter{
		path:       cleanPath,
		maxSize:    maxSize,
		maxBackups: maxBackups,
	}
	if err := w.openExistingOrNew(); err != nil {
		return nil, err
	}
	return w, nil
}

// Write appends p to the active log file, rotating beforehand if size + len(p) exceeds maxSize.
func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, errors.New("rotating writer is closed")
	}
	if w.file == nil {
		if err := w.openExistingOrNew(); err != nil {
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxSize {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}

	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

// Sync flushes buffered writes to stable storage.
func (w *RotatingWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	return w.file.Sync()
}

// Close flushes and closes the underlying log file.
func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	_ = w.file.Sync()
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *RotatingWriter) openExistingOrNew() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file %q: %w", w.path, err)
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return fmt.Errorf("stat log file %q: %w", w.path, statErr)
	}
	w.file = f
	w.size = info.Size()
	return nil
}

func (w *RotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Sync()
		if err := w.file.Close(); err != nil {
			return fmt.Errorf("close log file before rotate: %w", err)
		}
		w.file = nil
	}

	oldest := w.backupPath(w.maxBackups)
	if err := os.Remove(oldest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove oldest log backup %q: %w", oldest, err)
	}

	for i := w.maxBackups - 1; i >= 1; i-- {
		src := w.backupPath(i)
		dst := w.backupPath(i + 1)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		_ = os.Remove(dst)
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("rotate log %q to %q: %w", src, dst, err)
		}
	}

	firstBackup := w.backupPath(1)
	if _, err := os.Stat(w.path); err == nil {
		_ = os.Remove(firstBackup)
		if err := os.Rename(w.path, firstBackup); err != nil {
			return fmt.Errorf("rotate active log %q: %w", w.path, err)
		}
	}

	w.size = 0
	return w.openExistingOrNew()
}

func (w *RotatingWriter) backupPath(index int) string {
	return fmt.Sprintf("%s.%d", w.path, index)
}

// PruneFilesByPrefix keeps at most keep newest files in dir matching prefix and suffix,
// deleting older matches by modification time (then name).
func PruneFilesByPrefix(dir, prefix, suffix string, keep int) error {
	if strings.TrimSpace(dir) == "" || keep < 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	type fileEntry struct {
		path    string
		modUnix int64
		name    string
	}
	var matched []fileEntry
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			continue
		}
		matched = append(matched, fileEntry{
			path:    filepath.Join(dir, name),
			modUnix: info.ModTime().UnixNano(),
			name:    name,
		})
	}

	if len(matched) <= keep {
		return nil
	}

	sort.Slice(matched, func(i, j int) bool {
		if matched[i].modUnix != matched[j].modUnix {
			return matched[i].modUnix > matched[j].modUnix
		}
		return matched[i].name > matched[j].name
	})

	for _, victim := range matched[keep:] {
		if remErr := os.Remove(victim.path); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
			return remErr
		}
	}
	return nil
}
