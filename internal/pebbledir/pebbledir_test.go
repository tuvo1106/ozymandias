package pebbledir

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/record"
	"github.com/cockroachdb/pebble/vfs"
	"pgregory.net/rapid"

	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

var now = time.Unix(1_790_000_000, 0)

func options(dir string, log io.Writer) Options {
	return Options{Dir: dir, Store: "teststore", Now: now, Logger: slog.New(slog.NewTextHandler(log, nil)), Registry: selfmetrics.NewRegistry()}
}

func mustOpen(t *testing.T, dir string) (*DB, *bytes.Buffer) {
	t.Helper()
	log := &bytes.Buffer{}
	d, err := Open(options(dir, log))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return d, log
}

const rows = 6000

// fill writes a database of two tables and a write-ahead log, 2000 rows in each: 000005.sst, 000007.sst, 000006.log.
func fill(t *testing.T, dir string) {
	t.Helper()
	d, _ := mustOpen(t, dir)
	for i := range rows {
		k := fmt.Appendf(nil, "k%06d", i)
		if err := d.Set(k, append(k, "-valuevaluevaluevalue"...), pebble.NoSync); err != nil {
			t.Fatal(err)
		}
		if i == 1999 || i == 3999 {
			if err := d.Flush(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(d.LogData(nil, pebble.Sync), d.Close()); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, d *DB) (int, error) {
	t.Helper()
	it, err := d.NewIter(nil)
	if err != nil {
		return 0, d.Note(err)
	}
	n := 0
	for ok := it.First(); ok; ok = it.Next() {
		n++
	}
	return n, d.Note(errors.Join(it.Error(), it.Close()))
}

func edit(t *testing.T, path string, f func([]byte) []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, f(b), 0o600); err != nil {
		t.Fatal(err)
	}
}
func flipMiddle(b []byte) []byte { b[len(b)/2] ^= 0xff; return b }
func half(b []byte) []byte       { return b[:len(b)/2] }
func empty([]byte) []byte        { return nil }

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// Every damage that stops Pebble, or that it would act on by losing data, sets the database aside whole.
func TestOpen_SetsADamagedDatabaseAside(t *testing.T) {
	src := filepath.Join(t.TempDir(), "db")
	fill(t, src)
	for _, c := range []struct {
		name, file string
		damage     func([]byte) []byte // nil removes the file
	}{
		{"table cut short", "000005.sst", half},
		{"table empty", "000005.sst", empty},
		{"table missing", "000005.sst", nil},
		{"CURRENT missing", "CURRENT", nil},
		{"CURRENT empty", "CURRENT", empty},
		{"CURRENT garbled", "CURRENT", flipMiddle},
		{"manifest missing", "MANIFEST-000001", nil},
		{"manifest empty", "MANIFEST-000001", empty},
		{"manifest damaged in the middle", "MANIFEST-000001", flipMiddle},
		{"options cut short", "OPTIONS-000003", half},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "db")
			if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
				t.Fatal(err)
			}
			if c.damage == nil {
				if err := os.Remove(filepath.Join(dir, c.file)); err != nil {
					t.Fatal(err)
				}
			} else {
				edit(t, filepath.Join(dir, c.file), c.damage)
			}
			before := snapshot(t, dir)

			d, log := mustOpen(t, dir)
			defer func() { _ = d.Close() }()
			if n, err := count(t, d); n != 0 || err != nil {
				t.Errorf("the new database has %d rows, err %v; want an empty one", n, err)
			}
			if err := d.Set([]byte("a"), []byte("b"), pebble.Sync); err != nil {
				t.Errorf("the new database refuses writes: %v", err)
			}
			aside := fmt.Sprintf("%s.corrupt-%d", dir, now.Unix())
			after := snapshot(t, aside)
			for name, b := range before {
				if after[name] != b {
					t.Errorf("%s changed on the way to quarantine", name)
				}
			}
			if d.Quarantined() != 1 {
				t.Errorf("Quarantined() = %d, want 1", d.Quarantined())
			}
			if s := log.String(); !strings.Contains(s, "level=ERROR") || !strings.Contains(s, aside) || strings.Contains(s, "stack trace") {
				t.Errorf("no short ERROR line names %s:\n%s", aside, s)
			}
		})
	}
}

// Damage that Pebble opens with stays in service: the reads that meet it fail, and the rest is served.
func TestOpen_AFlippedBitInATableFailsOnlyTheReadsThatMeetIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	edit(t, filepath.Join(dir, "000005.sst"), flipMiddle)
	d, log := mustOpen(t, dir)
	defer func() { _ = d.Close() }()
	if d.Quarantined() != 0 {
		t.Fatal("set aside")
	}
	for range 3 {
		if _, err := count(t, d); !pebble.IsCorruptionError(err) {
			t.Fatalf("a scan over the damage returned %v, want corruption", err)
		}
	}
	if d.CorruptReads() != 3 || strings.Count(log.String(), "a read found damage") != 1 {
		t.Errorf("counted %d reads, want 3, logged once:\n%s", d.CorruptReads(), log)
	}
	if v, closer, err := d.Get([]byte("k003000")); err != nil || !strings.HasPrefix(string(v), "k003000") {
		t.Errorf("a row in the healthy table: %q, %v", v, err)
	} else {
		_ = closer.Close()
	}
	if d.Broken() != nil {
		t.Errorf("a read stopped the store: %v", d.Broken())
	}
	if _, closer, err := d.Get([]byte("absent")); d.Note(err) == nil || d.CorruptReads() != 3 {
		_ = closer
		t.Errorf("not-found was counted as damage, or Note lost it: %v", err)
	}
}

// A compaction that meets damage would be retried for ever, and writes would block. The store stops itself instead, and
// the next start sets the database aside.
func TestCompactionDamage_StopsTheStoreAndTheNextStartHeals(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	edit(t, filepath.Join(dir, "000005.sst"), flipMiddle)
	d, log := mustOpen(t, dir)
	val := make([]byte, 1000)
	deadline := time.Now().Add(20 * time.Second)
	for i := 0; d.Broken() == nil; i++ {
		if time.Now().After(deadline) {
			t.Fatal("no compaction met the damage")
		}
		_, _ = rand.Read(val) // bytes that do not compress
		if err := d.Set(fmt.Appendf(nil, "k%06d", i*7919%rows), val, pebble.NoSync); err != nil {
			t.Fatal(err)
		}
		if i%200 == 0 {
			if err := d.Flush(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := d.Broken(); !errors.Is(err, ErrBroken) || !pebble.IsCorruptionError(err) {
		t.Errorf("Broken() = %v, want ErrBroken and the cause", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- d.Close() }()
	select {
	case <-closed: // the error, if any, is Pebble's to have: the store is damaged
	case <-time.After(20 * time.Second):
		t.Fatal("Close did not return on a damaged store")
	}
	if n := strings.Count(log.String(), "a compaction found damage"); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}

	d, log = mustOpen(t, dir)
	if d.Quarantined() != 1 || d.Broken() != nil {
		t.Fatalf("after a restart: %d set aside, broken %v; want 1 and nil", d.Quarantined(), d.Broken())
	}
	if !strings.Contains(log.String(), "checksum mismatch") {
		t.Errorf("the log does not carry the cause the earlier run saw:\n%s", log)
	}
	// The marker is gone from the directory that was set aside, so that one renamed back opens.
	aside := fmt.Sprintf("%s.corrupt-%d", dir, now.Unix())
	if err := errors.Join(d.Close(), os.RemoveAll(dir), os.Rename(aside, dir)); err != nil {
		t.Fatal(err)
	}
	d, _ = mustOpen(t, dir)
	defer func() { _ = d.Close() }()
	if d.Quarantined() != 0 {
		t.Error("a directory renamed back was set aside again")
	}
}

// The write-ahead log: damage in the middle is reported, and the tables are still served.
func TestOpen_ReportsAWriteAheadLogDamagedInTheMiddle(t *testing.T) {
	for _, c := range []struct {
		name   string
		damage func([]byte) []byte
		gap    float64
	}{
		{"flipped in the middle", flipMiddle, 1},
		{"cut short, as a crash leaves it", half, 0},
		{"healthy", func(b []byte) []byte { return b }, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "db")
			fill(t, dir)
			edit(t, filepath.Join(dir, "000006.log"), c.damage)
			o := options(dir, io.Discard)
			d, err := Open(o)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = d.Close() }()
			if n, err := count(t, d); n < 4000 || err != nil {
				t.Errorf("%d rows, err %v; want at least the 4000 in tables", n, err)
			}
			if got := gauge(t, o.Registry, "ozy.store.wal_damaged"); got != c.gap {
				t.Errorf("ozy.store.wal_damaged = %v, want %v", got, c.gap)
			}
			if got := gauge(t, o.Registry, "ozy.store.quarantined"); got != 0 {
				t.Errorf("set aside for a damaged log")
			}
		})
	}
}

func gauge(t *testing.T, r *selfmetrics.Registry, name string) float64 {
	t.Helper()
	for _, m := range r.Snapshot() {
		if m.Name == name {
			return m.Value
		}
	}
	t.Fatalf("no gauge %s", name)
	return 0
}

type failFS struct {
	vfs.FS
	suffix string
	err    error
}

func (f failFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	if strings.HasSuffix(name, f.suffix) {
		return nil, &os.PathError{Op: "open", Path: name, Err: f.err}
	}
	return f.FS.Open(name, opts...)
}
func (f failFS) Stat(name string) (os.FileInfo, error) {
	if strings.HasSuffix(name, f.suffix) {
		return nil, &os.PathError{Op: "stat", Path: name, Err: f.err}
	}
	return f.FS.Stat(name)
}

type noRename struct{ vfs.FS }

func (noRename) Rename(string, string) error { return syscall.EROFS }

// What is not damage stops the start and moves nothing: the database may be perfectly good.
func TestOpen_AFaultThatIsNotDamageMovesNothing(t *testing.T) {
	src := filepath.Join(t.TempDir(), "db")
	fill(t, src)
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, dir string, o *Options)
	}{
		{"I/O error on the manifest", func(_ *testing.T, _ string, o *Options) {
			o.Pebble.FS = failFS{vfs.Default, "MANIFEST-000001", syscall.EIO}
		}},
		{"I/O error on a table", func(_ *testing.T, _ string, o *Options) { o.Pebble.FS = failFS{vfs.Default, ".sst", syscall.EIO} }},
		{"too many open files", func(_ *testing.T, _ string, o *Options) { o.Pebble.FS = failFS{vfs.Default, "CURRENT", syscall.EMFILE} }},
		{"one table short and another unreadable", func(t *testing.T, dir string, o *Options) {
			edit(t, filepath.Join(dir, "000005.sst"), half)
			o.Pebble.FS = failFS{vfs.Default, "000007.sst", syscall.EIO}
		}},
		{"written by a newer version", func(t *testing.T, dir string, _ *Options) {
			if err := os.WriteFile(filepath.Join(dir, "marker.format-version.000001.999"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"marked as damaged, and open in another process", func(t *testing.T, dir string, _ *Options) {
			d, _ := mustOpen(t, dir)
			t.Cleanup(func() { _ = d.Close() })
			if err := d.mark(errors.New("checksum mismatch")); err != nil {
				t.Fatal(err)
			}
		}},
		{"open in another process", func(t *testing.T, dir string, _ *Options) {
			d, _ := mustOpen(t, dir)
			t.Cleanup(func() { _ = d.Close() })
		}},
		{"a load error that is not damage", func(_ *testing.T, _ string, o *Options) {
			o.Load = func(*pebble.DB) error { return errors.New("unexpected key") }
		}},
		{"damaged, on a volume that cannot rename", func(t *testing.T, dir string, o *Options) {
			edit(t, filepath.Join(dir, "000005.sst"), half)
			o.Pebble.FS = noRename{vfs.Default}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "db")
			if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
				t.Fatal(err)
			}
			o := options(dir, io.Discard)
			c.setup(t, dir, &o)
			d, err := Open(o)
			if err == nil {
				_ = d.Close()
				t.Fatal("opened")
			}
			es, _ := os.ReadDir(parent)
			if len(es) != 1 || es[0].Name() != "db" {
				t.Errorf("the directory was touched: %v", es)
			}
		})
	}
}

// Damage that Load meets is damage found at startup.
func TestOpen_DamageMetByLoadSetsTheDatabaseAside(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	edit(t, filepath.Join(dir, "000005.sst"), flipMiddle)
	o := options(dir, io.Discard)
	loads := 0
	o.Load = func(db *pebble.DB) error {
		loads++
		it, err := db.NewIter(nil)
		if err != nil {
			return err
		}
		for ok := it.First(); ok; ok = it.Next() {
		}
		return errors.Join(it.Error(), it.Close())
	}
	// A database set aside in the same second is already there: the name must not collide.
	if err := os.Mkdir(fmt.Sprintf("%s.corrupt-%d", dir, now.Unix()), 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if d.Quarantined() != 2 || loads != 2 {
		t.Errorf("%d set aside and %d loads, want 2 and 2", d.Quarantined(), loads)
	}
}

func TestBackground_OtherErrorsAreLoggedOnceAndDoNotStopTheStore(t *testing.T) {
	d, log := mustOpen(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = d.Close() }()
	for i := range 20 { // as Pebble retries: a new file each time, and two jobs taking turns
		d.background(&os.PathError{Op: "open", Path: fmt.Sprintf("traces/%06d.sst", i), Err: syscall.ENOSPC})
		d.background(&os.PathError{Op: "sync", Path: fmt.Sprintf("traces/%06d.sst", i), Err: syscall.EIO})
	}
	if d.Broken() != nil || strings.Count(log.String(), "flush or compaction failed") != 2 {
		t.Errorf("broken %v, log:\n%s", d.Broken(), log)
	}
}

func TestLogger(t *testing.T) {
	var buf bytes.Buffer
	l := logger{slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), (&DB{}).onFatal}
	l.Infof("compacted %d", 1)
	l.Errorf("bad %d", 2)
	if s := buf.String(); !strings.Contains(s, "level=DEBUG msg=\"pebble: compacted 1\"") || !strings.Contains(s, "level=ERROR msg=\"pebble: bad 2\"") {
		t.Errorf("log:\n%s", s)
	}
	defer func() {
		if recover() == nil {
			t.Error("Fatalf returned: Pebble would carry on with a database it called unusable")
		}
	}()
	l.Fatalf("manifest")
}

// Whatever Pebble's own writer writes reads as whole; cut anywhere, as a crash cuts it, it is never called damaged; and a
// flipped byte anywhere before the last record always is.
func TestDamagedInside_AgainstPebblesWriter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var buf bytes.Buffer
		w := record.NewWriter(&buf)
		n := rapid.IntRange(2, 12).Draw(t, "records")
		lastStart := 0
		for i := range n {
			size := rapid.OneOf(rapid.IntRange(1, 300), rapid.IntRange(30_000, 70_000)).Draw(t, "size")
			if i == n-1 {
				_ = w.Flush()
				lastStart = buf.Len()
				size = rapid.IntRange(1, 300).Draw(t, "last")
			}
			rec, err := w.Next()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = rec.Write(bytes.Repeat([]byte{byte(i + 1)}, size))
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		b := buf.Bytes()
		if at, bad := damagedInside(b, false, 0); bad {
			t.Fatalf("a healthy file is called damaged at %d", at)
		}
		cut := rapid.IntRange(0, len(b)).Draw(t, "cut")
		if at, bad := damagedInside(b[:cut], false, 0); bad {
			t.Fatalf("cut at %d, called damaged at %d", cut, at)
		}
		if at, bad := damagedInside(append(bytes.Clone(b[:cut]), make([]byte, 40_000)...), false, 0); bad {
			t.Fatalf("cut at %d and zero-filled, called damaged at %d", cut, at)
		}
		pos := rapid.IntRange(0, lastStart-1).Draw(t, "flip")
		// The zeros that pad the end of a block are nobody's data.
		c := bytes.Clone(b)
		c[pos] ^= 0xff
		if _, bad := damagedInside(c, false, 0); !bad && !inPadding(b, pos) {
			t.Fatalf("a flip at %d of %d (last record at %d) went unnoticed", pos, len(b), lastStart)
		}
	})
}

func inPadding(b []byte, pos int) bool {
	at := 0
	for at < len(b) {
		n := chunkAt(b, at, false, 0)
		if n == 0 {
			end := (at/recordBlock + 1) * recordBlock
			if pos >= at && pos < end {
				return true
			}
			at = end
			continue
		}
		if pos < at+n {
			return false
		}
		at += n
	}
	return true
}

// A recycled log ends in the whole chunks of the log it used to be.
func TestDamagedInside_IgnoresTheOldEndOfARecycledLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	b, err := os.ReadFile(filepath.Join(dir, "000006.log"))
	if err != nil {
		t.Fatal(err)
	}
	if _, bad := damagedInside(b, true, 6); bad {
		t.Error("a healthy log is called damaged")
	}
	stale := bytes.Clone(b)
	stale[0] ^= 0xff // where the new log, number 7, ends in the file that used to be log 6
	if _, bad := damagedInside(stale, true, 7); bad {
		t.Error("chunks of another log were taken for this one's")
	}
	if _, bad := damagedInside(flipMiddle(bytes.Clone(b)), true, 6); !bad {
		t.Error("damage in the middle went unnoticed")
	}
}

// A background job of the damaged database reports while Load is still reading. That says nothing about the new one.
func TestOpen_TheNewDatabaseDoesNotInheritTheOldOnesDamage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	edit(t, filepath.Join(dir, "000005.sst"), flipMiddle)
	o := options(dir, io.Discard)
	loads := 0
	o.Load = func(db *pebble.DB) error {
		if loads++; loads > 1 {
			return nil
		}
		return db.Compact([]byte("a"), []byte("z"), false) // reports to BackgroundError, and returns the damage
	}
	d, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	if d.Broken() != nil || d.Quarantined() != 1 {
		t.Errorf("broken %v, %d set aside; want nil and 1", d.Broken(), d.Quarantined())
	}
	if err := d.Write(func() error { return d.Set([]byte("a"), []byte("b"), pebble.Sync) }); err != nil {
		t.Errorf("the new database refuses writes: %v", err)
	}
}

// Several logs are live when a kill lands during a flush. Pebble reads all but the last strictly, so damage inside an older one
// is damage to the database.
func TestOpen_DamageInAnOlderLiveLogSetsTheDatabaseAside(t *testing.T) {
	src, dir := filepath.Join(t.TempDir(), "src"), filepath.Join(t.TempDir(), "db")
	o := options(src, io.Discard)
	o.Pebble.MemTableSize = 256 << 10
	fs := &fullFS{FS: vfs.Default}
	fs.suffix = ".sst" // no flush can finish, so every log stays live
	o.Pebble.FS = fs
	d, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	fs.full.Store(true)
	val := make([]byte, 1000)
	for i := range 300 {
		_, _ = rand.Read(val)
		if err := d.Set(fmt.Appendf(nil, "k%06d", i), val, pebble.Sync); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	fs.full.Store(false)
	_ = d.Close()
	logs, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(logs) < 2 {
		t.Fatalf("%d live logs; the test needs 2", len(logs))
	}
	edit(t, logs[0], flipMiddle)
	d, out := mustOpen(t, dir)
	defer func() { _ = d.Close() }()
	if d.Quarantined() != 1 || !strings.Contains(out.String(), filepath.Base(logs[0])) {
		t.Errorf("%d set aside, want 1, and a log line that names %s:\n%s", d.Quarantined(), filepath.Base(logs[0]), out)
	}
}

// fullFS is a disk that fills up: once full, no byte is written to a file whose name has the suffix.
type fullFS struct {
	vfs.FS
	suffix     string
	createOnly bool
	full       atomic.Bool
}
type fullFile struct {
	vfs.File
	fs *fullFS
}

func (f *fullFS) match(name string) bool {
	return strings.Contains(filepath.Base(name), f.suffix)
}
func (f *fullFS) Create(name string) (vfs.File, error) {
	if f.match(name) && f.full.Load() {
		return nil, syscall.ENOSPC
	}
	file, err := f.FS.Create(name)
	if err == nil && f.match(name) {
		file = fullFile{file, f}
	}
	return file, err
}
func (f fullFile) Write(b []byte) (int, error) {
	if f.fs.full.Load() && !f.fs.createOnly {
		return 0, syscall.ENOSPC
	}
	return f.File.Write(b)
}
func (f fullFile) Sync() error {
	if f.fs.full.Load() && !f.fs.createOnly {
		return syscall.ENOSPC
	}
	return f.File.Sync()
}
func (f fullFile) SyncData() error            { return f.Sync() }
func (f fullFile) SyncTo(int64) (bool, error) { return true, f.Sync() }

// A disk that refuses Pebble's log or manifest stops the store. It must not end the process, report success, or leave
// anyone hanging, and a restart has everything that was acknowledged.
func TestWrite_AFullDiskStopsTheStoreAndLosesNothingAcknowledged(t *testing.T) {
	for _, c := range []struct {
		name, suffix string
		createOnly   bool // the open file still has room, and the next one cannot be made
	}{
		{"log", ".log", false}, {"next log", ".log", true}, {"manifest", "MANIFEST", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "db")
			o := options(dir, io.Discard)
			fs := &fullFS{FS: vfs.Default, suffix: c.suffix, createOnly: c.createOnly}
			o.Pebble.FS, o.Pebble.MemTableSize = fs, 256<<10
			d, err := Open(o)
			if err != nil {
				t.Fatal(err)
			}
			var acked atomic.Int64
			var next atomic.Int64
			set := func() error {
				val := make([]byte, 1000)
				_, _ = rand.Read(val)
				b := d.NewBatch()
				_ = b.Set(fmt.Appendf(nil, "k%06d", next.Add(1)), val, nil)
				err := d.Write(func() error { return b.Commit(pebble.Sync) })
				if err == nil {
					acked.Add(1)
				}
				return errors.Join(err, d.CloseBatch(b))
			}
			for range 50 {
				if err := set(); err != nil {
					t.Fatal(err)
				}
			}
			old, err := d.NewIter(nil)
			if err != nil {
				t.Fatal(err)
			}
			fs.full.Store(true)
			// Many at once: when one write fails, others are waiting behind it.
			errs := make(chan error, 8)
			for range cap(errs) {
				go func() {
					for {
						if err := set(); err != nil {
							errs <- err
							return
						}
					}
				}()
			}
			timeout := time.After(20 * time.Second)
			for range cap(errs) {
				select {
				case err := <-errs:
					if !errors.Is(err, ErrBroken) {
						t.Errorf("a write returned %v, want ErrBroken", err)
					}
				case <-timeout:
					t.Fatal("a writer hangs")
				}
			}
			after := make(chan struct{})
			go func() {
				defer close(after)
				// The iterator opened before it all now closes, and that may need a lock that is held for good.
				if _, err := Do(d, func() (int, error) { return 0, old.Close() }); !errors.Is(err, ErrBroken) {
					t.Errorf("a read on a stopped store = %v, want ErrBroken", err)
				}
				_ = d.SpaceUsed()
				if err := d.Close(); !errors.Is(err, ErrBroken) {
					t.Errorf("Close = %v, want ErrBroken", err)
				}
			}()
			select {
			case <-after:
			case <-time.After(10 * time.Second):
				t.Fatal("a read, SpaceUsed or Close hangs")
			}

			// What a new process finds. The abandoned handle still holds this directory's lock, so look at a copy.
			restarted := copyLive(t, dir)
			d2, _ := mustOpen(t, restarted)
			defer func() { _ = d2.Close() }()
			if n, err := count(t, d2); int64(n) < acked.Load() || err != nil || d2.Quarantined() != 0 {
				t.Errorf("after a restart: %d rows, err %v, %d set aside; want at least %d and none", n, err, d2.Quarantined(), acked.Load())
			}
		})
	}
}

// A bug is not a disk error: it reaches the caller, and the store goes on.
func TestWrite_PassesABugOn(t *testing.T) {
	d, _ := mustOpen(t, filepath.Join(t.TempDir(), "db"))
	defer func() { _ = d.Close() }()
	for name, bug := range map[string]func() error{
		"a string":      func() error { panic("batch already applied") },
		"runtime error": func() error { var s []int; return fmt.Errorf("%d", s[len(s)]) },
		"closed":        func() error { panic(pebble.ErrClosed) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: the panic was swallowed", name)
				}
			}()
			_ = d.Write(bug)
		}()
	}
	if d.Broken() != nil {
		t.Errorf("a bug stopped the store: %v", d.Broken())
	}
	if err := d.Write(func() error { return io.EOF }); !errors.Is(err, io.EOF) {
		t.Errorf("Write returned %v, want fn's own error", err)
	}
}

// copyLive copies the directory of a database that was left behind and may still be deleting files it no longer needs. A copy
// that a deletion ran into is made again.
func copyLive(t *testing.T, dir string) string {
	t.Helper()
	for range 50 {
		to := filepath.Join(t.TempDir(), "db")
		err := os.CopyFS(to, os.DirFS(dir))
		if err == nil {
			return to
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the directory never stopped changing")
	return ""
}

func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan bool, 1)
	go func() {
		returned := false
		defer func() { done <- returned }()
		f()
		returned = true
	}()
	select {
	case returned := <-done:
		if !returned {
			t.Fatalf("%s ended its caller's goroutine", what)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("%s hangs", what)
	}
}

// Whatever ends a call early is an error, never a success: the caller may be about to acknowledge.
func TestDo_ACallThatEndsEarlyIsAnError(t *testing.T) {
	for name, fn := range map[string]func() error{
		"goroutine ended": func() error { runtime.Goexit(); return nil },
		"disk panic":      func() error { panic(&os.PathError{Op: "write", Path: "000002.log", Err: syscall.ENOSPC}) },
	} {
		d, _ := mustOpen(t, filepath.Join(t.TempDir(), "db"))
		if err := d.Write(fn); err == nil {
			t.Errorf("%s: reported as a success", name)
		}
		if disk := name == "disk panic"; disk != errors.Is(d.Unusable(), ErrBroken) {
			t.Errorf("%s: Unusable() = %v", name, d.Unusable())
		}
		_ = d.Close()
	}
}

// Restarting before space was freed is an error that names the directory, not a crash, and moves nothing.
func TestOpen_OnAFullDiskIsAnError(t *testing.T) {
	src := filepath.Join(t.TempDir(), "db")
	fill(t, src)
	for _, suffix := range []string{"MANIFEST", ".log", ".sst"} {
		t.Run(suffix, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "db")
			if err := os.CopyFS(dir, os.DirFS(src)); err != nil {
				t.Fatal(err)
			}
			fs := &fullFS{FS: vfs.Default, suffix: suffix}
			fs.full.Store(true)
			o := options(dir, io.Discard)
			o.Pebble.FS = fs
			within(t, "Open", func() {
				if d, err := Open(o); err == nil {
					_ = d.Close()
					t.Error("opened")
				} else if !strings.Contains(err.Error(), dir) {
					t.Errorf("the error does not name the directory: %v", err)
				}
			})
			if es, _ := os.ReadDir(parent); len(es) != 1 {
				t.Errorf("a full disk was taken for damage: %v", es)
			}
		})
	}
}

// The disk fills during the flush that a shutdown waits for.
func TestClose_DoesNotWaitForAFlushThatFailed(t *testing.T) {
	stopped := 0
	for try := 0; stopped < 3 && try < 100; try++ {
		o := options(filepath.Join(t.TempDir(), "db"), io.Discard)
		fs := &fullFS{FS: vfs.Default, suffix: "MANIFEST"}
		o.Pebble.FS = fs
		d, err := Open(o)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Set([]byte("a"), make([]byte, 1<<20), pebble.Sync); err != nil {
			t.Fatal(err)
		}
		fs.full.Store(true)
		if _, err := d.AsyncFlush(); err != nil {
			t.Fatal(err)
		}
		within(t, "Close", func() { _ = d.Close() })
		if d.Unusable() != nil {
			stopped++
		}
	}
	if stopped == 0 {
		t.Error("the flush never failed while Close waited: this showed nothing")
	}
}

// goneFS has lost a table that a listing still shows: what a running store finds after the file was removed under it. (Removing
// the real file is not enough: Pebble may hold it open.)
type goneFS struct {
	vfs.FS
	name string
}

func (f goneFS) Open(name string, opts ...vfs.OpenOption) (vfs.File, error) {
	if filepath.Base(name) == f.name {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	return f.FS.Open(name, opts...)
}

// A table that disappears while ozyd runs is damage: it stops this store and not ozyd, and the next start heals it. Pebble's own
// goroutine that reads table statistics meets it here, some time during or after Open.
func TestAMissingTableStopsTheStoreAndTheNextStartHeals(t *testing.T) {
	stopped := 0
	for try := 0; stopped < 3 && try < 100; try++ {
		dir := filepath.Join(t.TempDir(), "db")
		fill(t, dir)
		o := options(dir, io.Discard)
		o.Pebble.FS = goneFS{vfs.Default, "000005.sst"}
		d, err := Open(o)
		if err != nil { // met during Open: TestOpen_ATableThatGoesMissingDuringOpen
			if !strings.Contains(err.Error(), "start ozyd again") {
				t.Fatal(err)
			}
			continue
		}
		within(t, "a read", func() {
			_, err := Do(d, func() (int, error) { return count(t, d) })
			if !errors.Is(err, ErrBroken) || !strings.Contains(err.Error(), "000005.sst") {
				t.Errorf("a read that needs the table: %v, want ErrBroken and its name", err)
			}
		})
		stopped++
		_ = d.Close()
		// The abandoned handle holds the lock, so look at a copy, as a new process would find it.
		restarted := copyLive(t, dir)
		d2, _ := mustOpen(t, restarted)
		if d2.Quarantined() != 1 || d2.Broken() != nil {
			t.Errorf("after a restart: %d set aside, broken %v", d2.Quarantined(), d2.Broken())
		}
		_ = d2.Close()
	}
	if stopped == 0 {
		t.Error("the table was never met after Open: this showed nothing")
	}
}

// Met while the database is being opened, the half-open one cannot be closed, so this process cannot go on in its place. It says so,
// and the next start works.
func TestOpen_ATableThatGoesMissingDuringOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	fill(t, dir)
	o := options(dir, io.Discard)
	o.Pebble.FS = goneFS{vfs.Default, "000005.sst"}
	o.Load = func(db *pebble.DB) error {
		it, err := db.NewIter(nil)
		if err != nil {
			return err
		}
		for ok := it.First(); ok; ok = it.Next() {
		}
		return errors.Join(it.Error(), it.Close())
	}
	within(t, "Open", func() {
		if d, err := Open(o); err == nil {
			_ = d.Close()
			t.Error("opened")
		} else if !strings.Contains(err.Error(), "start ozyd again") || !strings.Contains(err.Error(), "000005.sst") {
			t.Errorf("the error does not say what to do and why: %v", err)
		}
	})
	aside := fmt.Sprintf("%s.corrupt-%d", dir, now.Unix())
	if _, err := os.Stat(filepath.Join(aside, "000005.sst")); err != nil {
		t.Errorf("not set aside whole: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something is left at the path the next start needs: %v", err)
	}
}

// The directory goes away under a running store: an operator moved it, or its mount was lost.
func TestWrite_TheDirectoryDisappears(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	o := options(dir, io.Discard)
	o.Pebble.MemTableSize = 256 << 10
	d, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+".moved"); err != nil {
		t.Fatal(err)
	}
	within(t, "writing", func() {
		for i := 0; i < 5000 && err == nil; i++ {
			err = d.Write(func() error { return d.Set(fmt.Appendf(nil, "k%06d", i), make([]byte, 1000), pebble.Sync) })
		}
	})
	if !errors.Is(err, ErrBroken) || !strings.Contains(err.Error(), ".log") {
		t.Errorf("got %v, want ErrBroken and the log's name", err)
	}
	within(t, "Close", func() { _ = d.Close() })
}
