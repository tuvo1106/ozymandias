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
- **A write-ahead log damaged in the middle is reported and not a reason to set anything aside**: an ERROR line and `ozy.store.wal_damaged`. A power cut can leave the same picture,
  because the pages of an unsynced log reach the disk in any order, and the tables are whole.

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
- Between the first failed compaction and a restart, Pebble keeps retrying and burns CPU. It has no switch for that.
- A write already waiting when the store stops can still block. It takes several more flushes after the first failure to get there; it was not seen.
- Two of Pebble's errors carry no type and are matched by their text. The tests that damage tables fail if an upgrade changes it.
