package daemon

import (
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// RotatingFile is ~/.lunafold/logs/daemon.log: JSON lines rotated at MaxBytes with Keep files in
// total (daemon.log, daemon.log.1 … daemon.log.<Keep-1>), config.md §1.
type RotatingFile struct {
	Path     string
	MaxBytes int64
	Keep     int

	mu   sync.Mutex
	f    *os.File
	size int64
}

// OpenLog opens path for appending with the contract limits.
func OpenLog(path string) (*RotatingFile, error) {
	r := &RotatingFile{Path: path, MaxBytes: contract.LogMaxBytes, Keep: contract.LogFilesKept}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *RotatingFile) open() error {
	f, err := os.OpenFile(r.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("daemon log: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("daemon log: %w", err)
	}
	r.f, r.size = f, st.Size()
	return nil
}

// Write appends p, rotating first when p would cross MaxBytes.
func (r *RotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.MaxBytes {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *RotatingFile) rotate() error {
	_ = r.f.Close()
	for i := r.Keep - 1; i >= 1; i-- {
		from := r.Path
		if i > 1 {
			from = fmt.Sprintf("%s.%d", r.Path, i-1)
		}
		_ = os.Rename(from, fmt.Sprintf("%s.%d", r.Path, i))
	}
	if r.Keep <= 1 {
		_ = os.Remove(r.Path)
	}
	return r.open()
}

// Close closes the current file.
func (r *RotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// Level maps config.json logLevel (default info).
func Level(l contract.LogLevel) slog.Level {
	switch l {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}
