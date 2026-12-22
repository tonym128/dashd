//go:build !unix

package budget

import "io/fs"

// keepOwner does nothing where files have no Unix owner; on Windows a new file
// takes its access rules from the directory.
func keepOwner(string, fs.FileInfo) error { return nil }
