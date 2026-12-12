package login

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockRetry is how often lockFile tries again while another process holds
// the lock.
const lockRetry = 25 * time.Millisecond

// lockFile takes the lock that guards the token cache at path, and returns
// the function that releases it. The refresh token rotates: each use gives a
// new one and ends the old one soon after. Processes that start together,
// such as kubectl's credential plugin and several MCP servers of one agent,
// would each use the same token and overwrite each other's answer. With the
// lock, the first refreshes and the others read what it saved. The system
// releases the lock of a process that dies, so no lock is left behind.
func lockFile(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, errors.New("another airo is refreshing the sign-in: try again")
		case <-time.After(lockRetry):
		}
	}
}
