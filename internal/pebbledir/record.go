package pebbledir

import (
	"encoding/binary"
	"hash/crc32"
)

// Pebble writes its manifest and its write-ahead log as LevelDB "records": 32 KiB blocks of chunks, each chunk being
//
//	crc32c (4, masked) | length (2) | type (1) | [log number (4), in the write-ahead log only] | payload
//
// with the checksum over everything from the type on. A chunk never spans two blocks.
const (
	recordBlock  = 32 << 10
	headerLen    = 7
	walHeaderLen = 11
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// chunkAt returns the length of the whole chunk at b[at:], or 0 if there is none. wal chunks carry the number of
// their log, because the files are recycled and an old chunk after the end is whole and means nothing.
func chunkAt(b []byte, at int, wal bool, logNum uint32) int {
	end := min(len(b), (at/recordBlock+1)*recordBlock)
	header, first := headerLen, byte(1)
	if wal {
		header, first = walHeaderLen, 5
	}
	if at+header > end {
		return 0
	}
	n := header + int(binary.LittleEndian.Uint16(b[at+4:]))
	if typ := b[at+6]; typ < first || typ > first+3 || at+n > end {
		return 0
	}
	if wal && binary.LittleEndian.Uint32(b[at+7:]) != logNum {
		return 0
	}
	c := crc32.Checksum(b[at+6:at+n], castagnoli)
	if (c>>15|c<<17)+0xa282ead8 != binary.LittleEndian.Uint32(b[at:]) {
		return 0
	}
	return n
}

// damagedInside reports a bad chunk that has a good one somewhere after it, and where. A crash leaves at most a bad
// tail, so this is damage. A bad last chunk is not reported: it cannot be told from a write that was cut short.
func damagedInside(b []byte, wal bool, logNum uint32) (at int, damaged bool) {
	header := headerLen
	if wal {
		header = walHeaderLen
	}
	for at < len(b) {
		end := (at/recordBlock + 1) * recordBlock
		if end-at < header { // too short for a chunk: the writer pads and moves on
			at = end
			continue
		}
		n := chunkAt(b, at, wal, logNum)
		if n == 0 {
			break
		}
		at += n
	}
	if at >= len(b) {
		return 0, false
	}
	// The bad chunk's length may be what is damaged, so look at every byte of its block. Later blocks start with a chunk.
	for i := at + 1; i < min(len(b), (at/recordBlock+1)*recordBlock); i++ {
		if chunkAt(b, i, wal, logNum) > 0 {
			return at, true
		}
	}
	for i := (at/recordBlock + 1) * recordBlock; i < len(b); i += recordBlock {
		if chunkAt(b, i, wal, logNum) > 0 {
			return at, true
		}
	}
	return at, false
}
