package fsutil

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SyncDir makes the creations, renames and deletions in dir survive a power cut. Its error is the
// one from os, unwrapped: a caller may ask os.IsNotExist of it.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	serr := d.Sync()
	if cerr := d.Close(); serr == nil {
		return cerr
	}
	return serr
}

// JSONFiles lists the .json files directly in dir, sorted. Not recursive, so that a
// subdirectory can hold drafts.
func JSONFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".json") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out, nil
}
