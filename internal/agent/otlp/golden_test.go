package otlp

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/logpipeline"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

var update = flag.Bool("update", false, "rewrite the .want.json files")

func newMapper(t testing.TB) mapper {
	t.Helper()
	r, err := logpipeline.NewRedactor(logpipeline.RedactConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return mapper{r}
}

// What real SDKs sent, all the way to the wire types. The captures are recreated
// by testdata/capture/run.sh; read the diff of the .want.json files after -update.
func TestGolden_RealSDKs(t *testing.T) {
	m := newMapper(t)
	files, _ := filepath.Glob("testdata/golden/*-*.*")
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, ".want.json") {
			continue
		}
		seen++
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		isJSON := strings.HasSuffix(file, ".json")
		var got any
		if strings.Contains(file, "-metrics.") {
			batches, bad, err := decode(body, isJSON, protoMetrics, jsonMetrics)
			if err != nil || bad != 0 || len(batches) != 1 {
				t.Fatalf("%s: %d batches, %d bad, %v", file, len(batches), bad, err)
			}
			sent := time.Unix(0, int64(batches[0].records[0].time))
			samples, refused := m.metrics(batches[0], newStreams(sent.Add(-time.Second)), sent)
			if len(refused) != 0 {
				t.Errorf("%s: refused %v", file, refused)
			}
			got = goldenSamples(samples)
		} else if strings.Contains(file, "-traces.") {
			batches, bad, err := decode(body, isJSON, protoTraces, jsonTraces)
			if err != nil || bad != 0 || len(batches) != 1 {
				t.Fatalf("%s: %d batches, %d bad, %v", file, len(batches), bad, err)
			}
			chunks, refused := m.spans(batches[0], wire.DecodeOptions{Now: time.Unix(0, int64(batches[0].records[0].end))})
			if len(refused) != 0 {
				t.Errorf("%s: refused %v", file, refused)
			}
			got = chunks
		} else {
			batches, bad, err := decode(body, isJSON, protoLogs, jsonLogs)
			if err != nil || bad != 0 || len(batches) != 1 {
				t.Fatalf("%s: %d batches, %d bad, %v", file, len(batches), bad, err)
			}
			logs, refused := m.logs(batches[0], "host-1", []string{"env:agent", "team:shop"}, time.Unix(0, int64(batches[0].records[0].observed)))
			if len(refused) != 0 {
				t.Errorf("%s: refused %v", file, refused)
			}
			got = logs
		}
		out, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, '\n')
		wantFile := strings.TrimSuffix(strings.TrimSuffix(file, ".json"), ".pb") + ".want.json"
		if *update {
			if err := os.WriteFile(wantFile, out, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if want, err := os.ReadFile(wantFile); err != nil || !bytes.Equal(out, want) {
			t.Errorf("%s: the mapping changed (%v); got\n%s", file, err, out)
		}
	}
	if seen != 7 {
		t.Errorf("%d captures, want 7", seen)
	}
}
