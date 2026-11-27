package applog

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	mainLogFileName = "tiny-cut.log"
	defaultTailMax  = 1024
)

// Options configures the rolling diagnostic and crash logger.
type Options struct {
	LogsDir            string
	AppVersion         string
	Portable           bool
	MaxSizeBytes       int64
	MaxBackups         int
	MaxCrashFiles      int
	DisableCrashOutput bool
}

type loggerState struct {
	logger *slog.Logger
	writer *RotatingWriter
}

var activeState atomic.Pointer[loggerState]

// Session owns an initialized logging session and cleans up crash/session markers on Close.
type Session struct {
	logsDir            string
	state              *loggerState
	disableCrashOutput bool
	closeOnce          sync.Once
}

// Init initializes the process-wide rolling diagnostic logger, archives any previous fatal crash
// output, detects dirty exits from prior runs, and configures runtime/debug.SetCrashOutput.
func Init(opts Options) (*Session, error) {
	if strings.TrimSpace(opts.LogsDir) == "" {
		return nil, fmt.Errorf("logs directory is empty")
	}
	logsDir := filepath.Clean(opts.LogsDir)
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create logs directory %q: %w", logsDir, err)
	}

	maxCrash := opts.MaxCrashFiles
	if maxCrash <= 0 {
		maxCrash = defaultMaxCrashFiles
	}

	writer, err := NewRotatingWriter(filepath.Join(logsDir, mainLogFileName), opts.MaxSizeBytes, opts.MaxBackups)
	if err != nil {
		return nil, err
	}

	handler := slog.NewTextHandler(writer, &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				if t, ok := a.Value.Any().(time.Time); ok {
					a.Value = slog.StringValue(t.Format("2006-01-02T15:04:05.000Z07:00"))
				}
			}
			return a
		},
	})
	state := &loggerState{
		logger: slog.New(handler),
		writer: writer,
	}
	activeState.Store(state)

	sess := &Session{
		logsDir:            logsDir,
		state:              state,
		disableCrashOutput: opts.DisableCrashOutput,
	}

	archivedCrash, crashBytes, archiveErr := archivePreviousCrash(logsDir, maxCrash)
	if archiveErr != nil {
		Warn("failed to archive previous crash output", "err", archiveErr)
	} else if archivedCrash != "" {
		Error("previous session fatal crash detected", "crash_file", archivedCrash, "bytes", crashBytes)
	}

	if !opts.DisableCrashOutput {
		if err := enableCrashOutput(logsDir); err != nil {
			Warn("failed to enable runtime crash output", "err", err)
		}
	}

	if prevMarker, dirty := checkPreviousDirtySession(logsDir); dirty {
		Warn("previous session did not exit cleanly", "previous", prevMarker)
	}
	if err := writeActiveSessionMarker(logsDir, opts.AppVersion, opts.Portable); err != nil {
		Warn("failed to write active session marker", "err", err)
	}

	return sess, nil
}

// Close detaches crash output (if enabled), removes clean-exit markers, flushes logs,
// and closes the underlying rotating writer.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		if !s.disableCrashOutput {
			_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
			removeEmptyCrashLatest(s.logsDir)
		}
		removeActiveSessionMarker(s.logsDir)

		activeState.CompareAndSwap(s.state, nil)
		if s.state != nil && s.state.writer != nil {
			_ = s.state.writer.Sync()
			closeErr = s.state.writer.Close()
		}
	})
	return closeErr
}

// Info records an informational milestone event when logging is active.
func Info(msg string, args ...any) {
	if st := activeState.Load(); st != nil {
		st.logger.Info(msg, args...)
	}
}

// Warn records a recoverable anomaly or fallback event when logging is active.
func Warn(msg string, args ...any) {
	if st := activeState.Load(); st != nil {
		st.logger.Warn(msg, args...)
	}
}

// Error records a failure or unexpected error event when logging is active.
func Error(msg string, args ...any) {
	if st := activeState.Load(); st != nil {
		st.logger.Error(msg, args...)
	}
}

// Sync flushes any buffered log writes to disk.
func Sync() {
	if st := activeState.Load(); st != nil && st.writer != nil {
		_ = st.writer.Sync()
	}
}

// TruncateTail trims noisy multiline command logs down to the trailing maxBytes characters.
func TruncateTail(raw string, maxBytes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxBytes <= 0 {
		maxBytes = defaultTailMax
	}
	if len(trimmed) <= maxBytes {
		return trimmed
	}
	tail := trimmed[len(trimmed)-maxBytes:]
	return "...(truncated)\n" + strings.TrimSpace(tail)
}
