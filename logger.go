package main

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Logger writes one human-readable line per event to console and optional
// file. The file is rotated by size: name, name.1, name.2 ... up to keep.
type Logger struct {
	mu       sync.Mutex
	console  io.Writer
	path     string
	file     *os.File
	size     int64
	maxBytes int64
	keep     int
	debug    bool
}

func NewLogger(logFile string, maxMB, keep int, debug bool) (*Logger, error) {
	l := &Logger{console: os.Stdout, path: logFile, maxBytes: int64(maxMB) << 20, keep: keep, debug: debug}
	if logFile != "" {
		if err := l.open(); err != nil {
			return nil, fmt.Errorf("open log file: %w", err)
		}
	}
	return l, nil
}

func (l *Logger) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, st.Size()
	return nil
}

// rotate shifts name.N -> name.N+1, name -> name.1 and opens a fresh file.
func (l *Logger) rotate() {
	l.file.Close()
	os.Remove(fmt.Sprintf("%s.%d", l.path, l.keep))
	for i := l.keep - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1))
	}
	os.Rename(l.path, l.path+".1")
	if err := l.open(); err != nil {
		l.file = nil
		fmt.Fprintf(l.console, "log rotation failed, file logging disabled: %v\n", err)
	}
}

func (l *Logger) line(level, format string, args ...any) {
	ts := time.Now().Format("2006-01-02 15:04:05.000")
	text := fmt.Sprintf("%s %-5s %s\n", ts, level, fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	io.WriteString(l.console, text)
	if l.file == nil {
		return
	}
	if l.maxBytes > 0 && l.keep > 0 && l.size+int64(len(text)) > l.maxBytes {
		l.rotate()
		if l.file == nil {
			return
		}
	}
	n, _ := io.WriteString(l.file, text)
	l.size += int64(n)
}

func (l *Logger) Info(format string, args ...any)  { l.line("INFO", format, args...) }
func (l *Logger) Warn(format string, args ...any)  { l.line("WARN", format, args...) }
func (l *Logger) Error(format string, args ...any) { l.line("ERROR", format, args...) }
func (l *Logger) Debug(format string, args ...any) {
	if l.debug {
		l.line("DEBUG", format, args...)
	}
}
