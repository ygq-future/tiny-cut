package timeline

import "sync"

// DefaultHistoryLimit is the default maximum number of undo steps retained by History.
const DefaultHistoryLimit = 100

// History is a generic, thread-safe, bounded undo/redo stack.
type History[T any] struct {
	mu         sync.Mutex
	limit      int
	undo, redo []T
}

// NewHistory creates a bounded History stack, defaulting to DefaultHistoryLimit when limit <= 0.
func NewHistory[T any](limit int) *History[T] {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	return &History[T]{limit: limit, undo: make([]T, 0, limit)}
}

// Push records a new undo entry, trimming the oldest entry if the limit is exceeded, and clears redo.
func (h *History[T]) Push(entry T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.undo) >= h.limit {
		copy(h.undo, h.undo[1:])
		h.undo[len(h.undo)-1] = entry
	} else {
		h.undo = append(h.undo, entry)
	}
	var zero T
	for i := range h.redo {
		h.redo[i] = zero
	}
	h.redo = h.redo[:0]
}

// Undo pops the most recent entry from undo, pushes it onto redo, and returns it.
func (h *History[T]) Undo() (T, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return transferStack(&h.undo, &h.redo)
}

// Redo pops the most recent entry from redo, pushes it onto undo, and returns it.
func (h *History[T]) Redo() (T, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return transferStack(&h.redo, &h.undo)
}

func transferStack[T any](src, dst *[]T) (T, bool) {
	n := len(*src)
	if n == 0 {
		var zero T
		return zero, false
	}
	entry := (*src)[n-1]
	var zero T
	(*src)[n-1] = zero
	*src = (*src)[:n-1]
	*dst = append(*dst, entry)
	return entry, true
}

// CanUndo reports whether at least one undo entry is available.
func (h *History[T]) CanUndo() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.undo) > 0 }

// CanRedo reports whether at least one redo entry is available.
func (h *History[T]) CanRedo() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.redo) > 0 }

// UndoLen returns the number of entries currently in the undo stack.
func (h *History[T]) UndoLen() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.undo) }

// RedoLen returns the number of entries currently in the redo stack.
func (h *History[T]) RedoLen() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.redo) }

// Clear empties both the undo and redo stacks.
func (h *History[T]) Clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	clear(h.undo)
	clear(h.redo)
	h.undo = h.undo[:0]
	h.redo = h.redo[:0]
}
