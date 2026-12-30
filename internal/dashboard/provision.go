package dashboard

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Row is a definition on its way into storage: the columns, and the bytes the database will not
// interpret.
type Row struct {
	UID         string
	Title       string
	Description string
	Definition  []byte
}

// Store is what provisioning needs of a database: write this definition, keyed by uid, and say
// whether it changed.
type Store interface {
	UpsertProvisionedDashboard(ctx context.Context, row Row, now time.Time) (changed bool, err error)
}

// ProvisionResult reports what a provisioning pass did, for the startup log
// and for the test that proves it.
type ProvisionResult struct {
	// Loaded is every file that produced a dashboard.
	Loaded int
	// Changed is how many of those were new or different. Zero on a restart that changed nothing,
	// which is the normal case and worth being able to see.
	Changed int
	// Failed is the files that could not be used. Provisioning does not stop
	// for them — see [Provision].
	Failed int
}

// Provision reads every *.json file in each of paths and upserts it by uid. A bad file is logged,
// counted and skipped: refusing to start would make one app's typo everyone's outage. A missing
// directory is not an error, an unreadable one is a failure.
//
// Files are read in sorted order, so that two claiming one uid resolve the same way at every start.
func Provision(ctx context.Context, store Store, paths []string, now time.Time, log *slog.Logger) ProvisionResult {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var res ProvisionResult
	for _, dir := range paths {
		files, err := jsonFiles(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			log.Info("provisioning: no such directory, skipping", "path", dir)
			continue
		case err != nil:
			log.Error("provisioning: cannot read directory", "path", dir, "err", err)
			res.Failed++
			continue
		}
		for _, file := range files {
			if err := provisionFile(ctx, store, file, now, &res); err != nil {
				log.Error("provisioning: skipping a dashboard", "file", file, "err", err)
				res.Failed++
			}
		}
	}
	if res.Loaded > 0 || res.Failed > 0 {
		log.Info("provisioned dashboards",
			"loaded", res.Loaded, "changed", res.Changed, "failed", res.Failed)
	}
	return res
}

func provisionFile(ctx context.Context, store Store, file string, now time.Time, res *ProvisionResult) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	d, err := Parse(data)
	if err != nil {
		return err
	}
	// Defaulted to the filename, a rename would create a second dashboard.
	if d.UID == "" {
		return fmt.Errorf(`a provisioned dashboard needs a "uid": it is what the upsert is keyed on, so that editing this file updates the dashboard instead of adding another`)
	}
	changed, err := store.UpsertProvisionedDashboard(ctx, Row{
		UID:         d.UID,
		Title:       d.Title,
		Description: d.Description,
		Definition:  data,
	}, now)
	if err != nil {
		return err
	}
	res.Loaded++
	if changed {
		res.Changed++
	}
	return nil
}

// jsonFiles lists the .json files directly in dir, sorted. Not recursive, so that a
// subdirectory can hold drafts.
func jsonFiles(dir string) ([]string, error) {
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
