package main

import (
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	logName = "drouter.log"
	logSize = 2 << 20
)

// logFile keeps the latest lines, in two files of up to logSize.
type logFile struct {
	path string
	mu   sync.Mutex
	file *os.File
	size int64
}

// openLog returns a writer whose errors do not matter: without a log D-Router still works.
func openLog(dir string) io.Writer {
	l := &logFile{path: filepath.Join(dir, logName)}
	l.open()
	return l
}

func (l *logFile) open() {
	l.file, l.size = nil, 0
	if os.MkdirAll(filepath.Dir(l.path), 0o700) != nil {
		return
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	if info, err := f.Stat(); err == nil {
		l.size = info.Size()
	}
	l.file = f
}

func (l *logFile) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil && l.size+int64(len(b)) > logSize {
		l.file.Close()
		_ = os.Rename(l.path, l.path+".old")
		l.open()
	}
	if l.file != nil {
		n, _ := l.file.Write(b)
		l.size += int64(n)
	}
	return len(b), nil
}
