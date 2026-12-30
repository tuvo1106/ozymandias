// Package fsutil holds the few file operations that several packages need and that are easy to get
// subtly wrong.
//
// Creating, renaming or deleting a file changes its directory, and the directory has an fsync of its
// own. After a power cut a file that was synced can still be missing, because the entry that names it
// was not: every store that publishes a file by renaming it calls [SyncDir] afterwards.
package fsutil
