package db

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/internal/tsdb/block"
	"github.com/tuvo1106/ozymandias/internal/tsdb/compact"
	"github.com/tuvo1106/ozymandias/internal/tsdb/head"
	"github.com/tuvo1106/ozymandias/internal/tsdb/wal"
)

// maintain runs the periodic storage work: block cuts, compaction and
// retention, in that order. One goroutine, owned by the DB, stopped by Close.
// Group-commit syncs are [DB.syncLoop]'s, on a goroutine of its own, because a
// pass through here can take minutes.
//
// Everything here is also callable directly ([DB.CutBlock], [DB.Compact],
// [DB.ApplyRetention]) so tests drive it without a clock racing them, and so
// an operator command can force it.
func (db *DB) maintain() {
	defer db.wg.Done()

	check := db.opts.Clock.NewTicker(maxDuration(db.opts.BlockRange/10, time.Second))
	defer check.Stop()

	for {
		select {
		case <-db.closed:
			return
		case <-check.C():
			if err := db.CutBlock(); err != nil && !errors.Is(err, errNothingToCut) {
				db.opts.Logger.Error("cutting a block failed", "error", err)
			}
			// The reverse could merge sources that retention would have removed.
			if _, err := db.Compact(); err != nil {
				db.opts.Logger.Error("compaction failed", "error", err)
			}
			if err := db.ApplyRetention(); err != nil {
				db.opts.Logger.Error("applying retention failed", "error", err)
			}
		}
	}
}

// syncLoop group-commits the write-ahead log. It is a goroutine of its own,
// not another case in [DB.maintain]'s select, because the two have nothing to
// do with each other and very different durations. Sharing one goroutine meant
// no fsync happened for the whole of a maintenance pass — a cut, a compaction
// that rewrites three blocks and a retention sweep — so with SyncOnAppend off,
// the window an acknowledged sample spends in the page cache was not
// SyncInterval, as [Options.SyncInterval] and the config reference both say,
// but however long the longest pass took.
func (db *DB) syncLoop() {
	defer db.wg.Done()

	sync := db.opts.Clock.NewTicker(db.opts.SyncInterval)
	defer sync.Stop()

	for {
		select {
		case <-db.closed:
			if err := db.Sync(); err != nil {
				db.opts.Logger.Error("final log sync failed", "error", err)
			}
			return
		case <-sync.C():
			if db.wal.Broken() != nil {
				continue // already reported when it broke; once per tick would bury that line
			}
			if err := db.Sync(); err != nil {
				db.opts.Logger.Error("log sync failed", "error", err)
			}
		}
	}
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// Sync flushes the write-ahead log. With SyncOnAppend off this is what makes
// an acknowledged sample durable, within one SyncInterval.
func (db *DB) Sync() error {
	if err := db.wal.Sync(); err != nil {
		return err
	}
	db.syncs.Add(1)
	return nil
}

// SyncOnAppend reports whether Append fsyncs the WAL before it returns. False means the caller owns
// durability: it must Sync before it lets go of what it appended (the queue consumer does, before
// it commits an offset: ADR-0063), or accept the SyncInterval window.
func (db *DB) SyncOnAppend() bool { return db.opts.SyncOnAppend }

// Syncs reports how many times the write-ahead log has been flushed since
// startup, for the ozy.tsdb.wal_syncs gauge.
//
// It is worth a metric because the thing it detects has already happened once:
// group-commit shared a goroutine with the maintenance pass, so syncs stopped
// for the length of a compaction and the window an acknowledged sample spent
// in the page cache quietly stopped being SyncInterval. A counter that should
// climb at a known rate is the cheapest way to see that from the outside.
func (db *DB) Syncs() uint64 { return db.syncs.Load() }

// errNothingToCut means the head has not grown past the threshold yet. It is
// the normal case, not a failure.
var errNothingToCut = errors.New("tsdb: the head does not span a full block range yet")

// CutBlock writes the head's oldest complete block range to disk, drops it
// from memory, and truncates the log up to it.
//
// The head is cut once it spans 1.5 block ranges rather than exactly one. The
// extra half range is landing room: samples arrive slightly out of step with
// each other, and cutting the instant a range completed would start rejecting
// anything a moment behind as out of bounds.
//
// The order is what makes it crash-safe. The block is written and renamed into
// place first, so it exists before anything is dropped; then the head forgets
// what the block now holds; then the log is truncated. A crash at any point
// leaves either the log or the block holding the data, never neither. The cost
// is that a crash in the middle can leave both, which replay handles — the
// head refuses samples a block already covers.
func (db *DB) CutBlock() error {
	db.cutMu.Lock()
	defer db.cutMu.Unlock()

	rangeMs := db.opts.BlockRange.Milliseconds()
	st := db.head.Stats()
	if st.Samples == 0 || st.MaxT-st.MinT < rangeMs*cutThreshold/2 {
		return errNothingToCut
	}
	// On a range boundary, so that blocks tile and no chunk is split.
	cutAt := tsdb.BlockOf(st.MinT, rangeMs)*rangeMs + rangeMs
	// Never above now: one sample from a fast clock moves MaxT, and freezing past now refuses every
	// real-time sample.
	if nowBoundary := tsdb.BlockOf(db.opts.Clock.Now().UnixMilli(), rangeMs) * rangeMs; cutAt > nowBoundary {
		return errNothingToCut
	}
	// Before reading: a sample added meanwhile would be acknowledged and then truncated.
	db.head.Freeze(cutAt)

	// No lower bound: the block must hold everything that Truncate drops, and st.MinT can miss a
	// series created since.
	series, err := db.head.Select(tsdb.Selector{}, math.MinInt64, cutAt-1)
	if err != nil {
		// A block cut from a partial read would lose the rest to Truncate.
		return fmt.Errorf("tsdb: reading the head for a block cut: %w", err)
	}
	if len(series) == 0 {
		return errNothingToCut
	}

	blocksDir := filepath.Join(db.dir, blocksDirName)
	meta, err := block.Write(blocksDir, series, block.WriterOptions{Now: db.opts.Clock.Now()})
	if err != nil {
		if errors.Is(err, block.ErrEmpty) {
			return errNothingToCut
		}
		return fmt.Errorf("tsdb: writing a block: %w", err)
	}
	writtenDir := filepath.Join(blocksDir, meta.ULID.String())
	b, err := block.Open(writtenDir)
	if err != nil {
		// Or the next tick writes a second block of the same samples, which nothing would ever
		// remove.
		return errors.Join(
			fmt.Errorf("tsdb: opening the block just written: %w", err),
			block.Delete(writtenDir))
	}
	// Before the head forgets, so that no query falls in between.
	db.mu.Lock()
	db.blocks = append(db.blocks, b)
	sortBlocks(db.blocks)
	db.mu.Unlock()

	droppedSeries, droppedChunks := db.head.Truncate(cutAt)
	db.opts.Logger.Info("cut a block",
		"ulid", meta.ULID.String(),
		"minTime", meta.MinTime, "maxTime", meta.MaxTime,
		"series", meta.Stats.Series, "samples", meta.Stats.Samples,
		"headSeriesDropped", droppedSeries, "headChunksDropped", droppedChunks)

	if err := db.truncateLog(); err != nil {
		// The block has the data; a long log only costs disk and replay time.
		db.opts.Logger.Error("truncating the log failed", "error", err)
	}
	return nil
}

// truncateLog drops log segments whose samples are all in blocks.
//
// Which segments those are is not something the log can know — it holds opaque
// records — so the decision is made by the filter, per record, against the
// head's new minimum valid time: everything below it is in the block that was
// just written, everything at or above it is still only in the head and in
// this log.
//
// A segment cannot be deleted just because it is older than the one being
// written: segments roll at 32 MiB while the head holds up to 1.5 block ranges,
// so on any real write rate the head's oldest samples are several segments back.
// See [head.KeepForCheckpoint].
func (db *DB) truncateLog() error {
	return wal.Truncate(filepath.Join(db.dir, walDirName), db.wal.Segment(),
		head.KeepForCheckpoint(db.head.MinValidTime()))
}

// Compact merges one run of adjacent same-level blocks, if there is one worth
// merging. It reports whether it did anything.
//
// One run per call, deliberately. A compaction reads and rewrites every byte
// of its inputs while queries are being served off the same disk; doing all
// the available work at once would make the tail latency of a query depend on
// how long the database had been running.
func (db *DB) Compact() (bool, error) {
	db.cutMu.Lock()
	defer db.cutMu.Unlock()

	plan := compact.Next(db.Blocks(), compact.Options{MaxBlockRange: db.opts.MaxBlockRange})
	if plan == nil {
		return false, nil
	}
	minT, maxT := plan.Span()
	blocksDir := filepath.Join(db.dir, blocksDirName)
	meta, err := compact.Run(blocksDir, plan, db.opts.Clock.Now())
	if err != nil {
		db.noteCorruptRead(err) // a source with a bad chunk fails every plan that includes it
		return false, err
	}
	mergedDir := filepath.Join(blocksDir, meta.ULID.String())
	merged, err := block.Open(mergedDir)
	if err != nil {
		// Or every tick would write the same merged block again.
		return false, errors.Join(fmt.Errorf("tsdb: opening the merged block: %w", err), block.Delete(mergedDir))
	}
	// In one step, so that no query sees both or neither.
	condemned := make(map[string]bool, len(plan.Sources))
	for _, b := range plan.Sources {
		condemned[b.Meta().ULID.String()] = true
	}
	db.mu.Lock()
	kept := make([]*block.Block, 0, len(db.blocks))
	var replaced []*block.Block
	for _, b := range db.blocks {
		if condemned[b.Meta().ULID.String()] {
			replaced = append(replaced, b)
			continue
		}
		kept = append(kept, b)
	}
	db.blocks = append(kept, merged)
	sortBlocks(db.blocks)
	db.mu.Unlock()

	// Only now expendable. What is left on disk by a failure, CleanCondemned removes at startup.
	if err := compact.DeleteSources(plan); err != nil {
		db.opts.Logger.Error("deleting compacted source blocks", "error", err)
	}

	// The close waits for queries still reading it.
	for _, b := range replaced {
		_ = b.Close()
	}
	db.opts.Logger.Info("compacted blocks",
		"ulid", meta.ULID.String(), "level", meta.Compaction.Level,
		"sources", len(plan.Sources), "minTime", minT, "maxTime", maxT,
		"series", meta.Stats.Series, "samples", meta.Stats.Samples)
	return true, nil
}

// ApplyRetention deletes blocks whose newest sample has aged out, and then, if
// the database is still over MaxBytes, the oldest blocks until it is not.
//
// Retention is enforced on whole blocks, never on samples inside one: a block
// is immutable, so deleting part of it means rewriting it. That is why the
// oldest data can outlive the retention window by up to one block range, and
// why the block range is a retention-granularity decision as much as a
// compaction one.
func (db *DB) ApplyRetention() error {
	// Retention unlinks blocks that a compaction may be reading.
	db.cutMu.Lock()
	defer db.cutMu.Unlock()

	// Independent: the size cap must hold with time retention off.
	var expired []*block.Block
	if db.opts.Retention >= 0 {
		cutoff := db.opts.Clock.Now().Add(-db.opts.Retention).UnixMilli()
		db.mu.Lock()
		var kept []*block.Block
		for _, b := range db.blocks {
			if b.Meta().MaxTime < cutoff {
				expired = append(expired, b)
				continue
			}
			kept = append(kept, b)
		}
		db.blocks = kept
		db.mu.Unlock()
	}

	// Out of the slice before the unlink; a query still reading keeps its descriptor.
	var errs []error
	for _, b := range expired {
		if err := db.drop(b, "past the retention window"); err != nil {
			errs = append(errs, err)
		}
	}
	if err := db.applySizeCap(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// applySizeCap deletes the oldest blocks until the database fits in MaxBytes.
//
// The head and the log are counted but cannot be evicted — they hold data that
// is not on disk anywhere else — so a cap smaller than they are will delete
// every block and still not be met. That is reported once per pass rather than
// looped on.
func (db *DB) applySizeCap() error {
	if db.opts.MaxBytes <= 0 {
		return nil
	}
	used, err := db.capUsage()
	if err != nil || used <= db.opts.MaxBytes {
		return err
	}
	var errs []error
	for _, b := range db.Blocks() {
		if used <= db.opts.MaxBytes {
			break
		}
		size, err := dirSize(b.Dir())
		if err != nil {
			errs = append(errs, err)
			continue
		}
		db.mu.Lock()
		kept := make([]*block.Block, 0, len(db.blocks))
		for _, other := range db.blocks {
			if other != b {
				kept = append(kept, other)
			}
		}
		db.blocks = kept
		db.mu.Unlock()

		if err := db.drop(b, "over the size cap", "bytes", size, "cap", db.opts.MaxBytes); err != nil {
			errs = append(errs, err)
			continue
		}
		used -= size
	}
	if used > db.opts.MaxBytes {
		db.opts.Logger.Warn("still over the size cap after deleting every block; "+
			"the head and the log alone exceed it",
			"bytes", used, "cap", db.opts.MaxBytes)
	}
	return errors.Join(errs...)
}

// drop closes and deletes one block that is already out of db.blocks.
func (db *DB) drop(b *block.Block, why string, args ...any) error {
	dir := b.Dir()
	closeErr := b.Close()
	if err := block.Delete(dir); err != nil {
		return errors.Join(closeErr, err)
	}
	db.opts.Logger.Info("deleted a block",
		append([]any{"ulid", b.Meta().ULID.String(), "reason", why}, args...)...)
	return closeErr
}

func sortBlocks(blocks []*block.Block) {
	sort.Slice(blocks, func(i, j int) bool {
		a, b := blocks[i].Meta(), blocks[j].Meta()
		if a.MinTime != b.MinTime {
			return a.MinTime < b.MinTime
		}
		return a.ULID.Compare(b.ULID) < 0
	})
}

// DiskUsage reports the bytes the database occupies, for self-metrics.
func (db *DB) DiskUsage() (int64, error) { return dirSize(db.dir) }

func dirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil // deleted under us by retention; not an error
			}
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return total, err
	}
	return total, nil
}

// QuarantinedBlocks is how many block directories are set aside as damaged: the ones this start moved and
// the ones an earlier start did, which stay until an operator deals with them. While it is not zero, the
// time those blocks covered is missing from every answer. See [block.Quarantine].
//
// It reads the directory each time, so it follows an operator who removes or restores one while ozyd runs.
// If the directory cannot be read it reports the count from the last time it could.
func (db *DB) QuarantinedBlocks() int {
	names, err := block.ListQuarantined(filepath.Join(db.dir, blocksDirName))
	if err != nil {
		return int(db.quarantined.Load())
	}
	db.quarantined.Store(int64(len(names)))
	return len(names)
}

// CorruptReads is how many times a read of a block found damage the open did not (a chunk that fails its
// checksum), each of which failed that query with an error rather than answering with a wrong sample.
func (db *DB) CorruptReads() uint64 { return db.corruptReads.Load() }

// noteCorruptRead counts a failed block read if it was damage, wherever it came from (a query, the metadata
// lookup, a compaction), and logs the first for each block: a query that keeps failing would otherwise write
// the same line for every request. An error that is not damage is not counted.
func (db *DB) noteCorruptRead(err error) {
	if err == nil || !errors.Is(err, block.ErrCorrupt) {
		return
	}
	db.corruptReads.Add(1)
	id, dir := "unknown", ""
	var damaged *block.DamagedError
	if errors.As(err, &damaged) {
		id, dir = damaged.Block.String(), damaged.Dir
	}
	if _, seen := db.reportedCorrupt.LoadOrStore(id, struct{}{}); !seen {
		db.opts.Logger.Error("a read found a damaged block; reads and compactions that reach it fail with an error until it is restored or moved aside (it is not quarantined while ozyd runs)",
			"block", id, "dir", dir, "error", err)
	}
}

// capUsage is the disk the size cap is measured against: everything under the data directory except the
// quarantined blocks. The cap can only free live blocks, so counting bytes it cannot free would make it
// delete healthy blocks chasing a target it can never reach (ADR-0064: a quarantined block is the
// operator's to remove, and does not count against storage.max_bytes).
func (db *DB) capUsage() (int64, error) {
	used, err := dirSize(db.dir)
	if err != nil {
		return used, err
	}
	blocksDir := filepath.Join(db.dir, blocksDirName)
	names, err := block.ListQuarantined(blocksDir)
	if err != nil {
		return used, err
	}
	for _, name := range names {
		n, err := dirSize(filepath.Join(blocksDir, name))
		if err != nil {
			return used, err
		}
		used -= n
	}
	return used, nil
}
