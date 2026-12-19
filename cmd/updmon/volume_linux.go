//go:build linux

package main

import (
	"os"
	"syscall"
)

// dataIsEphemeral reports whether dir sits on the container's own writable layer, which is thrown
// away when the container is recreated (an update, a re-run). It is true only inside a container
// and only when dir is on the same filesystem as "/", i.e. no volume or bind mount was given.
func dataIsEphemeral(dir string) bool {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return false
	}
	var a, b syscall.Stat_t
	if syscall.Stat(dir, &a) != nil || syscall.Stat("/", &b) != nil {
		return false
	}
	return a.Dev == b.Dev
}
