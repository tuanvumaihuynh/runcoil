package postgres

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/runcoil/runcoil/internal/store"
)

var _ store.PartitionStore = (*Store)(nil)

// partitionLockKey is the advisory lock that lets one server at a time change partitions.
const partitionLockKey = 0x72756e636f696c01

// partitionedTable is a table split by day on its key, with the query that tells whether a
// range of keys still holds a row that work in progress needs.
type partitionedTable struct {
	name  string
	inUse string
}

const runsInUseSQL = `
SELECT EXISTS (SELECT 1 FROM run_queue WHERE run_id >= $1 AND run_id < $2)
    OR EXISTS (SELECT 1 FROM run_delayed WHERE run_id >= $1 AND run_id < $2)
    OR EXISTS (SELECT 1 FROM run_leases WHERE run_id >= $1 AND run_id < $2)
    OR EXISTS (SELECT 1 FROM run_waits WHERE run_id >= $1 AND run_id < $2)`

const eventsInUseSQL = `SELECT EXISTS (SELECT 1 FROM event_inbox WHERE event_id >= $1 AND event_id < $2)`

var partitionedTables = []partitionedTable{
	{name: "runs", inUse: runsInUseSQL},
	{name: "steps", inUse: runsInUseSQL},
	{name: "events", inUse: eventsInUseSQL},
}

const listPartitionsSQL = `
SELECT c.relname, i.inhdetachpending, pg_get_expr(c.relpartbound, c.oid)
FROM pg_inherits i
JOIN pg_class c ON c.oid = i.inhrelid
WHERE i.inhparent = $1::text::regclass`

// listDetachedSQL finds the partitions a pass detached but did not drop before it stopped.
const listDetachedSQL = `
SELECT c.relname
FROM pg_class c
WHERE c.relnamespace = current_schema()::regnamespace
  AND c.relkind = 'r'
  AND NOT c.relispartition
  AND c.relname ~ '^(runs|steps|events)_(p[0-9]{8}|legacy)$'`

var boundRe = regexp.MustCompile(`^FOR VALUES FROM \((MINVALUE|'([0-9a-f-]{36})')\) TO \('([0-9a-f-]{36})'\)$`)

// partition is one partition of a partitioned table. Lower is nil for MINVALUE.
type partition struct {
	name          string
	detachPending bool
	lower         *uuid.UUID
	upper         uuid.UUID
}

// partitionLockTimeout bounds how long a statement of a pass waits for a lock. DDL that
// waits for a lock makes every query that comes after it wait too, so it gives up early
// and the next pass tries again.
const partitionLockTimeout = "5s"

// withPartitionLock runs fn on a connection of its own that holds the partition lock, with
// a lock timeout, and reports whether it got the lock. With several servers, one runs the
// pass and the others skip it.
func (s *Store) withPartitionLock(ctx context.Context, fn func(conn DB) error) (bool, error) {
	var locked bool

	err := s.db.WithConn(ctx, func(conn DB) error {
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, int64(partitionLockKey)).Scan(&locked); err != nil {
			return fmt.Errorf("lock partitions: %w", err)
		}

		if !locked {
			return nil
		}

		// The connection is closed after the pass, which releases the lock and the setting.
		if _, err := conn.Exec(ctx, `SET lock_timeout = '`+partitionLockTimeout+`'`); err != nil {
			return fmt.Errorf("set lock timeout: %w", err)
		}

		return fn(conn)
	})

	return locked, err
}

// missingPartition is a partition of a day that does not exist yet.
type missingPartition struct {
	parent, name string
	lower, upper uuid.UUID
}

// missingPartitions finds the partitions of today and the next daysAhead days that no
// partition covers.
func missingPartitions(ctx context.Context, db DB, daysAhead int) ([]missingPartition, error) {
	var today time.Time
	if err := db.QueryRow(ctx, `SELECT date_trunc('day', now() AT TIME ZONE 'UTC')`).Scan(&today); err != nil {
		return nil, fmt.Errorf("read today: %w", err)
	}

	var missing []missingPartition

	for _, table := range partitionedTables {
		parts, err := listPartitions(ctx, db, table.name)
		if err != nil {
			return nil, err
		}

		for d := range daysAhead + 1 {
			day := today.AddDate(0, 0, d)
			lower, upper := dayBounds(day)
			if covered(parts, lower) {
				continue
			}

			missing = append(missing, missingPartition{
				parent: table.name,
				name:   partitionName(table.name, day),
				lower:  lower,
				upper:  upper,
			})
		}
	}

	return missing, nil
}

func (s *Store) MissingPartitions(ctx context.Context, daysAhead int) ([]string, error) {
	missing, err := missingPartitions(ctx, s.db, daysAhead)
	if err != nil {
		return nil, fmt.Errorf("find missing partitions: %w", err)
	}

	names := make([]string, 0, len(missing))
	for _, m := range missing {
		names = append(names, m.name)
	}

	return names, nil
}

func (s *Store) CreatePartitions(ctx context.Context, daysAhead int) ([]string, error) {
	var created []string

	_, err := s.withPartitionLock(ctx, func(conn DB) error {
		missing, err := missingPartitions(ctx, conn, daysAhead)
		if err != nil {
			return err
		}

		for _, m := range missing {
			if err := conn.WithTx(ctx, func(tx DB) error {
				return createPartition(ctx, tx, m.parent, m.name, m.lower, m.upper)
			}); err != nil {
				return err
			}

			created = append(created, m.name)
		}

		return nil
	})
	if err != nil {
		return created, fmt.Errorf("create partitions: %w", err)
	}

	return created, nil
}

// createPartition creates the table first and attaches it after: ATTACH PARTITION locks
// the parent in SHARE UPDATE EXCLUSIVE mode, which reads and writes do not wait for,
// while CREATE TABLE ... PARTITION OF would lock it in ACCESS EXCLUSIVE mode.
func createPartition(ctx context.Context, tx DB, parent, name string, lower, upper uuid.UUID) error {
	p := pgx.Identifier{parent}.Sanitize()
	n := pgx.Identifier{name}.Sanitize()

	if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s (LIKE %s INCLUDING DEFAULTS INCLUDING CONSTRAINTS)`, n, p)); err != nil {
		return fmt.Errorf("create table %s: %w", name, err)
	}

	attach := fmt.Sprintf(`ALTER TABLE %s ATTACH PARTITION %s FOR VALUES FROM ('%s') TO ('%s')`, p, n, lower, upper)
	if _, err := tx.Exec(ctx, attach); err != nil {
		return fmt.Errorf("attach %s: %w", name, err)
	}

	return nil
}

func (s *Store) DropExpiredPartitions(ctx context.Context, maxAge time.Duration) (store.DropExpiredPartitionsResult, error) {
	var res store.DropExpiredPartitionsResult

	_, err := s.withPartitionLock(ctx, func(conn DB) error {
		var cutoff time.Time
		if err := conn.QueryRow(ctx, `SELECT now() - $1::bigint * interval '1 microsecond'`, maxAge.Microseconds()).Scan(&cutoff); err != nil {
			return fmt.Errorf("read cutoff: %w", err)
		}

		if err := dropDetached(ctx, conn, &res); err != nil {
			return err
		}

		// UUIDv7 keys start in 1970: a cutoff before then has no key, and would wrap to a
		// key above today's.
		if cutoff.Before(time.Unix(0, 0)) {
			return nil
		}

		// runs and steps share their days and their check, so a day is checked once.
		inUse := map[inUseKey]bool{}
		var errs []error

		for _, table := range partitionedTables {
			if err := dropExpired(ctx, conn, table, uuidAt(cutoff), inUse, &res); err != nil {
				errs = append(errs, err)
			}
		}

		return errors.Join(errs...)
	})
	if err != nil {
		return res, fmt.Errorf("drop expired partitions: %w", err)
	}

	return res, nil
}

// inUseKey is one check of one key range.
type inUseKey struct {
	query        string
	lower, upper uuid.UUID
}

// dropExpired drops the partitions of table whose keys are all below boundary and that
// hold no work in progress.
func dropExpired(ctx context.Context, conn DB, table partitionedTable, boundary uuid.UUID, inUse map[inUseKey]bool, res *store.DropExpiredPartitionsResult) error {
	parts, err := listPartitions(ctx, conn, table.name)
	if err != nil {
		return err
	}

	// A table has at most one detach in progress, and a new concurrent detach fails while
	// it waits, so a detach cut short is finished first, whatever its day.
	for _, part := range parts {
		if !part.detachPending {
			continue
		}

		if err := detachAndDrop(ctx, conn, table.name, part.name, "FINALIZE"); err != nil {
			return err
		}

		res.Dropped = append(res.Dropped, part.name)
	}

	for _, part := range parts {
		if part.detachPending || compareUUID(part.upper, boundary) > 0 {
			continue
		}

		key := inUseKey{query: table.inUse, upper: part.upper}
		if part.lower != nil {
			key.lower = *part.lower
		}

		used, checked := inUse[key]
		if !checked {
			if err := conn.QueryRow(ctx, table.inUse, key.lower, key.upper).Scan(&used); err != nil {
				return fmt.Errorf("check %s: %w", part.name, err)
			}

			inUse[key] = used
		}

		if used {
			res.Kept = append(res.Kept, part.name)

			continue
		}

		if err := detachAndDrop(ctx, conn, table.name, part.name, "CONCURRENTLY"); err != nil {
			return err
		}

		res.Dropped = append(res.Dropped, part.name)
	}

	return nil
}

// dropDetached drops the partitions an earlier pass detached but did not drop.
func dropDetached(ctx context.Context, conn DB, res *store.DropExpiredPartitionsResult) error {
	rows, err := conn.Query(ctx, listDetachedSQL)
	if err != nil {
		return fmt.Errorf("list detached partitions: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list detached partitions: %w", err)
	}

	for _, name := range names {
		if _, err := conn.Exec(ctx, `DROP TABLE `+pgx.Identifier{name}.Sanitize()); err != nil {
			return fmt.Errorf("drop %s: %w", name, err)
		}

		res.Dropped = append(res.Dropped, name)
	}

	return nil
}

// detachAndDrop detaches a partition with mode CONCURRENTLY, which does not block queries
// on the parent and cannot run in a transaction, or FINALIZE, which ends a concurrent
// detach that was cut short. Then it drops the partition. A concurrent detach that gives
// up while it waits stays pending, and the next pass finalizes it.
func detachAndDrop(ctx context.Context, conn DB, parent, name, mode string) error {
	p := pgx.Identifier{parent}.Sanitize()
	n := pgx.Identifier{name}.Sanitize()

	if _, err := conn.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s DETACH PARTITION %s %s`, p, n, mode)); err != nil {
		return fmt.Errorf("detach %s: %w", name, err)
	}

	if _, err := conn.Exec(ctx, `DROP TABLE `+n); err != nil {
		return fmt.Errorf("drop %s: %w", name, err)
	}

	return nil
}

// listPartitions returns the partitions of parent, oldest first.
func listPartitions(ctx context.Context, db DB, parent string) ([]partition, error) {
	rows, err := db.Query(ctx, listPartitionsSQL, parent)
	if err != nil {
		return nil, fmt.Errorf("list partitions of %s: %w", parent, err)
	}

	defer rows.Close()

	var parts []partition

	for rows.Next() {
		var name, bound string
		var pending bool
		if err := rows.Scan(&name, &pending, &bound); err != nil {
			return nil, fmt.Errorf("scan partition of %s: %w", parent, err)
		}

		part, err := parsePartition(name, pending, bound)
		if err != nil {
			return nil, err
		}

		parts = append(parts, part)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list partitions of %s: %w", parent, err)
	}

	slices.SortFunc(parts, func(a, b partition) int { return compareUUID(a.upper, b.upper) })

	return parts, nil
}

func parsePartition(name string, pending bool, bound string) (partition, error) {
	m := boundRe.FindStringSubmatch(bound)
	if m == nil {
		return partition{}, fmt.Errorf("partition %s has an unexpected bound: %s", name, bound)
	}

	part := partition{name: name, detachPending: pending}
	if m[1] != "MINVALUE" {
		lower, err := uuid.Parse(m[2])
		if err != nil {
			return partition{}, fmt.Errorf("partition %s: parse lower bound: %w", name, err)
		}

		part.lower = &lower
	}

	upper, err := uuid.Parse(m[3])
	if err != nil {
		return partition{}, fmt.Errorf("partition %s: parse upper bound: %w", name, err)
	}

	part.upper = upper

	return part, nil
}

// covered reports whether a partition of parts holds the key k.
func covered(parts []partition, k uuid.UUID) bool {
	return slices.ContainsFunc(parts, func(p partition) bool {
		return (p.lower == nil || compareUUID(*p.lower, k) <= 0) && compareUUID(k, p.upper) < 0
	})
}

// dayBounds returns the keys of the UTC day that starts at day: every UUIDv7 made in that
// day is at least lower and below upper.
func dayBounds(day time.Time) (lower, upper uuid.UUID) {
	return uuidAt(day), uuidAt(day.AddDate(0, 0, 1))
}

// uuidAt returns the smallest UUIDv7 key of the millisecond t: its time, then zero bits.
func uuidAt(t time.Time) uuid.UUID {
	var u uuid.UUID
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(t.UnixMilli()))
	copy(u[:6], ms[2:])

	return u
}

func partitionName(table string, day time.Time) string {
	return table + "_p" + day.UTC().Format("20060102")
}

// compareUUID orders UUIDs as PostgreSQL does, byte by byte.
func compareUUID(a, b uuid.UUID) int {
	return slices.Compare(a[:], b[:])
}
