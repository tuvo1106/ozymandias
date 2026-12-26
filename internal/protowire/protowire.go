package protowire

import (
	"encoding/binary"
	"errors"
	"iter"
)

// Wire types: the low three bits of a tag.
const (
	Varint  = 0
	Fixed64 = 1
	Bytes   = 2
	Fixed32 = 5

	startGroup = 3
	endGroup   = 4
)

// maxNumber is the largest field number the format allows (29 bits).
const maxNumber = 1<<29 - 1

// maxGroupDepth bounds nested groups. No current schema has any, so a deep nest
// is an attack on the skipper, not a message.
const maxGroupDepth = 32

// Errors a malformed message gives. All of them are final: the reader has lost
// its place, and nothing after the error can be trusted.
var (
	ErrTruncated = errors.New("protobuf: message ends in the middle of a field")
	ErrOverflow  = errors.New("protobuf: varint does not fit in 64 bits")
	ErrTag       = errors.New("protobuf: invalid field number or wire type")
	ErrGroup     = errors.New("protobuf: unbalanced or too deeply nested group")
)

// Field is one field of a message.
type Field struct {
	// Key is number<<3 | wire type.
	Key uint64
	// Uint is the value of a Varint, Fixed64 or Fixed32 field, as raw bits: a
	// signed int64 is int64(Uint) and a double is math.Float64frombits(Uint).
	Uint uint64
	// Bytes is the value of a Bytes field. It aliases the message.
	Bytes []byte
}

// Fields yields the fields of msg in order, repeated ones each time they occur.
// On a malformed message it yields one error and stops. Groups are skipped.
func Fields(msg []byte) iter.Seq2[Field, error] {
	return func(yield func(Field, error) bool) {
		for b := msg; len(b) > 0; {
			f, n, err := field(b)
			if err != nil {
				yield(Field{}, err)
				return
			}
			b = b[n:]
			switch f.Key & 7 {
			case endGroup:
				yield(Field{}, ErrGroup)
				return
			case startGroup:
				if n, err = skipGroup(b, f.Key>>3); err != nil {
					yield(Field{}, err)
					return
				}
				b = b[n:]
			default:
				if !yield(f, nil) {
					return
				}
			}
		}
	}
}

// field reads the field at the start of b and returns its size. For a group tag
// that is the tag alone.
func field(b []byte) (Field, int, error) {
	key, n, err := uvarint(b)
	if err != nil {
		return Field{}, 0, err
	}
	if num := key >> 3; num == 0 || num > maxNumber {
		return Field{}, 0, ErrTag
	}
	f := Field{Key: key}
	rest := b[n:]
	switch key & 7 {
	case Varint:
		v, m, err := uvarint(rest)
		if err != nil {
			return Field{}, 0, err
		}
		f.Uint = v
		n += m
	case Fixed64:
		if len(rest) < 8 {
			return Field{}, 0, ErrTruncated
		}
		f.Uint = binary.LittleEndian.Uint64(rest)
		n += 8
	case Fixed32:
		if len(rest) < 4 {
			return Field{}, 0, ErrTruncated
		}
		f.Uint = uint64(binary.LittleEndian.Uint32(rest))
		n += 4
	case Bytes:
		size, m, err := uvarint(rest)
		if err != nil {
			return Field{}, 0, err
		}
		// Compared as uint64: a size above MaxInt64 would turn negative as an int.
		if size > uint64(len(rest)-m) {
			return Field{}, 0, ErrTruncated
		}
		f.Bytes = rest[m : m+int(size) : m+int(size)]
		n += m + int(size)
	case startGroup, endGroup:
	default:
		return Field{}, 0, ErrTag
	}
	return f, n, nil
}

// skipGroup returns the size of a group's content and end tag. b starts after
// the start tag of group num. Nested groups must close in order.
func skipGroup(b []byte, num uint64) (int, error) {
	open := make([]uint64, 1, maxGroupDepth)
	open[0] = num
	for pos := 0; pos < len(b); {
		f, n, err := field(b[pos:])
		if err != nil {
			return 0, err
		}
		pos += n
		switch f.Key & 7 {
		case startGroup:
			if len(open) == maxGroupDepth {
				return 0, ErrGroup
			}
			open = append(open, f.Key>>3)
		case endGroup:
			if f.Key>>3 != open[len(open)-1] {
				return 0, ErrGroup
			}
			if open = open[:len(open)-1]; len(open) == 0 {
				return pos, nil
			}
		}
	}
	return 0, ErrTruncated
}

// uvarint reads a varint. Ten bytes hold 70 bits, so the tenth may only be 0 or
// 1. A padded encoding (80 00 for zero) is legal and accepted.
func uvarint(b []byte) (uint64, int, error) {
	var v uint64
	for i, c := range b {
		if i == 9 && c > 1 {
			return 0, 0, ErrOverflow
		}
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1, nil
		}
	}
	return 0, 0, ErrTruncated
}

// AppendUint appends a varint field, or nothing for zero: proto3 leaves a
// field with its default value out.
func AppendUint(b []byte, num int, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = binary.AppendUvarint(b, uint64(num)<<3|Varint)
	return binary.AppendUvarint(b, v)
}

// AppendBytes appends a string, bytes or nested message field. An empty one is
// written, not left out: for a nested message, present and absent differ.
func AppendBytes[T string | []byte](b []byte, num int, v T) []byte {
	b = binary.AppendUvarint(b, uint64(num)<<3|Bytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}
