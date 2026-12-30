package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/testutil"
)

func TestSyncDir_AMissingDirectoryIsReportedAsMissing(t *testing.T) {
	dir := t.TempDir()
	if err := SyncDir(dir); err != nil {
		t.Fatal(err)
	}
	// Not errors.Is: the block store asks os.IsNotExist, which does not unwrap.
	if err := SyncDir(filepath.Join(dir, "gone")); !os.IsNotExist(err) {
		t.Fatalf("SyncDir of a missing directory: %v, want an error os.IsNotExist knows", err)
	}
}

func TestJSONFiles_ListsOnlyTheDirectorysOwnFilesInOrder(t *testing.T) {
	dir := testutil.TempDirWith(t, map[string]string{
		"b.json": "", "a.JSON": "", "notes.txt": "", "drafts/c.json": "", "json": "",
	})
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := JSONFiles(dir)
	if want := []string{filepath.Join(dir, "a.JSON"), filepath.Join(dir, "b.json")}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("JSONFiles = %v, %v; want %v", got, err, want)
	}
	if _, err := JSONFiles(filepath.Join(dir, "gone")); !os.IsNotExist(err) {
		t.Fatalf("JSONFiles of a missing directory: %v", err)
	}
}
