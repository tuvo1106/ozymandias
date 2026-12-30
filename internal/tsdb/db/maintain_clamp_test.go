package db

import (
	"errors"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
	"github.com/tuvo1106/ozymandias/pkg/wire"
)

func TestDB_CutBlockWillNotFreezeTheHeadAboveNow(t *testing.T) {
	const blockRange = time.Minute
	db, fake, _ := open(t, Options{BlockRange: blockRange, Retention: -1})
	now := fake.Now().UnixMilli()

	skew := int64(wire.MaxFutureSkew/time.Millisecond) / 2
	fill(t, db, ref("m", "host:ok"), now-3_000, 1_000, 3) // ..., now-1000
	fill(t, db, ref("m", "host:fast"), now+skew, 1_000, 121)

	// Until nothing is left: it is the cut after the first that could freeze the head ahead of the
	// clock.
	for i := 0; i < 8; i++ {
		err := db.CutBlock()
		if errors.Is(err, errNothingToCut) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	res, err := db.Append(ctx, []tsdb.SeriesSamples{{
		Series:  ref("m", "host:ok"),
		Samples: []tsdb.Sample{{T: now, V: 1}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Samples != 1 {
		t.Errorf("a sample at the current time was refused after the cut: %+v", res.Rejected)
	}
	if mv := db.head.MinValidTime(); mv > now {
		t.Errorf("the head's minimum valid time is %d, %dms above now — every real-time "+
			"sample is out of bounds until the clock reaches it", mv, mv-now)
	}
}
