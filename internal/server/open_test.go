package server

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/config"
	"github.com/tuvo1106/ozymandias/internal/testutil"
)

func TestNew_AFailedStartClosesWhatItOpened(t *testing.T) {
	for _, mode := range []string{config.PipelineDirect, config.PipelineQueued} {
		t.Run(mode, func(t *testing.T) {
			cfg := testConfig(t)
			cfg.Pipeline.Mode = mode
			cfg.Pipeline.Queue.SyncInterval = config.DefaultOzyd().Pipeline.Queue.SyncInterval
			s, err := New(cfg, Options{Logger: quiet})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			breakTagConfig(t, filepath.Join(cfg.DataDir, metaFile))

			testutil.CheckGoroutines(t)
			if _, err := New(cfg, Options{Logger: quiet}); err == nil || !strings.Contains(err.Error(), "tag config") {
				t.Fatalf("New with an unreadable tag rule: %v, want a tag config error", err)
			}
		})
	}
}

func TestClose_ASecondCallDoesNothing(t *testing.T) {
	s, err := New(testConfig(t), Options{Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := s.Close(); err != nil {
			t.Fatalf("Close %d: %v", i+1, err)
		}
	}
}

// breakTagConfig stores a rule that does not decode, so that a start fails with every store open.
func breakTagConfig(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`INSERT INTO metric_tag_config VALUES ('m', 'deny', 'not json', 0)`); err != nil {
		t.Fatal(err)
	}
}
