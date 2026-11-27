package project

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"
)

// Autosaver coalesces rapid edits with a debounce timer and atomically writes autosave.json.
type Autosaver struct {
	path     string
	debounce time.Duration
	onError  func(error)

	mu      sync.Mutex
	writeMu sync.Mutex
	timer   *time.Timer
	gen     uint64
	pending bool
	latest  Document
	closed  bool
}

// NewAutosaver creates a debounced atomic autosaver writing to path.
// When debounce <= 0, DefaultAutosaveDebounce is used.
func NewAutosaver(path string, debounce time.Duration, onError func(error)) *Autosaver {
	if debounce <= 0 {
		debounce = DefaultAutosaveDebounce
	}
	return &Autosaver{
		path:     strings.TrimSpace(path),
		debounce: debounce,
		onError:  onError,
	}
}

// Path returns the target autosave file path.
func (a *Autosaver) Path() string {
	return a.path
}

// Schedule queues doc to be atomically persisted after the debounce period.
func (a *Autosaver) Schedule(doc Document) {
	if a == nil || a.path == "" {
		return
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.gen++
	gen := a.gen
	a.latest = doc.Clone()
	a.pending = true
	if a.timer != nil {
		a.timer.Stop()
	}
	a.timer = time.AfterFunc(a.debounce, func() {
		a.fire(gen)
	})
	a.mu.Unlock()
}

func (a *Autosaver) fire(gen uint64) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()

	a.mu.Lock()
	if a.closed || !a.pending || a.gen != gen {
		a.mu.Unlock()
		return
	}
	doc := a.latest.Clone()
	a.pending = false
	a.timer = nil
	a.mu.Unlock()

	if err := a.persist(doc); err != nil && a.onError != nil {
		a.onError(err)
	}
}

// Flush immediately persists any pending scheduled document (or clears the file if empty).
func (a *Autosaver) Flush() error {
	if a == nil || a.path == "" {
		return nil
	}

	a.writeMu.Lock()
	defer a.writeMu.Unlock()

	a.mu.Lock()
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	if !a.pending {
		a.mu.Unlock()
		return nil
	}
	a.gen++
	doc := a.latest.Clone()
	a.pending = false
	a.mu.Unlock()

	err := a.persist(doc)
	if err != nil && a.onError != nil {
		a.onError(err)
	}
	return err
}

// Clear cancels any pending autosave write and removes the autosave file from disk.
func (a *Autosaver) Clear() error {
	if a == nil || a.path == "" {
		return nil
	}

	a.writeMu.Lock()
	defer a.writeMu.Unlock()

	a.mu.Lock()
	a.gen++
	a.pending = false
	a.latest = Document{}
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	a.mu.Unlock()

	if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Close stops the debounce timer, optionally flushes pending state, and prevents further writes.
func (a *Autosaver) Close(flush bool) error {
	if a == nil {
		return nil
	}

	a.writeMu.Lock()
	defer a.writeMu.Unlock()

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	a.gen++
	shouldFlush := flush && a.pending && a.path != ""
	var doc Document
	if shouldFlush {
		doc = a.latest.Clone()
	}
	a.pending = false
	a.mu.Unlock()

	if !shouldFlush {
		return nil
	}
	err := a.persist(doc)
	if err != nil && a.onError != nil {
		a.onError(err)
	}
	return err
}

func (a *Autosaver) persist(doc Document) error {
	if !doc.ShouldAutosave() {
		if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if doc.SavedAt.IsZero() {
		doc.SavedAt = time.Now().UTC()
	}
	return Save(a.path, doc)
}
