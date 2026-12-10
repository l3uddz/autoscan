//go:build !unix

package inotify

type fileID struct{}

func statFileID(string) (fileID, bool) {
	return fileID{}, false
}
