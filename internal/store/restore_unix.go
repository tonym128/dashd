//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package store

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// lockedByOther reports whether another process holds any of SQLite's locks on
// the file. They are POSIX locks on 512 bytes at the 1 GiB mark.
func lockedByOther(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	l := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: 0x40000000, Len: 512}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &l); err != nil {
		return false, err
	}
	return l.Type != syscall.F_UNLCK, nil
}

// keepOwner gives path the owner of the file it is about to replace, so a
// restore run as root does not lock the server's own user out.
func keepOwner(path string, was os.FileInfo) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	now, ok1 := fi.Sys().(*syscall.Stat_t)
	old, ok2 := was.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 || now.Uid == old.Uid && now.Gid == old.Gid {
		return nil
	}
	if err := os.Chown(path, int(old.Uid), int(old.Gid)); err != nil && now.Uid != old.Uid {
		return fmt.Errorf("the current database belongs to another user (uid %d); run the restore as them: %w", old.Uid, err)
	}
	return nil
}

// syncDir makes a rename in dir survive a power cut. Best effort: not every
// filesystem can.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
