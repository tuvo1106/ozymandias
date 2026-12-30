package host

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"

	"github.com/tuvo1106/ozymandias/internal/agent/collector"
	"github.com/tuvo1106/ozymandias/internal/clock"
)

// Source is where the collector reads the machine from. It is gopsutil's
// API, narrowed to what is used, so tests can supply canned readings (and
// readings no real machine will produce on demand: a counter reset, an
// interface appearing, a partition that cannot be read). A reading the
// platform cannot provide is an error wrapping [errors.ErrUnsupported].
type Source interface {
	CPUTimes(ctx context.Context) (cpu.TimesStat, error)
	Load(ctx context.Context) (*load.AvgStat, error)
	VirtualMemory(ctx context.Context) (*mem.VirtualMemoryStat, error)
	SwapMemory(ctx context.Context) (*mem.SwapMemoryStat, error)
	Partitions(ctx context.Context) ([]disk.PartitionStat, error)
	DiskUsage(ctx context.Context, path string) (*disk.UsageStat, error)
	DiskIO(ctx context.Context) (map[string]disk.IOCountersStat, error)
	NetIO(ctx context.Context) ([]net.IOCountersStat, error)
	Uptime(ctx context.Context) (uint64, error)
}

// Options configures the host collector.
type Options struct {
	// Interval is how often to run; zero means the scheduler's default.
	Interval time.Duration
	// ExcludeInterfaces skips network interfaces whose name matches any of
	// these (the agent's default is config.DefaultExcludeInterfaces).
	ExcludeInterfaces []*regexp.Regexp
	// Source defaults to the real machine (gopsutil).
	Source Source
	Clock  clock.Clock // default clock.Real()
}

// pseudoFS are filesystem types that can have a path for a device but no
// disk worth reporting: squashfs is a read-only image (a snap on Ubuntu),
// devtmpfs is memory.
var pseudoFS = map[string]bool{"devtmpfs": true, "squashfs": true}

// Collector reports the machine the agent runs on: CPU, load, memory, swap,
// disks, disk I/O, network and uptime (docs/metrics-catalog.md, system.*).
type Collector struct {
	iv      time.Duration
	exclude []*regexp.Regexp
	src     Source
	clock   clock.Clock
	rates   *collector.Rates
	// prevCPU is the last CPU reading; percentages need two.
	prevCPU *cpu.TimesStat
}

var _ collector.Collector = (*Collector)(nil)

// New returns a host collector.
func New(opts Options) *Collector {
	if opts.Source == nil {
		opts.Source = gopsutil{}
	}
	if opts.Clock == nil {
		opts.Clock = clock.Real()
	}
	return &Collector{iv: opts.Interval, exclude: opts.ExcludeInterfaces, src: opts.Source, clock: opts.Clock, rates: collector.NewRates()}
}

// Name implements [collector.Collector].
func (c *Collector) Name() string { return "host" }

// Interval implements [collector.Collector].
func (c *Collector) Interval() time.Duration { return c.iv }

// Collect reads every group. A group that fails does not stop the others:
// its error joins the returned one and the rest are still emitted. A group
// the platform does not support ([errors.ErrUnsupported], e.g. disk I/O in
// a cgo-less macOS build) is skipped silently — it is not a failure of
// this run, and would otherwise be "logged once" forever.
func (c *Collector) Collect(ctx context.Context, emit collector.Emit) error {
	now := c.clock.Now()
	defer c.rates.Sweep(now)
	var errs []error
	for _, g := range []struct {
		name string
		fn   func(context.Context, collector.Emit, time.Time) error
	}{
		// Disk space last: statfs can take seconds, and would skew the rates.
		{"cpu", c.cpu}, {"io", c.io}, {"net", c.net}, {"load", c.load},
		{"memory", c.memory}, {"swap", c.swap}, {"uptime", c.uptime}, {"disk", c.disk},
	} {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		if err := g.fn(ctx, emit, c.clock.Now()); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			errs = append(errs, fmt.Errorf("%s: %w", g.name, err))
		}
	}
	return errors.Join(errs...)
}

func gauge(emit collector.Emit, name string, v float64, tags ...string) {
	emit(collector.Metric{Name: name, Kind: collector.Gauge, Value: v, Tags: tags})
}

// total is all the CPU time accounted. Not gopsutil's Total, which adds Guest and GuestNice
// although Linux already counts them in User and Nice.
func total(t cpu.TimesStat) float64 {
	return t.User + t.Nice + t.System + t.Idle + t.Iowait + t.Irq + t.Softirq + t.Steal
}

// cpu reports percentages of all cores together, since the previous run. user includes nice
// and system the interrupts, so that the five add up to 100.
func (c *Collector) cpu(ctx context.Context, emit collector.Emit, _ time.Time) error {
	cur, err := c.src.CPUTimes(ctx)
	if err != nil {
		return err
	}
	prev := c.prevCPU
	c.prevCPU = &cur
	if prev == nil {
		return nil
	}
	d := total(cur) - total(*prev)
	// Counters can go back: a VM restore, an unplugged core.
	if d <= 0 {
		return nil
	}
	pct := func(cur, prev float64) float64 { return max(0, (cur-prev)/d*100) }
	gauge(emit, "system.cpu.user", pct(cur.User+cur.Nice, prev.User+prev.Nice))
	gauge(emit, "system.cpu.system", pct(cur.System+cur.Irq+cur.Softirq, prev.System+prev.Irq+prev.Softirq))
	gauge(emit, "system.cpu.idle", pct(cur.Idle, prev.Idle))
	gauge(emit, "system.cpu.iowait", pct(cur.Iowait, prev.Iowait))
	gauge(emit, "system.cpu.stolen", pct(cur.Steal, prev.Steal))
	return nil
}

func (c *Collector) load(ctx context.Context, emit collector.Emit, _ time.Time) error {
	l, err := c.src.Load(ctx)
	if err != nil {
		return err
	}
	gauge(emit, "system.load.1", l.Load1)
	gauge(emit, "system.load.5", l.Load5)
	gauge(emit, "system.load.15", l.Load15)
	return nil
}

// memory reports bytes. usable is MemAvailable, not free, which is near zero on any healthy
// Linux box.
func (c *Collector) memory(ctx context.Context, emit collector.Emit, _ time.Time) error {
	m, err := c.src.VirtualMemory(ctx)
	if err != nil {
		return err
	}
	gauge(emit, "system.mem.total", float64(m.Total))
	gauge(emit, "system.mem.used", float64(m.Used))
	gauge(emit, "system.mem.free", float64(m.Free))
	gauge(emit, "system.mem.usable", float64(m.Available))
	if m.Total > 0 {
		gauge(emit, "system.mem.pct_usable", float64(m.Available)/float64(m.Total))
	}
	return nil
}

func (c *Collector) swap(ctx context.Context, emit collector.Emit, _ time.Time) error {
	s, err := c.src.SwapMemory(ctx)
	if err != nil {
		return err
	}
	gauge(emit, "system.swap.total", float64(s.Total))
	gauge(emit, "system.swap.used", float64(s.Used))
	gauge(emit, "system.swap.free", float64(s.Free))
	if s.Total > 0 {
		gauge(emit, "system.swap.pct_free", float64(s.Free)/float64(s.Total))
	}
	return nil
}

// disk reports space once per block device. A device under /dev/ is the whole filter: it drops
// pseudo filesystems, network mounts (whose statfs can hang) and folders shared into a VM. It
// keeps bind mounts, the only way a container sees the real disk; gopsutil's physical-only
// listing drops them.
func (c *Collector) disk(ctx context.Context, emit collector.Emit, _ time.Time) error {
	parts, err := c.src.Partitions(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	failed := map[string]error{}
	var order []string
	for _, p := range parts {
		if !strings.HasPrefix(p.Device, "/dev/") || pseudoFS[p.Fstype] {
			continue
		}
		dev, apfs := p.Device, false
		if p.Fstype == "apfs" {
			dev, apfs = apfsContainer(p.Device), true
		}
		if seen[dev] {
			continue
		}
		u, err := c.src.DiskUsage(ctx, p.Mountpoint)
		if err != nil {
			if _, ok := failed[dev]; !ok {
				order = append(order, dev)
			}
			failed[dev] = fmt.Errorf("%s: %w", p.Mountpoint, err)
			continue
		}
		if u.Total == 0 {
			delete(failed, dev)
			continue
		}
		seen[dev] = true
		delete(failed, dev)
		// df's definitions: root-reserved space is in neither.
		used, inUse := float64(u.Used), u.UsedPercent/100
		if apfs {
			// Every volume reports the container's total and free, but only its own used.
			used = float64(u.Total - min(u.Free, u.Total))
			inUse = used / (used + float64(u.Free))
		}
		tag := "device:" + dev
		gauge(emit, "system.disk.total", float64(u.Total), tag)
		gauge(emit, "system.disk.used", used, tag)
		gauge(emit, "system.disk.free", float64(u.Free), tag)
		gauge(emit, "system.disk.in_use", inUse, tag)
	}
	var errs []error
	for _, dev := range order {
		if err, ok := failed[dev]; ok {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// apfsVolume matches an APFS volume's device, /dev/diskNsM or
// /dev/diskNsMsK (a snapshot of a volume).
var apfsVolume = regexp.MustCompile(`^(/dev/disk[0-9]+)s[0-9]+(s[0-9]+)?$`)

// apfsContainer maps an APFS volume to its container, /dev/diskN: every volume reports the
// container's size and free space.
func apfsContainer(device string) string {
	if m := apfsVolume.FindStringSubmatch(device); m != nil {
		return m[1]
	}
	return device
}

// virtualBlock are Linux block devices that are not disks, or are built on disks reported
// themselves (dm, md), whose writes would count twice.
var virtualBlock = regexp.MustCompile(`^(loop|ram|zram|sr|fd|dm-|md)[0-9]+$`)

// partitionOf reports whether name is a partition of a disk in the set. The kernel counts its
// I/O on the disk too.
func partitionOf(name string, all map[string]disk.IOCountersStat) bool {
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	if i == len(name) || i == 0 {
		return false
	}
	parent := name[:i]
	if _, ok := all[parent]; ok {
		return true
	}
	if strings.HasSuffix(parent, "p") {
		_, ok := all[parent[:len(parent)-1]]
		return ok
	}
	return false
}

// rate emits the per-second rate of a cumulative counter, if there is one.
func (c *Collector) rate(emit collector.Emit, key, name string, v float64, at time.Time, tag string) {
	if r, ok := c.rates.Observe(key+"\x00"+name, v, at); ok {
		emit(collector.Metric{Name: name, Kind: collector.Rate, Value: r, Tags: []string{tag}})
	}
}

// io reports disk operations and kilobytes per second, per whole physical
// disk. See virtualBlock and partitionOf for what is left out, and why.
func (c *Collector) io(ctx context.Context, emit collector.Emit, now time.Time) error {
	counters, err := c.src.DiskIO(ctx)
	if err != nil {
		return err
	}
	for dev, s := range counters {
		if virtualBlock.MatchString(dev) || partitionOf(dev, counters) {
			continue
		}
		tag, key := "device:"+dev, "io:"+dev
		c.rate(emit, key, "system.io.r_s", float64(s.ReadCount), now, tag)
		c.rate(emit, key, "system.io.w_s", float64(s.WriteCount), now, tag)
		c.rate(emit, key, "system.io.rkb_s", float64(s.ReadBytes)/1024, now, tag)
		c.rate(emit, key, "system.io.wkb_s", float64(s.WriteBytes)/1024, now, tag)
	}
	return nil
}

// net reports traffic per interface. An interface that has never moved a
// packet is skipped, and so is one matching ExcludeInterfaces: eight series
// each, and a Mac has a dozen virtual ones.
func (c *Collector) net(ctx context.Context, emit collector.Emit, now time.Time) error {
	ifs, err := c.src.NetIO(ctx)
	if err != nil {
		return err
	}
	for _, s := range ifs {
		if s.PacketsRecv == 0 && s.PacketsSent == 0 || c.excluded(s.Name) {
			continue
		}
		tag, key := "interface:"+s.Name, "net:"+s.Name
		for _, m := range []struct {
			name string
			v    uint64
		}{
			{"system.net.bytes_rcvd", s.BytesRecv},
			{"system.net.bytes_sent", s.BytesSent},
			{"system.net.packets_in.count", s.PacketsRecv},
			{"system.net.packets_out.count", s.PacketsSent},
			{"system.net.packets_in.error", s.Errin},
			{"system.net.packets_out.error", s.Errout},
			{"system.net.packets_in.drop", s.Dropin},
			{"system.net.packets_out.drop", s.Dropout},
		} {
			c.rate(emit, key, m.name, float64(m.v), now, tag)
		}
	}
	return nil
}

func (c *Collector) excluded(name string) bool {
	for _, re := range c.exclude {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

func (c *Collector) uptime(ctx context.Context, emit collector.Emit, _ time.Time) error {
	u, err := c.src.Uptime(ctx)
	if err != nil {
		return err
	}
	gauge(emit, "system.uptime", float64(u))
	return nil
}

// gopsutil is the real Source.
type gopsutil struct{}

// notImplemented is the text of gopsutil's error, which lives in an internal package and
// cannot be matched with errors.Is.
const notImplemented = "not implemented yet"

// supported translates gopsutil's "this platform can't" into the standard
// library's, so the collector does not depend on an error string.
func supported[T any](v T, err error) (T, error) {
	if err != nil && strings.Contains(err.Error(), notImplemented) {
		return v, fmt.Errorf("%w: %w", errors.ErrUnsupported, err)
	}
	return v, err
}

func (gopsutil) CPUTimes(ctx context.Context) (cpu.TimesStat, error) {
	ts, err := supported(cpu.TimesWithContext(ctx, false))
	if err != nil {
		return cpu.TimesStat{}, err
	}
	if len(ts) == 0 {
		return cpu.TimesStat{}, errors.New("no CPU times reported")
	}
	return ts[0], nil
}

func (gopsutil) Load(ctx context.Context) (*load.AvgStat, error) {
	return supported(load.AvgWithContext(ctx))
}

func (gopsutil) VirtualMemory(ctx context.Context) (*mem.VirtualMemoryStat, error) {
	return supported(mem.VirtualMemoryWithContext(ctx))
}

func (gopsutil) SwapMemory(ctx context.Context) (*mem.SwapMemoryStat, error) {
	return supported(mem.SwapMemoryWithContext(ctx))
}

// Partitions lists every mount (all=true); the collector filters. See
// Collector.disk for why gopsutil's physical-only listing is not enough.
func (gopsutil) Partitions(ctx context.Context) ([]disk.PartitionStat, error) {
	return supported(disk.PartitionsWithContext(ctx, true))
}

func (gopsutil) DiskUsage(ctx context.Context, path string) (*disk.UsageStat, error) {
	return supported(disk.UsageWithContext(ctx, path))
}

func (gopsutil) DiskIO(ctx context.Context) (map[string]disk.IOCountersStat, error) {
	return supported(disk.IOCountersWithContext(ctx))
}

func (gopsutil) NetIO(ctx context.Context) ([]net.IOCountersStat, error) {
	return supported(net.IOCountersWithContext(ctx, true))
}

func (gopsutil) Uptime(ctx context.Context) (uint64, error) {
	return supported(host.UptimeWithContext(ctx))
}
