package postgres

import (
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUUIDAtIsTheSmallestKeyOfItsMillisecond(t *testing.T) {
	at := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	assert.Equal(t, uuid.MustParse("01a25d3f-ec00-0000-0000-000000000000"), uuidAt(at))

	id := uuid.NewV7()
	assert.LessOrEqual(t, compareUUID(uuidAt(time.Now().Add(-time.Second)), id), 0)
	assert.Positive(t, compareUUID(uuidAt(time.Now().Add(time.Second)), id))
}

func TestDayBoundsAndName(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	lower, upper := dayBounds(day)

	assert.Equal(t, uuidAt(day), lower)
	assert.Equal(t, uuidAt(day.Add(24*time.Hour)), upper)
	assert.Equal(t, "runs_p20261210", partitionName("runs", day))
}

func TestParsePartition(t *testing.T) {
	part, err := parsePartition("runs_legacy", false,
		"FOR VALUES FROM (MINVALUE) TO ('01a25d3f-ec00-0000-0000-000000000000')")
	require.NoError(t, err)
	assert.Nil(t, part.lower)
	assert.Equal(t, uuid.MustParse("01a25d3f-ec00-0000-0000-000000000000"), part.upper)

	part, err = parsePartition("runs_p20261210", true,
		"FOR VALUES FROM ('01a25d3f-ec00-0000-0000-000000000000') TO ('01a26266-4800-0000-0000-000000000000')")
	require.NoError(t, err)
	assert.True(t, part.detachPending)
	assert.Equal(t, uuid.MustParse("01a25d3f-ec00-0000-0000-000000000000"), *part.lower)

	_, err = parsePartition("runs_default", false, "DEFAULT")
	assert.EqualError(t, err, "partition runs_default has an unexpected bound: DEFAULT")
}

func TestCovered(t *testing.T) {
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	lower, upper := dayBounds(day)
	parts := []partition{{name: "runs_legacy", upper: lower}, {name: "runs_p20261210", lower: &lower, upper: upper}}

	assert.True(t, covered(parts, uuidAt(day.Add(-time.Hour))))
	assert.True(t, covered(parts, lower))
	assert.False(t, covered(parts, upper))
}
