//go:build !unix

package inotify

// fileID is an empty placeholder on non-Unix platforms where device/inode IDs are unavailable.
type fileID struct{}

// statFileID reports false on non-Unix platforms because inode identity is not tracked.
func statFileID(string) (fileID, bool) {
	return fileID{}, false
}
