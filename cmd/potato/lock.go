package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// errLocked means another potato process holds the lock.
var errLocked = errors.New("locked by another potato")

// fileLock is an exclusive, non-blocking lock on a file that is never
// removed, so every process agrees on which file to lock. The OS drops it
// when the process exits, even after a crash.
type fileLock struct{ f *os.File }

// tryLock takes the lock at path, creating the file (and its folder) if
// needed. It returns errLocked at once if someone else holds it.
func tryLock(path string) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return &fileLock{f}, nil
}

// Release drops the lock. It is safe to call more than once.
func (l *fileLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	unlockFile(l.f)
	l.f.Close()
	l.f = nil
}

// isLocked reports whether someone holds the lock at path, without
// creating anything. A missing lock file means nobody does.
func isLocked(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	switch err := lockFile(f); {
	case err == nil:
		unlockFile(f)
		return false, nil
	case errors.Is(err, errLocked):
		return true, nil
	default:
		return false, fmt.Errorf("checking %s: %w", path, err)
	}
}
