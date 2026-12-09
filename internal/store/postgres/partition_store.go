package postgres

import (
	"context"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/runcoil/runcoil/internal/store"
)

var _ store.PartitionStore = (*Store)(nil)

// partitionLockKey is the advisory lock that lets one server at a time create partitions.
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

func (s *Store) CreatePartitions(ctx context.Context, daysAhead int) ([]string, error) {
	var created []string
	err := s.db.WithTx(ctx, func(tx DB) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, int64(partitionLockKey)).Scan(&locked); err != nil {
			return fmt.Errorf("lock partitions: %w", err)
		}

		if !locked {
			return nil
		}

		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return fmt.Errorf("set lock timeout: %w", err)
		}

		var today time.Time
		if err := tx.QueryRow(ctx, `SELECT date_trunc('day', now() AT TIME ZONE 'UTC')`).Scan(&today); err != nil {
			return fmt.Errorf("read today: %w", err)
		}

		for _, table := range partitionedTables {
			parts, err := listPartitions(ctx, tx, table.name)
			if err != nil {
				return err
			}

			for d := range daysAhead + 1 {
				day := today.AddDate(0, 0, d)
				lower, upper := dayBounds(day)
				if covered(parts, lower) {
					continue
				}

				name := partitionName(table.name, day)
				if err := createPartition(ctx, tx, table.name, name, lower, upper); err != nil {
					return err
				}

				created = append(created, name)
			}
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create partitions: %w", err)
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

	var cutoff time.Time
	if err := s.db.QueryRow(ctx, `SELECT now() - $1::bigint * interval '1 microsecond'`, maxAge.Microseconds()).Scan(&cutoff); err != nil {
		return res, fmt.Errorf("read cutoff: %w", err)
	}

	boundary := uuidAt(cutoff)

	if err := s.dropDetached(ctx, &res); err != nil {
		return res, err
	}

	for _, table := range partitionedTables {
		parts, err := listPartitions(ctx, s.db, table.name)
		if err != nil {
			return res, err
		}

		for _, part := range parts {
			if part.detachPending {
				if err := s.detachAndDrop(ctx, table.name, part.name, "FINALIZE"); err != nil {
					return res, err
				}

				res.Dropped = append(res.Dropped, part.name)

				continue
			}

			if compareUUID(part.upper, boundary) > 0 {
				continue
			}

			lower := uuid.Nil()
			if part.lower != nil {
				lower = *part.lower
			}

			var inUse bool
			if err := s.db.QueryRow(ctx, table.inUse, lower, part.upper).Scan(&inUse); err != nil {
				return res, fmt.Errorf("check %s: %w", part.name, err)
			}

			if inUse {
				res.Kept = append(res.Kept, part.name)

				continue
			}

			if err := s.detachAndDrop(ctx, table.name, part.name, "CONCURRENTLY"); err != nil {
				return res, err
			}

			res.Dropped = append(res.Dropped, part.name)
		}
	}

	return res, nil
}

// dropDetached drops the partitions an earlier pass detached but did not drop.
func (s *Store) dropDetached(ctx context.Context, res *store.DropExpiredPartitionsResult) error {
	rows, err := s.db.Query(ctx, listDetachedSQL)
	if err != nil {
		return fmt.Errorf("list detached partitions: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list detached partitions: %w", err)
	}

	for _, name := range names {
		if _, err := s.db.Exec(ctx, `DROP TABLE `+pgx.Identifier{name}.Sanitize()); err != nil {
			return fmt.Errorf("drop %s: %w", name, err)
		}

		res.Dropped = append(res.Dropped, name)
	}

	return nil
}

// detachAndDrop detaches a partition with mode CONCURRENTLY, which does not block queries
// on the parent and cannot run in a transaction, or FINALIZE, which ends a concurrent
// detach that was interrupted. Then it drops the partition.
func (s *Store) detachAndDrop(ctx context.Context, parent, name, mode string) error {
	p := pgx.Identifier{parent}.Sanitize()
	n := pgx.Identifier{name}.Sanitize()

	if _, err := s.db.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s DETACH PARTITION %s %s`, p, n, mode)); err != nil {
		return fmt.Errorf("detach %s: %w", name, err)
	}

	if _, err := s.db.Exec(ctx, `DROP TABLE `+n); err != nil {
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
