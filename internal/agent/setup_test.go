package agent

import (
	"net"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/agent/config"
)

// brokenConfig fails at the last step of New, on an OTLP port that is taken.
func brokenConfig(t *testing.T) config.Agent {
	t.Helper()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	cfg := testConfig()
	cfg.OTLP.Enabled, cfg.OTLP.Addr = true, busy.Addr().String()
	return cfg
}

func TestNew_AFailedStartReleasesTheStatsdPort(t *testing.T) {
	free, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := brokenConfig(t)
	cfg.Statsd.Addr = free.LocalAddr().String()
	_ = free.Close()
	for i := range 2 {
		if _, err := New(cfg, Options{Logger: quiet}); err == nil || !strings.Contains(err.Error(), "otlp") {
			t.Fatalf("start %d: %v, want the OTLP port's error", i+1, err)
		}
	}
}

func TestNew_AFailedStartClosesTheDiskBuffer(t *testing.T) {
	cfg := brokenConfig(t)
	cfg.Forwarder.BufferPath = t.TempDir()
	runtime.GC() // or files that earlier tests dropped would be closed during the count
	before := openFiles(t)
	const starts = 20
	for range starts {
		if _, err := New(cfg, Options{Logger: quiet}); err == nil {
			t.Fatal("the agent started")
		}
	}
	// Not zero: the runtime may open a file of its own.
	if n := openFiles(t) - before; n >= starts {
		t.Errorf("%d failed starts left %d files open", starts, n)
	}
}

func openFiles(t *testing.T) int {
	t.Helper()
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Skip(err)
	}
	return len(fds)
}
