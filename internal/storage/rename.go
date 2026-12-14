package storage

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"time"
)

// ReplaceFile renames from to to, replacing to if it exists. On Windows a
// file another process has open (the web UI reading state, a virus scanner)
// cannot be replaced for a moment, so the rename is retried for up to about
// a second there before giving up.
func ReplaceFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	for delay := 10 * time.Millisecond; delay <= 320*time.Millisecond; delay *= 2 {
		if errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(delay)
		if err = os.Rename(from, to); err == nil {
			return nil
		}
	}
	return err
}
