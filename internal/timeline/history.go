package timeline

import "sync"

// DefaultHistoryLimit is the default maximum number of undo steps retained by History.
const DefaultHistoryLimit = 100

// History is a generic, thread-safe, bounded undo/redo stack.
type History[T any] struct {
	mu    sync.Mutex
	limit int
	undo  []T
	redo  []T
}

// NewHistory creates a bounded History stack, defaulting to DefaultHistoryLimit when limit <= 0.
func NewHistory[T any](limit int) *History[T] {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	return &History[T]{
		limit: limit,
	}
}

// Push records a new undo entry, trimming the oldest entry if the limit is exceeded,
// and clears the redo stack.
func (h *History[T]) Push(entry T) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.undo = append(h.undo, entry)
	if len(h.undo) > h.limit {
		excess := len(h.undo) - h.limit
		copy(h.undo, h.undo[excess:])
		var zero T
		for i := len(h.undo) - excess; i < len(h.undo); i++ {
			h.undo[i] = zero
		}
		h.undo = h.undo[:h.limit]
	}
	h.redo = nil
}

// Undo pops the most recent entry from the undo stack, pushes it onto the redo stack, and returns it.
func (h *History[T]) Undo() (T, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.undo) == 0 {
		var zero T
		return zero, false
	}
	idx := len(h.undo) - 1
	entry := h.undo[idx]
	var zero T
	h.undo[idx] = zero
	h.undo = h.undo[:idx]
	h.redo = append(h.redo, entry)
	return entry, true
}

// Redo pops the most recent entry from the redo stack, pushes it onto the undo stack, and returns it.
func (h *History[T]) Redo() (T, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.redo) == 0 {
		var zero T
		return zero, false
	}
	idx := len(h.redo) - 1
	entry := h.redo[idx]
	var zero T
	h.redo[idx] = zero
	h.redo = h.redo[:idx]
	h.undo = append(h.undo, entry)
	return entry, true
}

// CanUndo reports whether at least one undo entry is available.
func (h *History[T]) CanUndo() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.undo) > 0
}

// CanRedo reports whether at least one redo entry is available.
func (h *History[T]) CanRedo() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.redo) > 0
}

// UndoLen returns the number of entries currently in the undo stack.
func (h *History[T]) UndoLen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.undo)
}

// RedoLen returns the number of entries currently in the redo stack.
func (h *History[T]) RedoLen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.redo)
}

// Clear empties both the undo and redo stacks.
func (h *History[T]) Clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.undo = nil
	h.redo = nil
}
