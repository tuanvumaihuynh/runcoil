package notifier

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakeNotifier struct {
	Notifier

	connected bool
	err       error
}

func (f *fakeNotifier) Connected(context.Context) (bool, error) {
	return f.connected, f.err
}

func waits(p *PollTimer, found ...bool) []time.Duration {
	got := make([]time.Duration, 0, len(found))
	for _, f := range found {
		start := time.Now()
		<-p.C
		got = append(got, time.Since(start))
		p.Next(context.Background(), f)
	}

	return got
}

func TestPollTimer(t *testing.T) {
	const ms = time.Millisecond

	tests := []struct {
		name     string
		notifier fakeNotifier
		interval time.Duration
		found    []bool
		want     []time.Duration
	}{
		{
			name:     "idle",
			notifier: fakeNotifier{connected: true},
			interval: 100 * ms,
			found:    make([]bool, 6),
			want:     []time.Duration{100 * ms, 200 * ms, 400 * ms, 800 * ms, 1000 * ms, 1000 * ms},
		},
		{
			name:     "work found",
			notifier: fakeNotifier{connected: true},
			interval: 100 * ms,
			found:    []bool{false, false, true, false, false},
			want:     []time.Duration{100 * ms, 200 * ms, 400 * ms, 100 * ms, 200 * ms},
		},
		{
			name:     "not connected",
			interval: 100 * ms,
			found:    make([]bool, 3),
			want:     []time.Duration{100 * ms, 100 * ms, 100 * ms},
		},
		{
			name:     "connection unknown",
			notifier: fakeNotifier{connected: true, err: errors.New("failed")},
			interval: 100 * ms,
			found:    make([]bool, 3),
			want:     []time.Duration{100 * ms, 100 * ms, 100 * ms},
		},
		{
			name:     "interval above the longest wait",
			notifier: fakeNotifier{connected: true},
			interval: 3 * time.Second,
			found:    make([]bool, 3),
			want:     []time.Duration{3 * time.Second, 3 * time.Second, 3 * time.Second},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := NewPollTimer(&tt.notifier, tt.interval)
				defer p.Stop()

				assert.Equal(t, tt.want, waits(p, tt.found...))
			})
		})
	}
}

func TestPollTimerSignal(t *testing.T) {
	const interval = 100 * time.Millisecond

	synctest.Test(t, func(t *testing.T) {
		p := NewPollTimer(&fakeNotifier{connected: true}, interval)
		defer p.Stop()
		waits(p, make([]bool, 5)...)

		p.Signal()
		assert.Equal(t, []time.Duration{interval, 2 * interval}, waits(p, false, true))

		time.Sleep(interval / 2)
		p.Signal()
		assert.Equal(t, []time.Duration{interval / 2}, waits(p, true), "a signal does not delay the poll")
	})
}

func TestPollTimerFire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPollTimer(&fakeNotifier{connected: true}, time.Hour)
		defer p.Stop()
		p.Fire()

		assert.Equal(t, []time.Duration{0, time.Hour}, waits(p, true, true))
	})
}
