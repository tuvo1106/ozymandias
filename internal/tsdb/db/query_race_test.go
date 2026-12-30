package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

// A cut during a query must not hide samples from it, which holds only if Select reads the
// head before the blocks. Nothing is appended meanwhile, so any count but the one written is
// the bug.
func TestDB_AQueryNeverFallsIntoTheGapBetweenTheHeadAndANewBlock(t *testing.T) {
	const (
		nSeries    = 4
		totalTs    = 120_000
		blockRange = 10 * time.Second
		readers    = 4
	)
	db, _, _ := open(t, Options{BlockRange: blockRange, Retention: -1})

	refs := make([]tsdb.SeriesRef, nSeries)
	for i := range refs {
		refs[i] = ref("m", fmt.Sprintf("host:h%d", i))
	}
	batch := make([]tsdb.SeriesSamples, nSeries)
	var acked int64
	for ts := int64(0); ts < totalTs; ts++ {
		for i, r := range refs {
			batch[i] = tsdb.SeriesSamples{Series: r, Samples: []tsdb.Sample{{T: ts, V: float64(ts)}}}
		}
		res, err := db.Append(ctx, batch)
		if err != nil {
			t.Fatal(err)
		}
		acked += int64(res.Samples)
	}

	cuts := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(cuts)
		for {
			err := db.CutBlock()
			if errors.Is(err, errNothingToCut) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
		}
	}()

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-cuts:
					return
				default:
				}
				got, err := countSamplesErr(db)
				if err != nil {
					t.Error(err)
					return
				}
				if got != acked {
					t.Errorf("a query returned %d samples, want %d — it fell into the gap "+
						"between a block being published and the head being truncated", got, acked)
					return
				}
			}
		}()
	}
	wg.Wait()

	if got := countSamples(t, db); got != acked {
		t.Errorf("%d samples once everything has settled, want %d", got, acked)
	}
}

// TestDB_AMetadataQueryNeverFallsIntoTheSameGap is the metadata half of
// TestDB_AQueryNeverFallsIntoTheGapBetweenTheHeadAndANewBlock.
func TestDB_AMetadataQueryNeverFallsIntoTheSameGap(t *testing.T) {
	const (
		ranges     = 12
		perRange   = 10_000
		blockRange = 10 * time.Second
		readers    = 4
	)
	db, _, _ := open(t, Options{BlockRange: blockRange, Retention: -1})

	want := map[string]bool{"carrier": true}
	for r := 0; r < ranges; r++ {
		host := fmt.Sprintf("only%d", r)
		want[host] = true
		for ts := int64(r) * perRange; ts < int64(r+1)*perRange; ts++ {
			_, err := db.Append(ctx, []tsdb.SeriesSamples{
				{Series: ref("m", "host:"+host), Samples: []tsdb.Sample{{T: ts, V: 1}}},
				{Series: ref("m", "host:carrier"), Samples: []tsdb.Sample{{T: ts, V: 1}}},
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	cuts := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(cuts)
		for {
			err := db.CutBlock()
			if errors.Is(err, errNothingToCut) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
		}
	}()

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-cuts:
					return
				default:
				}
				got, err := db.TagValues(ctx, "m", "host", 0)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) != len(want) {
					t.Errorf("host has %d values during a cut, want %d: %v — a series was in "+
						"neither the block snapshot nor the head", len(got), len(want), got)
					return
				}
			}
		}()
	}
	wg.Wait()
}
