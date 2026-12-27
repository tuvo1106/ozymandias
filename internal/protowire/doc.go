// Package protowire reads and writes the protobuf wire format, without schemas
// or generated code: enough to decode the OpenTelemetry messages the agent
// receives, written by hand because seeing how it works is the point (ADR-0069).
//
// # The format
//
// An encoded message is a flat run of fields with no header, no length and no
// type names. Each field is a tag and a value. The tag is a varint holding the
// field number and, in its low three bits, the wire type:
//
//	tag = number<<3 | wire type
//
//	type 0  Varint   7 bits per byte, low bits first, high bit = "more follows"
//	type 1  Fixed64  8 bytes, little endian (double, fixed64)
//	type 2  Bytes    a varint length, then that many bytes (string, bytes, nested message)
//	type 5  Fixed32  4 bytes, little endian (float, fixed32)
//	3 and 4          start and end of a group: obsolete, skipped here
//
// So 08 96 01 is field 1, type 0, value 150. The wire type says how to find the
// end of a value but not what it means: a string and a nested message look the
// same, and only the reader's schema tells them apart. That is what makes the
// format extensible. A reader that meets a number it does not know can still
// step over it, so an old receiver accepts a new sender's messages.
//
// # Using it
//
// [Fields] yields the fields of one message in order. Switch on [Field.Key],
// which joins number and type, so that a known number with an unexpected type
// is treated as unknown (what the official library does) instead of misread:
//
//	const name = 1<<3 | protowire.Bytes
//
//	for f, err := range protowire.Fields(msg) {
//		if err != nil {
//			return err
//		}
//		switch f.Key {
//		case name:
//			s.Name = string(f.Bytes)
//		}
//	}
//
// A nested message is read by calling Fields again on its Bytes. Nothing is
// copied: Bytes aliases the input. Nothing is allocated either, so what a
// hostile message can cost is decided by the caller, which must bound how many
// records it builds: a two-byte field can become a struct of hundreds.
package protowire
