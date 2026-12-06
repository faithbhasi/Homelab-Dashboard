//go:build !linux

package secrets

func lockMem(b []byte)   {}
func unlockMem(b []byte) {}
