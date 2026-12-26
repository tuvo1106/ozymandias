package pebbledir

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/vfs"

	"github.com/tuvo1106/ozymandias/internal/selfmetrics"
)

const (
	// QuarantineMark is in the name of a database directory that was set aside: "<dir>.corrupt-<unix seconds>".
	// The same mark as a TSDB block's (ADR-0064), so one rule covers what an operator finds under data_dir.
	QuarantineMark = ".corrupt-"
	// markerName is the file a running store leaves in its directory when a compaction meets damage. Pebble ignores
	// names it does not know.
	markerName = "OZY-DAMAGED"
)

// ErrBroken is wrapped by every refusal of a store that stopped taking writes: its database is damaged, or the disk
// refused a write that Pebble cannot do without. A restart is the repair for both.
var ErrBroken = errors.New("the store stopped taking writes; restart to repair it")

// Options configures Open.
type Options struct {
	// Dir is the database directory. It is renamed if it is damaged, so its parent must be writable.
	Dir string
	// Store names the store in logs and in the store tag.
	Store string
	// Pebble's Logger and EventListener are set by Open; everything else is the caller's.
	Pebble pebble.Options
	// Load reads what the store keeps in memory. Damage it meets is damage found at startup.
	Load     func(*pebble.DB) error
	Now      time.Time
	Logger   *slog.Logger
	Registry *selfmetrics.Registry
}

// DB is an open database that knows whether it is damaged.
type DB struct {
	*pebble.DB
	dir, store string
	fs         vfs.FS
	log        *slog.Logger
	lock       *pebble.Lock
	opened     atomic.Bool
	fatal      atomic.Bool   // see Unusable
	stopped    chan struct{} // closed with fatal
	space      atomic.Int64

	broken       atomic.Pointer[error]
	corruptReads atomic.Int64
	logReadOnce  sync.Once
	quarantined  atomic.Int64

	bgMu   sync.Mutex
	seenBg map[string]bool
}

// Errors are logged by their text: Pebble's carry a stack trace that slog would print in full, burying the cause.

// Open opens the database in o.Dir, creating it if there is none. If the one there is damaged it is renamed aside and
// an empty one is opened. An error that is not damage (I/O, a held lock, a database written by a newer version) is
// returned and nothing is moved: setting a good database aside over a passing fault is the one mistake a quarantine
// cannot afford.
func Open(o Options) (*DB, error) {
	if o.Pebble.FS == nil {
		o.Pebble.FS = vfs.Default
	}
	d, walGap, cause, err := attempt(o)
	if err != nil {
		return nil, err
	}
	if cause != nil {
		// A new DB, not the first one again: what its background jobs found was about the database now set aside.
		if d, walGap, cause, err = attempt(o); err != nil || cause != nil {
			return nil, fmt.Errorf("%s: opening an empty database in place of the damaged one: %w", o.Store, errors.Join(err, cause))
		}
	}
	d.register(o.Registry, walGap)
	return d, nil
}

// attempt opens the database, or sets it aside and returns why it did. It holds the directory's lock from before the first
// look until the rename is done: a second ozyd on the same data_dir must not judge, or move, a database in use.
func attempt(o Options) (_ *DB, walGap bool, cause, err error) {
	d := &DB{dir: o.Dir, store: o.Store, fs: o.Pebble.FS, log: o.Logger, stopped: make(chan struct{})}
	if err := d.fs.MkdirAll(d.dir, 0o755); err != nil {
		return nil, false, nil, fmt.Errorf("%s: %w", d.store, err)
	}
	if d.lock, err = pebble.LockDirectory(d.dir, d.fs); err != nil {
		return nil, false, nil, fmt.Errorf("%s: locking %s: %w", d.store, d.dir, err)
	}
	defer func() {
		if cause != nil || err != nil {
			err = errors.Join(err, d.lock.Close())
		}
	}()
	if walGap, cause, err = d.inspect(); err != nil {
		return nil, false, nil, fmt.Errorf("%s: checking %s: %w", d.store, d.dir, err)
	}
	if cause == nil {
		if err = d.open(o); err == nil {
			// In this order, so that a failure just now is either logged by stop, which looks at opened, or seen here.
			d.opened.Store(true)
			if err = d.Unusable(); err == nil {
				return d, walGap, nil, nil
			}
		}
		if !isDamage(err) {
			return nil, false, nil, fmt.Errorf("%s: opening %s: %w", d.store, d.dir, err)
		}
		cause = err
	}
	if err := d.quarantine(cause, o.Now); err != nil {
		return nil, false, nil, err
	}
	if d.Unusable() != nil {
		// The half-open database was left behind (Do). It may still write to this path, and it holds the lock, so no new one can
		// be opened here by this process. The next one finds the path free.
		return nil, false, nil, fmt.Errorf("%s: %s failed while it was being opened and has been set aside; start ozyd again: %w", d.store, d.dir, cause)
	}
	return nil, false, cause, nil
}

// open runs under [Do] too: a disk that refuses the new manifest must be an error to whoever starts ozyd.
func (d *DB) open(o Options) error {
	opts := o.Pebble
	opts.Logger = logger{o.Logger, d.onFatal}
	opts.Lock = d.lock
	opts.EventListener = &pebble.EventListener{BackgroundError: d.background, WALCreated: d.walCreated}
	db, err := Do(d, func() (*pebble.DB, error) {
		db, err := pebble.Open(d.dir, &opts)
		if err != nil {
			return nil, err
		}
		if o.Load != nil {
			if err := o.Load(db); err != nil {
				return nil, errors.Join(err, db.Close())
			}
		}
		return db, nil
	})
	if err != nil {
		return err
	}
	d.DB = db
	return nil
}

func (d *DB) register(r *selfmetrics.Registry, walGap bool) {
	tag := "store:" + d.store
	r.GaugeFunc("ozy.store.quarantined", func() float64 { return float64(d.Quarantined()) }, tag)
	r.GaugeFunc("ozy.store.corrupt_reads", func() float64 { return float64(d.corruptReads.Load()) }, tag)
	gap := r.Gauge("ozy.store.wal_damaged", tag)
	if walGap {
		gap.Set(1)
	} else {
		gap.Set(0)
	}
}

// inspect looks at the database before Pebble touches it, for the damage Pebble would act on wrongly. cause is why it must
// be set aside, or nil. walGap says the write-ahead log is damaged in the middle: that is reported and not a reason to
// set the database aside, because a power cut can leave the same picture (pages of an unsynced log reach the disk in any
// order) and the tables are whole.
func (d *DB) inspect() (walGap bool, cause, err error) {
	names, err := d.fs.List(d.dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	hasData, versioned := false, false
	for _, name := range names {
		if name == markerName {
			b, err := d.read(name)
			if err != nil {
				return false, nil, err
			}
			return false, fmt.Errorf("marked as damaged by an earlier run: %s", b), nil
		}
		versioned = versioned || strings.HasPrefix(name, "marker.manifest.")
		hasData = hasData || strings.HasSuffix(name, ".sst")
		if num, isLog := strings.CutSuffix(name, ".log"); isLog {
			b, err := d.read(name)
			if err != nil {
				return false, nil, err
			}
			hasData = hasData || len(b) > 0
			n, _ := strconv.ParseUint(num, 10, 64)
			if at, gap := damagedInside(b, true, uint32(n)); gap { //nolint:gosec // the format keeps the low 32 bits
				walGap = true
				d.log.Error("the write-ahead log is damaged in the middle: what follows in it is lost (after a power cut this can be data that was never synced)",
					"store", d.store, "file", d.fs.PathJoin(d.dir, name), "offset", at, "bytes_after", len(b)-at)
			}
		}
	}
	// A format this build does not write keeps no CURRENT; Pebble decides whether it can read it.
	if versioned {
		return walGap, nil, nil
	}
	if !slices.Contains(names, "CURRENT") {
		if hasData {
			return walGap, errors.New("CURRENT is missing, and there is data"), nil
		}
		return walGap, nil, nil
	}
	b, err := d.read("CURRENT")
	if err != nil {
		return walGap, nil, err
	}
	manifest := strings.TrimSpace(string(b))
	if !slices.Contains(names, manifest) {
		return walGap, fmt.Errorf("CURRENT names %.40q, which is not there", manifest), nil
	}
	b, err = d.read(manifest)
	if err != nil {
		return walGap, nil, err
	}
	if at, gap := damagedInside(b, false, 0); gap {
		return walGap, fmt.Errorf("%s is damaged at byte %d, with whole records after it", manifest, at), nil
	}
	return walGap, nil, nil
}

func (d *DB) read(name string) ([]byte, error) {
	f, err := d.fs.Open(d.fs.PathJoin(d.dir, name))
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	return b, errors.Join(err, f.Close())
}

// isDamage reports whether an open failed because of the files' content. Pebble marks most of it; it does not mark a
// table that is missing or has the wrong size, so those are known by their text, which TestOpen_SetsADamagedDatabaseAside
// pins against the Pebble version in go.mod.
func isDamage(err error) bool {
	if pebble.IsCorruptionError(err) || errors.Is(err, errMissingTable) {
		return true
	}
	// One line per table that does not match. All must be about content: with an I/O error among them, nothing is known.
	tables := 0
	for _, line := range strings.Split(err.Error(), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.Contains(line, "object size mismatch") && !strings.Contains(line, "unknown to the objstorage provider") {
			return false
		}
		tables++
	}
	return tables > 0
}

func (d *DB) quarantine(cause error, now time.Time) error {
	to := fmt.Sprintf("%s%s%d", d.dir, QuarantineMark, now.Unix())
	for n := 2; ; n++ {
		if _, err := d.fs.Stat(to); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return fmt.Errorf("%s: setting %s aside: %w", d.store, d.dir, err)
		}
		to = fmt.Sprintf("%s%s%d-%d", d.dir, QuarantineMark, now.Unix(), n)
	}
	if err := d.fs.Rename(d.dir, to); err != nil {
		return fmt.Errorf("%s: %s is damaged (%w) and could not be set aside: %w", d.store, d.dir, cause, err)
	}
	// So that a repaired database can be renamed back and opened. If it stays, the next start says why.
	if err := d.fs.Remove(d.fs.PathJoin(to, markerName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		d.log.Warn("could not remove the damage marker; remove it before restoring this directory", "store", d.store, "dir", to, "error", err.Error())
	}
	if err := d.syncDir(d.fs.PathDir(d.dir)); err != nil {
		d.log.Warn("could not sync the data directory after setting a database aside", "store", d.store, "error", err.Error())
	}
	d.log.Error("database quarantined: its data is not served; ozyd started with an empty one",
		"store", d.store, "moved_to", to, "cause", cause.Error())
	return nil
}

func (d *DB) syncDir(dir string) error {
	f, err := d.fs.OpenDir(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// Quarantined is how many databases of this store are set aside, counted on disk each time so that it follows an
// operator who removes or restores one.
func (d *DB) Quarantined() int {
	names, err := d.fs.List(d.fs.PathDir(d.dir))
	if err != nil {
		return int(d.quarantined.Load())
	}
	n := 0
	for _, name := range names {
		if strings.HasPrefix(name, d.fs.PathBase(d.dir)+QuarantineMark) {
			n++
		}
	}
	d.quarantined.Store(int64(n))
	return n
}

// Note counts err if it is damage that a read met, logs the first, and returns it unchanged.
func (d *DB) Note(err error) error {
	if err != nil && pebble.IsCorruptionError(err) {
		d.corruptReads.Add(1)
		d.logReadOnce.Do(func() {
			d.log.Error("a read found damage; reads that reach it fail with an error (logged once)", "store", d.store, "dir", d.dir, "error", err.Error())
		})
	}
	return err
}

// CorruptReads is how many reads met damage.
func (d *DB) CorruptReads() int64 { return d.corruptReads.Load() }

// Do runs fn, which calls into Pebble, and returns what it returns. **Every call into an open database goes through here**
// (or through [DB.Write], for writes), because Pebble has answers that a server cannot use: when the disk refuses a write to
// its log or manifest, or a table is gone, it calls Fatalf, and goes on as if nothing had happened if that returns; or it panics
// with its main lock held, after which whatever takes that lock waits for ever: writes, but also closing an iterator, Metrics,
// Checkpoint and Close.
//
// So fn runs on a goroutine of its own, and its caller is let go when the database stops being usable, with an error. The
// goroutine may be left behind, stuck or still finishing: fn must hand its results over by returning them, and must not call back into its caller
// unless it can be told to stop. A panic that is a bug reaches the caller.
func Do[T any](d *DB, fn func() (T, error)) (T, error) {
	var zero T
	if err := d.Unusable(); err != nil {
		return zero, err
	}
	type result struct {
		v        T
		err      error
		panicked any
	}
	done := make(chan result, 1)
	go func() {
		var r result
		finished := false
		defer func() {
			if p := recover(); p != nil {
				if err, ok := diskError(p); ok {
					d.stop(err)
					r.err = d.Broken()
				} else {
					r.panicked = p
				}
			} else if !finished { // onFatal ended the goroutine
				if r = (result{err: d.Broken()}); r.err == nil {
					r.err = errors.New("pebbledir: the call ended without an answer")
				}
			}
			done <- r
		}()
		r.v, r.err = fn()
		finished = true
	}()
	select {
	case r := <-done:
		if r.panicked != nil {
			panic(r.panicked)
		}
		return r.v, r.err
	case <-d.stopped:
		return zero, d.Broken()
	}
}

// Write is [Do] for a write: it asks first whether the store still takes any.
func (d *DB) Write(fn func() error) error {
	if err := d.Broken(); err != nil {
		return err
	}
	_, err := Do(d, func() (struct{}, error) { return struct{}{}, fn() })
	return err
}

// diskError tells a panic about a failed write from one about a bug.
func diskError(p any) (error, bool) { //nolint:revive // the error is the value here, not the outcome
	err, ok := p.(error)
	var bug runtime.Error
	if !ok || errors.As(err, &bug) || errors.Is(err, pebble.ErrClosed) {
		return nil, false
	}
	return err, true
}

// CloseBatch closes b, which returns it to Pebble's pool, unless the database is unusable: a write that was let go may still
// be using it, and the pool is shared with the other store.
func (d *DB) CloseBatch(b *pebble.Batch) error {
	if d.fatal.Load() {
		return nil
	}
	return b.Close()
}

// stop makes the database unusable until a restart, which replays the log.
func (d *DB) stop(cause error) {
	broken := fmt.Errorf("%s: %w: %w", d.store, ErrBroken, cause)
	d.broken.CompareAndSwap(nil, &broken)
	if d.fatal.CompareAndSwap(false, true) {
		if d.opened.Load() { // before that, Open returns it
			d.log.Error("the database failed and cannot go on; this store takes no more reads or writes until a restart", "store", d.store, "dir", d.dir, "error", cause.Error())
		}
		close(d.stopped)
	}
}

// onFatal is Pebble saying it cannot continue. It must not return, and a panic on one of Pebble's own goroutines would end ozyd.
// So for what the disk did it stops the database and ends the goroutine it is on (whose deferred unlocks run); if that is one
// of [Do]'s, Do reports it. Nothing acknowledged is lost: the log is kept until a flush is recorded in the manifest.
//
// Anything else is a bug in Pebble or here, and panics.
func (d *DB) onFatal(msg string) {
	switch {
	case strings.HasPrefix(msg, "MANIFEST "), strings.HasPrefix(msg, "pebble: fatal commit error"), missingLog.MatchString(msg):
		d.stop(errors.New(msg))
		runtime.Goexit()
	case missingTable.MatchString(msg):
		err := fmt.Errorf("%w: %s", errMissingTable, strings.ReplaceAll(msg, "\n", " "))
		if err := d.mark(err); err != nil {
			d.log.Error("could not mark the database as damaged", "store", d.store, "error", err.Error())
		}
		d.stop(err)
		runtime.Goexit()
	}
	panic("pebble: " + msg)
}

var (
	digits          = regexp.MustCompile(`\d+`)
	errMissingTable = errors.New("a table is gone")
	missingTable    = regexp.MustCompile(`^\d+\.sst:\n`)
	// The next log file could not be made because its directory is gone: moved, or its mount lost.
	missingLog = regexp.MustCompile(`^\d+\.log:\n`)
)

// walCreated hears that the next log file could not be created just before Pebble panics about it with its main lock held.
func (d *DB) walCreated(i pebble.WALCreateInfo) {
	if i.Err != nil {
		d.stop(i.Err)
	}
}

// Unusable is nil, or why nothing may call into the database any more.
func (d *DB) Unusable() error {
	if d.fatal.Load() {
		return d.Broken()
	}
	return nil
}

// SpaceUsed is the database's size on disk, or the last known one if it is unusable.
func (d *DB) SpaceUsed() int64 {
	n, err := Do(d, func() (int64, error) { return int64(d.Metrics().DiskSpaceUsage()), nil }) //nolint:gosec // a size, never near 2^63
	if err != nil {
		return d.space.Load()
	}
	d.space.Store(n)
	return n
}

// Close closes the database. One that is unusable, or becomes so while it closes, is left as it is: what a restart needs is in the log.
func (d *DB) Close() error {
	_, err := Do(d, func() (struct{}, error) { return struct{}{}, d.DB.Close() })
	if d.Unusable() != nil {
		return err
	}
	return errors.Join(err, d.lock.Close())
}

// Broken is nil, or why the store takes no more writes. [DB.Write] asks it first: past this point Pebble cannot compact, and
// a write that waited for it would wait for ever.
func (d *DB) Broken() error {
	if p := d.broken.Load(); p != nil {
		return *p
	}
	return nil
}

// background hears of every failed flush and compaction. Pebble retries them at once, so it hears of each many times.
func (d *DB) background(err error) {
	if !pebble.IsCorruptionError(err) {
		d.bgMu.Lock()
		defer d.bgMu.Unlock()
		// Every retry writes a file with a new number, so the text without its numbers is what tells one failure from another.
		if kind := digits.ReplaceAllString(err.Error(), "N"); !d.seenBg[kind] {
			if d.seenBg == nil {
				d.seenBg = map[string]bool{}
			}
			d.seenBg[kind] = true
			d.log.Error("pebble: a flush or compaction failed and is retried (each kind of failure is logged once)", "store", d.store, "error", err.Error())
		}
		return
	}
	broken := fmt.Errorf("%s: %w: %w", d.store, ErrBroken, err)
	if !d.broken.CompareAndSwap(nil, &broken) {
		return
	}
	d.log.Error("a compaction found damage; this store takes no more writes until a restart, which sets the database aside", "store", d.store, "dir", d.dir, "error", err.Error())
	if err := d.mark(err); err != nil {
		d.log.Error("could not mark the database as damaged; the next start will not set it aside, and it will stop again", "store", d.store, "error", err.Error())
	}
}

func (d *DB) mark(cause error) error {
	f, err := d.fs.Create(d.fs.PathJoin(d.dir, markerName))
	if err != nil {
		return err
	}
	_, werr := io.WriteString(f, cause.Error())
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return d.syncDir(d.dir)
}

// logger sends Pebble's chatter to slog at debug.
type logger struct {
	l     *slog.Logger
	fatal func(msg string)
}

func (p logger) Infof(format string, args ...any) {
	p.l.Debug("pebble: " + fmt.Sprintf(format, args...))
}

func (p logger) Errorf(format string, args ...any) {
	p.l.Error("pebble: " + fmt.Sprintf(format, args...))
}

// Fatalf must not return: Pebble would carry on with a database it has just called unusable. See [DB.onFatal].
func (p logger) Fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	p.l.Error("pebble: fatal", "err", msg)
	p.fatal(msg)
}
