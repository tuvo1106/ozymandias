package otlp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
