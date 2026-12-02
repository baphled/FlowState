//go:build windows

package providerhealth

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLock takes an exclusive LockFileEx range on the first byte without
// blocking; held is true on a lock violation.
func tryLock(f *os.File) (held bool, err error) {
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true, nil
	}
	return false, err
}

// unlock releases the LockFileEx range.
func unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
}

// foreignOwner is always false: the owner check needs syscall.Stat_t, which
// Windows lacks, so the user cache directory's ACL is the control.
func foreignOwner(os.FileInfo) bool { return false }

// openToOthers is always false: Windows mode bits say nothing about the ACL.
func openToOthers(os.FileInfo) bool { return false }
