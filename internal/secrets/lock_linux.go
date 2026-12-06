//go:build linux

package secrets

import "syscall"

// lockMem asks the kernel not to swap the buffer out. Best effort.
func lockMem(b []byte) {
	if len(b) > 0 {
		_ = syscall.Mlock(b)
	}
}

func unlockMem(b []byte) {
	if len(b) > 0 {
		_ = syscall.Munlock(b)
	}
}
