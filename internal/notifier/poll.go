package notifier

import (
	"context"
	"time"
)

const maxPollWait = time.Second

// PollTimer fires on C when a loop should look for work without a signal. While the loop
// finds none, each wait is twice the one before, up to a second. While the notifier is not
// connected, every wait is the interval.
type PollTimer struct {
	C <-chan time.Time

	timer    *time.Timer
	notifier Notifier
	interval time.Duration
	wait     time.Duration
	// at is when C fires next.
	at time.Time
}

func NewPollTimer(n Notifier, interval time.Duration) *PollTimer {
	timer := time.NewTimer(interval)

	return &PollTimer{
		C:        timer.C,
		timer:    timer,
		notifier: n,
		interval: interval,
		wait:     interval,
		at:       time.Now().Add(interval),
	}
}

// Next starts the next wait after C fired. found is whether there was, or may be, work.
func (p *PollTimer) Next(ctx context.Context, found bool) {
	p.wait = max(p.interval, min(2*p.wait, maxPollWait))

	connected, err := p.notifier.Connected(ctx)
	if found || err != nil || !connected {
		p.wait = p.interval
	}

	p.fireIn(p.wait)
}

// Signal makes C fire within the interval. It never delays C, so frequent signals do not
// hold up the polls.
func (p *PollTimer) Signal() {
	p.wait = p.interval
	if time.Until(p.at) > p.interval {
		p.fireIn(p.interval)
	}
}

// Fire makes C fire at once.
func (p *PollTimer) Fire() {
	p.wait = p.interval
	p.fireIn(0)
}

func (p *PollTimer) fireIn(d time.Duration) {
	p.at = time.Now().Add(d)
	p.timer.Reset(d)
}

func (p *PollTimer) Stop() {
	p.timer.Stop()
}
