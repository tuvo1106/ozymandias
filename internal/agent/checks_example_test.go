package agent_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/collector"
)

// dirSize is a complete check: how many files are waiting in a directory. It is the worked
// example of docs/extending.md, kept here so that it compiles and runs.
type dirSize struct {
	name string
	path string
}

func newDirSize(inst collector.Instance) (collector.Collector, error) {
	var cfg struct {
		Path string `yaml:"path"`
	}
	if err := inst.Decode(&cfg); err != nil {
		return nil, err
	}
	if inst.Discovered { // from a container's labels, but the path would be the agent's
		return nil, errors.New(inst.Name + ": configure dir_size in agent.d, not with labels")
	}
	if cfg.Path == "" {
		return nil, errors.New(inst.Name + ": path is required")
	}
	return &dirSize{name: inst.Name, path: cfg.Path}, nil
}

func (d *dirSize) Name() string            { return d.name }
func (d *dirSize) Interval() time.Duration { return 0 }

func (d *dirSize) Collect(_ context.Context, emit collector.Emit) error {
	entries, err := os.ReadDir(d.path)
	if err != nil {
		return err
	}
	emit(collector.Metric{Name: "dir.files", Kind: collector.Gauge, Value: float64(len(entries)), Tags: []string{"path:" + d.path}})
	return nil
}

// A check is a factory in the registry; the agent does the rest.
func Example_customCheck() {
	dir, _ := os.MkdirTemp("", "spool")
	defer func() { _ = os.RemoveAll(dir) }()
	_ = os.WriteFile(filepath.Join(dir, "job-1"), nil, 0o600)

	checks := collector.Registry{"dir_size": newDirSize}
	c, err := checks["dir_size"](collector.Instance{Check: "dir_size", Name: "dir_size:spool", Settings: map[string]any{"path": dir}})
	if err != nil {
		panic(err)
	}
	_ = c.Collect(context.Background(), func(m collector.Metric) { fmt.Println(c.Name(), m.Name, m.Kind, m.Value) })

	_, err = checks["dir_size"](collector.Instance{Name: "dir_size", Settings: map[string]any{"pth": dir}})
	fmt.Println(err != nil)
	_, err = checks["dir_size"](collector.Instance{Name: "dir_size", Discovered: true, Settings: map[string]any{"path": dir}})
	fmt.Println(err)
	// Output:
	// dir_size:spool dir.files gauge 1
	// true
	// dir_size: configure dir_size in agent.d, not with labels
}
