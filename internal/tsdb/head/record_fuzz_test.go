package head

import (
	"encoding/binary"
	"runtime"
	"testing"

	"github.com/tuvo1106/ozymandias/internal/tsdb"
)

func TestDecodeSeries_ATagCountCannotReserveMoreThanTheRecord(t *testing.T) {
	const size = 1 << 20
	rec := binary.AppendUvarint(nil, 1)
	rec = binary.AppendUvarint(rec, 0)
	rec = binary.AppendUvarint(rec, size)
	rec = append(rec, make([]byte, size-len(rec))...)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, _, _ = decodeSeries(rec)
	runtime.ReadMemStats(&after)

	if grew := after.TotalAlloc - before.TotalAlloc; grew > 4*size {
		t.Errorf("decoding a %d-byte record allocated %d bytes (%.1fx); the tag count "+
			"it claimed was reserved before any of it was parsed", size, grew, float64(grew)/size)
	}
}

// TestDecodeSeries_TheBoundStillAcceptsRealRecords guards the other side: the tightened bound
// must not reject anything encodeSeries produces.
func TestDecodeSeries_TheBoundStillAcceptsRealRecords(t *testing.T) {
	ref := tsdb.SeriesRef{Metric: "", Tags: []tsdb.Tag{{Key: "a", Value: "b"}, {Key: "c", Value: "d"}}}
	id, got, err := decodeSeries(encodeSeries(nil, 7, ref))
	if err != nil {
		t.Fatal(err)
	}
	if id != 7 || len(got.Tags) != 2 {
		t.Errorf("decoded id %d with %d tags, want 7 and 2", id, len(got.Tags))
	}
}

// FuzzRecordDecoders. decodeSeries and decodeSamples read bytes that came off a disk and have
// only been checked by the WAL's own crc, which says the record arrived as it was written —
// not that what was written made sense.
func FuzzRecordDecoders(f *testing.F) {
	f.Add(encodeSeries(nil, 1, tsdb.SeriesRef{Metric: "m", Tags: []tsdb.Tag{{Key: "host", Value: "a"}}}))
	f.Add(encodeSamples(nil, []Sample{{ID: 1, T: 1, V: 1}, {ID: 2, T: 2, V: 2}}))
	f.Add([]byte{})
	f.Add(binary.AppendUvarint(binary.AppendUvarint(binary.AppendUvarint(nil, 1), 0), 1<<40))
	f.Add(binary.AppendUvarint(nil, ^uint64(0)))

	f.Fuzz(func(t *testing.T, rec []byte) {
		if _, ref, err := decodeSeries(rec); err == nil {
			if 2*len(ref.Tags) > len(rec) {
				t.Fatalf("accepted %d tags from a %d-byte record", len(ref.Tags), len(rec))
			}
		}
		if out, err := decodeSamples(rec, nil); err == nil {
			if 3*len(out) > len(rec)+3 {
				t.Fatalf("accepted %d samples from a %d-byte record", len(out), len(rec))
			}
		}
	})
}
