//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package store

import "os"

// lockedByOther has nothing to ask here. On Windows the rename that puts the
// new database in place fails while anyone has the old one open.
func lockedByOther(string) (bool, error) { return false, nil }

func keepOwner(string, os.FileInfo) error { return nil }

func syncDir(string) {}
