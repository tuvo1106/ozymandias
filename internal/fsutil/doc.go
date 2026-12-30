// Package fsutil holds the file operations that several packages share.
//
// A directory has an fsync of its own. After a power cut a file that was synced can still be missing,
// because the entry that names it was not: a store that publishes a file by renaming it calls
// [SyncDir] afterwards.
package fsutil
