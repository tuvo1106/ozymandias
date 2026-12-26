package sketchstore

import (
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/cockroachdb/pebble/vfs"

	"github.com/tuvo1106/ozymandias/internal/pebbledir"
)

// fullFS refuses every byte to a write-ahead log once full.
type fullFS struct {
	vfs.FS
	full atomic.Bool
}
type fullFile struct {
	vfs.File
	full *atomic.Bool
}

func (f *fullFS) Create(name string) (vfs.File, error) {
	file, err := f.FS.Create(name)
	if err == nil && strings.HasSuffix(name, ".log") {
		file = fullFile{file, &f.full}
	}
	return file, err
}
func (f fullFile) Write(b []byte) (int, error) {
	if f.full.Load() {
		return 0, syscall.ENOSPC
	}
	return f.File.Write(b)
}

// A backup commits a record to the log first. On a full disk it must fail, and not panic past the caller, who would record a success.
func TestStore_ABackupThatFillsTheDiskIsAnError(t *testing.T) {
	fs := &fullFS{FS: vfs.Default}
	s, err := Open(Options{Dir: filepath.Join(t.TempDir(), "db"), fs: fs})
	if err != nil {
		t.Fatal(err)
	}
	fs.full.Store(true)
	if err := s.Backup(filepath.Join(t.TempDir(), "copy")); !errors.Is(err, pebbledir.ErrBroken) {
		t.Errorf("Backup = %v, want ErrBroken", err)
	}
	if s.Broken() == nil {
		t.Error("the store does not know that its log failed")
	}
	_ = s.Close()
}
