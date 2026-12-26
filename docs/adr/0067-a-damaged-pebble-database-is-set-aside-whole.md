# ADR-0067: A damaged Pebble database is set aside whole

- **Status:** Accepted
- **Date:** 2026-12-26

## Context

ADR-0064 gave the metric store a rule for damage: detected, set aside, the rest served, loud. It left out the trace and sketch
stores, saying that Pebble has "its own corruption handling". Damaging each kind of file showed what that handling is (Pebble 1.1.5):

| Damage | What happened |
|---|---|
| A table cut short, empty or missing; a bad `CURRENT`; a manifest missing or bad at its start; a bad `OPTIONS` | ozyd did not start |
| A flipped bit in a table | Opened. Reads that met it failed. **The first compaction that met it was retried for ever (190 times a second), and after 3 MB of writes every write blocked.** A restart changed nothing |
| A flipped bit inside the manifest | Opened, **one table silently gone**, its file then deleted as garbage |
| A flipped bit inside the write-ahead log | Opened, everything after it silently gone |
| `CURRENT` missing | Taken for a new database, and **the old manifest overwritten** |

## Decision

Both stores open through `internal/pebbledir`, which looks at the files before Pebble does.

- **At startup a damaged database is renamed to `<dir>.corrupt-<unix>`, whole, and an empty one takes its place.** Nothing is deleted or
  edited. Damage is: what Pebble marks as corruption, a table it reports missing or of the wrong size, a manifest that `CURRENT` names and is not there, a
  missing `CURRENT` next to data, and a bad manifest record with whole ones after it. It is also damage if the store's own index, read at open, fails its checksum.
- **Anything else stops the start and moves nothing**: an I/O error, too many open files, a held lock, a database written by a newer version. If one table is
  short and another cannot be read, nothing is known and nothing is moved.
- **A flipped bit in a table is not looked for at startup**, as with TSDB chunks (ADR-0064, the owner's choice). A read that meets it fails and is counted
  (`ozy.store.corrupt_reads`); the rest of the store is served.
- **A compaction that meets it stops the store.** Every write is refused with an error, `/readyz` is 503 and names the store, `ozy.store.broken{store}` is 1, and
  a marker file is left in the directory, so the next start sets the database aside. This is the state a failed fsync already puts the other stores in, with the same repair:
  restart. In queued mode the queue holds what arrives meanwhile and the new database gets it; in direct mode the sender gets a 503 and retries.
- **The newest write-ahead log damaged in the middle is reported and not a reason to set anything aside**: an ERROR line and `ozy.store.wal_damaged`. A power cut can leave the same picture,
  because the pages of an unsynced log reach the disk in any order, and the tables are whole. An *older* log that is still live (a kill landed during a flush) is different: it was synced and closed, Pebble refuses it, and
  the database is set aside. The ERROR line names the log.
- **A failure Pebble calls fatal stops that store, never ozyd.** These are a refused write to its log or manifest, and a table, or the whole directory, that is gone. Pebble expects the process to exit. The trace store's hook returned
  instead, and Pebble then **reported success for a write it had not kept**; the sketch store's panicked and took ozyd down. When the *next* log file cannot be created Pebble panics with its main lock held, and
  every later write waited for ever. Now the call that met it returns an error, `/readyz` names the store, and it refuses **reads too**, because closing an iterator can need that lock. A refused write is not damage: no marker is left,
  nothing is set aside, and the restart replays the log. A missing table is damage, and is marked.
- **Every call into an open database goes through one guard** (`pebbledir.Do`), which runs it on a goroutine of its own, turns such a failure into an error, and lets the caller go. It started as a guard on writes; the review found
  five other ways in (backup, reads, the size gauge, opening, closing), so it is a rule for all of them and not a list.
- **The directory's lock is taken before the first look and held through the rename**, so that a second ozyd started by mistake cannot set aside a database in use.

## Alternatives considered

| Option | Why not |
|---|---|
| Take out the damaged table and keep the others, as with a TSDB block | A block covers its own two hours. Pebble's tables overlap, and a deletion in one hides a value in another, so removing one can bring deleted data back. Pebble 1.1.5 has no supported way to do it. |
| Copy the readable rows into a new database | The same problem (a missing deletion), and a start that takes as long as the store is big. It can be done by hand from the directory set aside. |
| Verify every table's checksums at startup | Catches the flipped bit before a compaction does, for a read of the whole store at every start. Declined for TSDB blocks on the same grounds. |
| Exit when a compaction meets damage | Heals itself only under a supervisor, and the shipped compose file has no restart policy. It would take metrics and logs down with the traces. |
| Swap in an empty database without a restart | Every reader and writer holds the old one. More to get wrong than a restart costs. |

## Consequences

- **One damaged file costs all of that store's history**, until an operator repairs it. Traces are kept for days and a sketch is a percentile beside counts that are still there; metric points and
  logs are untouched. This is the real price, and the reason the directory is kept.
- **The API does not say that history is missing.** Alert on `ozy.store.quarantined`; no shipped dashboard or monitor does yet.
- Not detected: a bad *last* record of the manifest or the log, which cannot be told from a write that a crash cut short, and a flipped bit in a table that nothing reads.
- A power cut during one manifest record larger than 32 KiB could in principle leave a hole that reads as damage. The database would be set aside, whole, and could be renamed back.
- A table that vanishes in the moment the database is being opened (after the size check) sets it aside and still stops that start, with an error that says to start again: the half-open database cannot
  be closed and may write to the path, so no new one is opened there by the same process.
- Between the first failed compaction and a restart, Pebble keeps retrying and burns CPU. It has no switch for that.
- A write caught waiting when a *compaction* stops the store can still block: only a fatal failure lets the waiting ones go. It takes several more flushes after the first failure to get there, and it was not seen.
- A stopped store leaks the goroutines that were waiting on Pebble's locks, until the restart.
- Two of Pebble's errors carry no type and are matched by their text. The tests that damage tables fail if an upgrade changes it.
