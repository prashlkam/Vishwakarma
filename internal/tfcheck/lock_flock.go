//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package tfcheck

import (
	"errors"
	"os"
	"syscall"
)

// lockFile takes an exclusive lock, calling waiting first if another process
// holds it. The system releases the lock if the process dies, so a crash cannot
// leave the workspace locked.
func lockFile(path string, waiting func()) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX | syscall.LOCK_NB
	for {
		err = syscall.Flock(int(f.Fd()), how)
		switch {
		case err == nil:
			return func() { f.Close() }, nil
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.EWOULDBLOCK):
			waiting()
			how = syscall.LOCK_EX
		default:
			f.Close()
			return nil, err
		}
	}
}
