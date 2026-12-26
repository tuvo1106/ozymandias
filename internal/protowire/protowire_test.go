package protowire

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	oracle "google.golang.org/protobuf/encoding/protowire"
	"pgregory.net/rapid"
)

func collect(msg []byte) ([]Field, error) {
	var out []Field
	for f, err := range Fields(msg) {
		if err != nil {
			return out, err
		}
		out = append(out, f)
	}
	return out, nil
}

// oracleFields is Fields written with the official library's low-level package.
// That package lets field numbers above the limit through and leaves refusing
// them to proto.Unmarshal, so the check is repeated here.
func oracleFields(msg []byte) ([]Field, bool) {
	var out []Field
	for len(msg) > 0 {
		num, typ, n := oracle.ConsumeTag(msg)
		if n < 0 || num > oracle.MaxValidNumber {
			return out, false
		}
		msg = msg[n:]
		f := Field{Key: uint64(num)<<3 | uint64(typ)}
		switch typ {
		case oracle.VarintType:
			f.Uint, n = oracle.ConsumeVarint(msg)
		case oracle.Fixed64Type:
			f.Uint, n = oracle.ConsumeFixed64(msg)
		case oracle.Fixed32Type:
			var v uint32
			v, n = oracle.ConsumeFixed32(msg)
			f.Uint = uint64(v)
		case oracle.BytesType:
			f.Bytes, n = oracle.ConsumeBytes(msg)
		default:
			inner, n := oracle.ConsumeGroup(num, msg)
			if typ != oracle.StartGroupType || n < 0 {
				return out, false
			}
			if _, ok := oracleFields(inner); !ok {
				return out, false
			}
			msg = msg[n:]
			continue
		}
		if n < 0 {
			return out, false
		}
		msg = msg[n:]
		out = append(out, f)
	}
	return out, true
}

func same(a, b []Field) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Key != b[i].Key || a[i].Uint != b[i].Uint || !bytes.Equal(a[i].Bytes, b[i].Bytes) {
			return false
		}
	}
	return true
}

func TestFields_ReadsWhatTheOfficialLibraryWrites(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var msg []byte
		var want []Field
		for range rapid.IntRange(0, 12).Draw(t, "fields") {
			num := oracle.Number(rapid.IntRange(1, maxNumber).Draw(t, "num"))
			switch typ := rapid.SampledFrom([]oracle.Type{0, 1, 2, 3, 5}).Draw(t, "type"); typ {
			case oracle.VarintType:
				v := rapid.Uint64().Draw(t, "varint")
				msg = oracle.AppendVarint(oracle.AppendTag(msg, num, typ), v)
				want = append(want, Field{Key: uint64(num)<<3 | Varint, Uint: v})
			case oracle.Fixed64Type:
				v := math.Float64bits(rapid.Float64().Draw(t, "double"))
				msg = oracle.AppendFixed64(oracle.AppendTag(msg, num, typ), v)
				want = append(want, Field{Key: uint64(num)<<3 | Fixed64, Uint: v})
			case oracle.Fixed32Type:
				v := rapid.Uint32().Draw(t, "fixed32")
				msg = oracle.AppendFixed32(oracle.AppendTag(msg, num, typ), v)
				want = append(want, Field{Key: uint64(num)<<3 | Fixed32, Uint: uint64(v)})
			case oracle.BytesType:
				v := rapid.SliceOfN(rapid.Byte(), 0, 300).Draw(t, "bytes")
				msg = oracle.AppendBytes(oracle.AppendTag(msg, num, typ), v)
				want = append(want, Field{Key: uint64(num)<<3 | Bytes, Bytes: v})
			case oracle.StartGroupType:
				inner := oracle.AppendVarint(oracle.AppendTag(nil, 7, oracle.VarintType), 5)
				msg = oracle.AppendGroup(oracle.AppendTag(msg, num, typ), num, inner)
			}
		}
		got, err := collect(msg)
		if err != nil || !same(got, want) {
			t.Fatalf("% x:\n got %+v (%v)\nwant %+v", msg, got, err, want)
		}
	})
}

func TestFields_MalformedMessages(t *testing.T) {
	ones := func(n int) string { return strings.Repeat("\xff", n) }
	for name, c := range map[string]struct {
		msg  string
		want error
	}{
		"tag cut short":                      {"\x80", ErrTruncated},
		"varint cut short":                   {"\x08\x96", ErrTruncated},
		"fixed64 cut short":                  {"\x09\x01\x02", ErrTruncated},
		"fixed32 cut short":                  {"\x0d\x01", ErrTruncated},
		"length past the end":                {"\x0a\x05abc", ErrTruncated},
		"length above MaxInt64":              {"\x0a" + ones(9) + "\x01abc", ErrTruncated},
		"varint of 65 bits":                  {"\x08" + ones(9) + "\x02", ErrOverflow},
		"varint of 11 bytes":                 {"\x08" + ones(10) + "\x01", ErrOverflow},
		"field number 0":                     {"\x00\x01", ErrTag},
		"field number 2^29":                  {"\x80\x80\x80\x80\x10\x01", ErrTag},
		"wire type 6":                        {"\x0e", ErrTag},
		"wire type 7":                        {"\x0f", ErrTag},
		"end of a group that never began":    {"\x0c", ErrGroup},
		"group closed by another number":     {"\x0b\x14", ErrGroup},
		"group that never ends":              {"\x0b\x08\x01", ErrTruncated},
		"groups nested past the limit":       {strings.Repeat("\x0b", maxGroupDepth+1), ErrGroup},
		"a malformed field inside a group":   {"\x0b\x0a\x05a", ErrTruncated},
		"an error after a field that was ok": {"\x08\x01\x0f", ErrTag},
	} {
		if _, err := collect([]byte(c.msg)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestFields_LargestValues(t *testing.T) {
	got, err := collect([]byte("\x08" + strings.Repeat("\xff", 9) + "\x01"))
	if err != nil || got[0].Uint != math.MaxUint64 {
		t.Errorf("%+v %v", got, err)
	}
	if got, err := collect([]byte("\x08\x80\x00")); err != nil || got[0].Uint != 0 {
		t.Errorf("a padded zero: %+v %v", got, err)
	}
}

func TestFields_StopsWhenTheCallerDoes(t *testing.T) {
	n := 0
	for range Fields([]byte("\x08\x01\x08\x02\x08\x03")) {
		n++
		break
	}
	if n != 1 {
		t.Errorf("%d fields after a break", n)
	}
}

// Appending to a field's bytes must not write over the field after it.
func TestFields_BytesCannotGrowIntoTheMessage(t *testing.T) {
	msg := []byte("\x0a\x01a\x08\x05")
	got, _ := collect(msg)
	_ = append(got[0].Bytes, 'X')
	if msg[3] != 0x08 {
		t.Error("the next field was overwritten")
	}
}

func TestAppend_IsWhatTheOfficialLibraryWrites(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		num, v, s := rapid.IntRange(1, maxNumber).Draw(t, "num"), rapid.Uint64Min(1).Draw(t, "v"), rapid.String().Draw(t, "s")
		got := AppendBytes(AppendUint(nil, num, v), num, s)
		want := oracle.AppendVarint(oracle.AppendTag(nil, oracle.Number(num), oracle.VarintType), v)
		want = oracle.AppendString(oracle.AppendTag(want, oracle.Number(num), oracle.BytesType), s)
		if !bytes.Equal(got, want) {
			t.Fatalf("% x, want % x", got, want)
		}
	})
	if b := AppendUint(nil, 1, 0); len(b) != 0 {
		t.Errorf("a zero was written: % x", b)
	}
}

func FuzzFields(f *testing.F) {
	for _, s := range []string{"\x08\x96\x01", "\x0a\x03abc", "\x0b\x08\x01\x0c", "\x0d\x01\x02\x03\x04", "\x0a\xff\xff\xff\xff\xff\xff\xff\xff\xff\x01"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, msg []byte) {
		got, err := collect(msg)
		want, ok := oracleFields(msg)
		// The official library allows far deeper groups. Everything else must agree.
		if errors.Is(err, ErrGroup) && ok {
			if len(msg) < maxGroupDepth {
				t.Fatalf("refused a short message the official library reads: % x", msg)
			}
			return
		}
		if (err == nil) != ok {
			t.Fatalf("% x: err = %v, the official library accepts: %v", msg, err, ok)
		}
		if !same(got, want) {
			t.Fatalf("% x:\n got %+v\nwant %+v", msg, got, want)
		}
	})
}

func BenchmarkFields(b *testing.B) {
	var msg []byte
	for i := range 1000 {
		msg = AppendBytes(AppendUint(msg, 1, uint64(i)*1e6+1), 2, "service.name")
	}
	b.SetBytes(int64(len(msg)))
	b.ReportAllocs()
	for b.Loop() {
		for _, err := range Fields(msg) {
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}
