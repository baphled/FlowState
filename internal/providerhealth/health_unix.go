//go:build !windows

package providerhealth

import (
	"errors"
	"os"
	"syscall"
)

// tryLock takes an exclusive flock without blocking; held is true when another
// open file description holds it.
func tryLock(f *os.File) (held bool, err error) {
	return flock(f, syscall.LOCK_EX|syscall.LOCK_NB)
}

// unlock releases the flock.
func unlock(f *os.File) error {
	_, err := flock(f, syscall.LOCK_UN)
	return err
}

func flock(f *os.File, how int) (bool, error) {
	rc, err := f.SyscallConn()
	if err != nil {
		return false, err
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) {
		for {
			ferr = syscall.Flock(int(fd), how)
			if !errors.Is(ferr, syscall.EINTR) {
				return
			}
		}
	}); err != nil {
		return false, err
	}
	if errors.Is(ferr, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, ferr
}

// foreignOwner reports whether the file or directory belongs to another user.
func foreignOwner(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return !ok || int(st.Uid) != os.Geteuid()
}

// openToOthers reports whether group or world may write the directory.
func openToOthers(fi os.FileInfo) bool { return fi.Mode().Perm()&0o022 != 0 }
