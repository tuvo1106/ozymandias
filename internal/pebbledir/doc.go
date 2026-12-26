// Package pebbledir opens a Pebble database that may be damaged on disk, for the stores built on one
// (traces and sketches). ADR-0067.
//
// # The mental model
//
// Pebble keeps a few kinds of file, and damage to each looks different from outside:
//
//   - Tables (*.sst) hold the data. Each block has a checksum, read only when something reads the block.
//     A table that is missing or the wrong size stops the open; one with a flipped bit does not.
//   - The manifest is the list of live tables, as a log of edits, and CURRENT names the manifest in use.
//   - The write-ahead log (*.log) holds what no table has yet.
//
// Pebble reports some of that damage, and gets three cases wrong for a server that has to keep running:
//
//   - A flipped bit in a table fails every compaction that includes it, and Pebble retries for ever. Nothing is
//     compacted, and a few flushes later every write blocks. A restart changes nothing.
//   - A bad record in the manifest or the write-ahead log reads as the end of that log, because a crash can leave a
//     half-written last record. Damage in the middle therefore drops everything after it, silently, and tables the
//     manifest no longer lists are deleted as garbage.
//   - A missing CURRENT looks like a new database, and creating that overwrites the manifest of the old one.
//
// So [Open] looks before Pebble does. A damaged database is renamed aside, whole, and an empty one takes its place:
// one store starts again with no history, and everything else ozyd holds is served. Nothing is deleted. Unlike a
// TSDB block, which covers its own two hours, a Pebble table cannot be taken out alone: tables overlap, and a
// deletion in one hides a value in another, so removing one can bring deleted data back.
//
// The other thing Pebble leaves to its caller is a disk that refuses a write to its log or manifest. It calls that fatal: the
// process should exit, and if the hook it calls returns, the commit reports success. [Do], which every call goes through, makes it an error.
//
// Damage met while running is handled by where it is met. A read fails and is counted ([DB.Note]). A compaction
// stops the store for writes ([DB.Broken]) before they would block, and leaves a marker, so that the next start sets
// the database aside.
package pebbledir
