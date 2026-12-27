package otlp

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/agent/aggregator"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

func seed(f *testing.F, pattern string) {
	files, _ := filepath.Glob("testdata/golden/" + pattern)
	for _, file := range files {
		if strings.HasSuffix(file, ".want.json") {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
}

func FuzzProto(f *testing.F) {
	seed(f, "*.pb")
	m := newMapper(f)
	f.Fuzz(func(t *testing.T, b []byte) { fuzzBody(t, m, b, false) })
}

func FuzzJSON(f *testing.F) {
	seed(f, "node-*.json")
	m := newMapper(f)
	f.Fuzz(func(t *testing.T, b []byte) { fuzzBody(t, m, b, true) })
}

func FuzzMetrics(f *testing.F) {
	seed(f, "node-metrics.json")
	seed(f, "python-metrics.pb")
	m := newMapper(f)
	f.Fuzz(func(t *testing.T, body []byte) {
		for _, isJSON := range []bool{true, false} {
			batches, _, err := decode(body, isJSON, protoMetrics, jsonMetrics)
			if err != nil {
				continue
			}
			s := newStreams(now)
			for _, b := range batches {
				samples, refused := m.metrics(b, s, now)
				if len(samples)+len(refused) > len(b.records) {
					t.Fatalf("%d samples and %d refusals from %d points", len(samples), len(refused), len(b.records))
				}
				for _, x := range samples {
					if x.Kind == aggregator.Counter && x.Value < 0 || math.IsNaN(x.Value) || len(x.Tags) > wire.MaxTagsPerPoint {
						t.Fatalf("%+v", x)
					}
				}
			}
		}
	})
}
