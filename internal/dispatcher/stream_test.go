package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/runcoil/runcoil/internal/domain"
	"github.com/runcoil/runcoil/internal/notifier"
	"github.com/runcoil/runcoil/internal/notifier/inprocess"
	"github.com/runcoil/runcoil/internal/store"
)

type streamStore struct {
	store.WorkerStore

	notHeld  []domain.Lease
	timedOut []domain.Lease
	maxLost  int
	// attached runs once the stream is in the map, before the attach returns.
	attached func()
	err      error
	claim    func(domain.ClaimRunsParams) ([]domain.Assign, error)
	cancels  []domain.LeaseCancel
}

func (f *streamStore) ListPendingCancels(context.Context, uuid.UUID) ([]domain.LeaseCancel, error) {
	return f.cancels, nil
}

func (f *streamStore) AttachStream(_ context.Context, params domain.AttachStreamParams) (domain.AttachStreamResult, error) {
	f.maxLost = params.MaxLost
	params.Attached()

	if f.attached != nil {
		f.attached()
	}

	if f.err != nil {
		return domain.AttachStreamResult{}, f.err
	}

	return domain.AttachStreamResult{NotHeld: f.notHeld, TimedOut: f.timedOut}, nil
}

func (f *streamStore) ClaimRuns(_ context.Context, params domain.ClaimRunsParams) ([]domain.Assign, error) {
	return f.claim(params)
}

func (f *streamStore) BeatDispatcher(context.Context, uuid.UUID) error { return nil }

func newStreamService(t *testing.T, store store.WorkerStore) *Service {
	t.Helper()

	cfg := Config{Port: 7070, ClaimInterval: time.Hour, HeartbeatInterval: time.Hour, WorkerTTL: 2 * time.Hour, MaxLostAttempts: 5, MaxConns: 10}
	return New(cfg, slog.New(slog.DiscardHandler), store, nil, nil, inprocess.NewNotifier(), nil, nil, nil)
}

// newStream returns a stream whose worker already runs slots - free attempts.
func newStream(workerID uuid.UUID, slots, free, buffer int) *stream {
	st := &stream{
		id:       uuid.New(),
		workerID: workerID,
		slots:    slots,
		out:      make(chan streamMessage, buffer),
		ended:    make(chan struct{}),
		held:     map[domain.Lease]bool{},
		taskIDs:  []uuid.UUID{uuid.New()},
		attached: true,
	}
	for range slots - free {
		st.held[assign().Lease] = false
	}

	return st
}

func assign() domain.Assign {
	return domain.Assign{Lease: domain.Lease{RunID: uuid.New(), Epoch: 1}}
}

func isEnded(st *stream) bool {
	select {
	case <-st.ended:
		return true
	default:
		return false
	}
}

func TestDropKeepsANewerStream(t *testing.T) {
	s := newStreamService(t, nil)
	workerID := uuid.New()
	old, newer := newStream(workerID, 1, 1, 1), newStream(workerID, 1, 1, 1)

	s.put(old)
	s.put(newer)
	s.drop(workerID, old.id)

	assert.Same(t, newer, s.streams[workerID])
}

func TestEnd(t *testing.T) {
	s := newStreamService(t, nil)
	workerID := uuid.New()
	st := newStream(workerID, 1, 1, 1)
	s.put(st)

	s.end(workerID, uuid.New())
	assert.False(t, isEnded(st), "another stream id ends nothing")

	s.end(workerID, st.id)
	assert.True(t, isEnded(st))
	assert.NotContains(t, s.streams, workerID)
}

func TestClaimableHasOnlyStreamsWithFreeSlots(t *testing.T) {
	s := newStreamService(t, nil)
	full, free := newStream(uuid.New(), 2, 0, 1), newStream(uuid.New(), 2, 2, 1)
	s.put(full)
	s.put(free)

	targets := s.claimable()

	require.Len(t, targets, 1)
	assert.Equal(t, free.id, targets[0].streamID)
	assert.Equal(t, 2, targets[0].free)
}

func TestPushTakesSlotsAndSends(t *testing.T) {
	s := newStreamService(t, nil)
	st := newStream(uuid.New(), 3, 3, 3)
	s.put(st)

	a, b := assign(), assign()
	s.push(context.Background(), st.workerID, st.id, []domain.Assign{a, b})

	assert.Equal(t, 1, st.free())
	assert.Contains(t, st.held, a.Lease)
	assert.Contains(t, st.held, b.Lease)
	assert.Len(t, st.out, 2)
}

func TestPushToAnEndedStreamSendsNothing(t *testing.T) {
	s := newStreamService(t, nil)
	st := newStream(uuid.New(), 1, 1, 1)
	s.put(st)
	s.drop(st.workerID, st.id)

	s.push(context.Background(), st.workerID, st.id, []domain.Assign{assign()})

	assert.Empty(t, st.out)
}

func TestPushEndsTheStreamWhenItsBufferIsFull(t *testing.T) {
	s := newStreamService(t, nil)
	st := newStream(uuid.New(), 2, 2, 1)
	s.put(st)

	s.push(context.Background(), st.workerID, st.id, []domain.Assign{assign(), assign()})

	assert.True(t, isEnded(st))
	assert.NotContains(t, s.streams, st.workerID)
}

func TestReleaseFreesOnlyTheSlotOfAHeldLease(t *testing.T) {
	s := newStreamService(t, nil)
	st := newStream(uuid.New(), 2, 2, 2)
	s.put(st)

	a := assign()
	s.push(context.Background(), st.workerID, st.id, []domain.Assign{a, assign()})
	require.Equal(t, 0, st.free())

	s.release(st.workerID, a.Lease)
	s.release(st.workerID, a.Lease)
	assert.Equal(t, 1, st.free(), "releasing the same lease twice frees one slot")

	s.release(st.workerID, assign().Lease)
	assert.Equal(t, 1, st.free(), "a lease the stream does not hold frees nothing")
}

func TestAFreedSlotWakesTheClaim(t *testing.T) {
	held := assign().Lease
	newAttaching := func(s *Service) *stream {
		st := newStream(uuid.New(), 1, 1, 1)
		st.attached = false
		st.held[held] = false
		s.put(st)

		return st
	}

	t.Run("a worker that reconnects with its slot taken, then ends the attempt", func(t *testing.T) {
		s := newStreamService(t, nil)
		st := newAttaching(s)

		s.finishAttach(st, domain.AttachStreamResult{})
		assert.Empty(t, s.freed, "no slot is free")

		s.release(st.workerID, held)
		assert.Len(t, s.freed, 1)
	})

	t.Run("a worker that attaches with a free slot", func(t *testing.T) {
		s := newStreamService(t, nil)
		s.finishAttach(newAttaching(s), domain.AttachStreamResult{NotHeld: []domain.Lease{held}})
		assert.Len(t, s.freed, 1)
	})

	t.Run("a lease released twice", func(t *testing.T) {
		s := newStreamService(t, nil)
		st := newAttaching(s)

		s.release(st.workerID, held)
		<-s.freed
		s.release(st.workerID, held)
		assert.Empty(t, s.freed)
	})
}

func TestASlotFreedDuringAClaimIsClaimed(t *testing.T) {
	var s *Service
	st := newStream(uuid.New(), 2, 1, 2)
	var running domain.Lease
	for running = range st.held {
	}

	claims := make(chan int, 8)
	first := true
	s = newStreamService(t, &streamStore{claim: func(params domain.ClaimRunsParams) ([]domain.Assign, error) {
		claims <- params.Slots
		if !first {
			return nil, nil
		}

		first = false
		s.release(st.workerID, running)

		return []domain.Assign{assign()}, nil
	}})
	s.put(st)
	start(t, s)
	t.Cleanup(s.Stop)

	for range 2 {
		select {
		case slots := <-claims:
			assert.Equal(t, 1, slots)
		case <-time.After(5 * time.Second):
			require.FailNow(t, "the freed slot was not claimed")
		}
	}
}

func TestEndWorkerEndsWhicheverStream(t *testing.T) {
	s := newStreamService(t, nil)
	st := newStream(uuid.New(), 1, 1, 1)
	s.put(st)

	s.endWorker(uuid.New())
	assert.False(t, isEnded(st))

	s.endWorker(st.workerID)
	assert.True(t, isEnded(st))
	assert.NotContains(t, s.streams, st.workerID)
}

func TestClaimAllEndsTheStream(t *testing.T) {
	for _, claimErr := range []error{domain.ErrStreamFenced, errors.New("read assigns: timeout")} {
		t.Run(claimErr.Error(), func(t *testing.T) {
			store := &streamStore{claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) { return nil, claimErr }}
			s := newStreamService(t, store)
			st := newStream(uuid.New(), 1, 1, 1)
			s.put(st)

			s.claimAll(context.Background())

			assert.True(t, isEnded(st))
		})
	}
}

func TestClaimAllPushesTheAssigns(t *testing.T) {
	var got domain.ClaimRunsParams
	store := &streamStore{claim: func(params domain.ClaimRunsParams) ([]domain.Assign, error) {
		got = params
		return []domain.Assign{assign()}, nil
	}}
	s := newStreamService(t, store)
	st := newStream(uuid.New(), 2, 2, 2)
	s.put(st)

	s.claimAll(context.Background())

	assert.Equal(t, 2, got.Slots)
	assert.Equal(t, s.id, got.DispatcherID)
	assert.Equal(t, 1, st.free())
	assert.Len(t, st.out, 1)
}

func TestClaimAllAsksOnceForAnEmptyQueue(t *testing.T) {
	shared, own, other := uuid.New(), uuid.New(), uuid.New()
	tests := []struct {
		name    string
		tasks   [][]uuid.UUID
		claimed int // of each stream's 2 free slots
		want    int
	}{
		{name: "the same task", tasks: [][]uuid.UUID{{shared}, {shared}, {shared}}, claimed: 1, want: 1},
		{name: "a queue with more runs", tasks: [][]uuid.UUID{{shared}, {shared}, {shared}}, claimed: 2, want: 3},
		{name: "different tasks", tasks: [][]uuid.UUID{{shared}, {own}}, want: 2},
		{name: "some tasks in common", tasks: [][]uuid.UUID{{shared, own}, {shared, other}}, want: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var claims atomic.Int64
			s := newStreamService(t, &streamStore{claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) {
				claims.Add(1)

				var assigns []domain.Assign
				for range tt.claimed {
					assigns = append(assigns, assign())
				}

				return assigns, nil
			}})
			for _, taskIDs := range tt.tasks {
				st := newStream(uuid.New(), 2, 2, 2)
				st.taskIDs = taskIDs
				s.put(st)
			}

			s.claimAll(context.Background())

			assert.EqualValues(t, tt.want, claims.Load())
		})
	}
}

func TestClaimsRunAtOnceWhileTheQueueIsLong(t *testing.T) {
	const claimTime = 10 * time.Millisecond

	tests := []struct {
		name     string
		maxConns int
		err      error
		want     []time.Duration
	}{
		{name: "every slot is filled", maxConns: 10, want: []time.Duration{0, 1, 1, 2, 2, 2, 2, 3, 3}},
		{name: "few connections", maxConns: 5, want: []time.Duration{0, 1, 1, 2, 2, 3, 3}},
		{name: "one connection", maxConns: 1, want: []time.Duration{0, 1, 2}},
		{name: "every claim fails", maxConns: 10, err: errors.New("connection refused"), want: []time.Duration{0, 1, 2, 3}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var mu sync.Mutex
				var starts []time.Duration
				given := map[uuid.UUID][]domain.Assign{}
				start := time.Now()
				s := newStreamService(t, &streamStore{claim: func(params domain.ClaimRunsParams) ([]domain.Assign, error) {
					assigns := make([]domain.Assign, params.Slots)
					for i := range assigns {
						assigns[i] = assign()
					}

					mu.Lock()
					starts = append(starts, time.Since(start)/claimTime)
					assert.NotContains(t, given, params.WorkerID, "a worker is claimed for twice")
					given[params.WorkerID] = assigns
					mu.Unlock()
					time.Sleep(claimTime)

					return assigns, tt.err
				}})
				s.cfg.MaxConns = tt.maxConns

				streams := make([]*stream, len(tt.want))
				for i := range streams {
					free := i%3 + 1
					streams[i] = newStream(uuid.New(), free, free, free)
					streams[i].taskIDs = []uuid.UUID{uuid.New()}
					s.put(streams[i])
				}

				assert.Equal(t, tt.err == nil, s.claimAll(t.Context()))
				assert.Equal(t, tt.want, starts)

				for _, st := range streams {
					require.Len(t, given[st.workerID], st.slots)
					if tt.err != nil {
						continue
					}

					for _, a := range given[st.workerID] {
						assert.Equal(t, a.Lease, (<-st.out).Assign.Lease)
					}
				}
			})
		})
	}
}

// lockingQueue is a queue whose claim, like the one of PostgreSQL, locks up to slots Runs of
// every Task, skips the locked ones, and takes the oldest of its own.
type lockingQueue struct {
	mu     sync.Mutex
	runs   []uuid.UUID // the Task of each queued Run, oldest first
	locked map[int]bool
}

func (q *lockingQueue) claim(params domain.ClaimRunsParams) ([]domain.Assign, error) {
	q.mu.Lock()
	var mine []int
	for _, taskID := range params.TaskIDs {
		n := 0
		for i, id := range q.runs {
			if id == taskID && !q.locked[i] && n < params.Slots {
				q.locked[i] = true
				mine = append(mine, i)
				n++
			}
		}
	}
	q.mu.Unlock()
	time.Sleep(time.Millisecond)

	q.mu.Lock()
	defer q.mu.Unlock()

	slices.Sort(mine)

	var assigns []domain.Assign
	for n, i := range mine {
		if n < params.Slots {
			q.runs[i] = uuid.Nil()
			assigns = append(assigns, assign())
		}

		delete(q.locked, i)
	}

	return assigns, nil
}

func TestClaimsAtOnceLeaveNoRunBehind(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	tests := []struct {
		name  string
		runs  []uuid.UUID
		slots int
	}{
		{name: "as many runs as slots", runs: []uuid.UUID{a, a, b}, slots: 1},
		{name: "a claim that is partly filled", runs: []uuid.UUID{a, a, a, a, b, b}, slots: 2},
		{name: "many workers", runs: []uuid.UUID{a, b, a, a, b, b, a, b, a, a, b, a}, slots: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				q := &lockingQueue{runs: slices.Clone(tt.runs), locked: map[int]bool{}}
				s := newStreamService(t, &streamStore{claim: q.claim})
				for range len(tt.runs) / tt.slots {
					st := newStream(uuid.New(), tt.slots, tt.slots, tt.slots)
					st.taskIDs = []uuid.UUID{a, b}
					s.put(st)
				}

				assert.True(t, s.claimAll(t.Context()))
				assert.Equal(t, make([]uuid.UUID, len(tt.runs)), q.runs, "a run stays in the queue while a slot is free")
			})
		})
	}
}

func TestClaimAllStopsWithTheService(t *testing.T) {
	claims := 0
	var s *Service
	s = newStreamService(t, &streamStore{claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) {
		claims++
		s.Stop()

		return []domain.Assign{assign()}, nil
	}})
	for range 3 {
		st := newStream(uuid.New(), 1, 1, 1)
		st.taskIDs = []uuid.UUID{uuid.New()}
		s.put(st)
	}

	s.claimAll(t.Context())

	assert.Equal(t, 1, claims)
}

type connectedNotifier struct{ *inprocess.Notifier }

func (connectedNotifier) Connected(context.Context) (bool, error) { return true, nil }

func TestIdleSlowsTheClaims(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var claims []time.Duration
		start := time.Now()
		s := newStreamService(t, &streamStore{claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) {
			claims = append(claims, time.Since(start))
			if len(claims) == 6 {
				return []domain.Assign{assign()}, nil
			}

			return nil, nil
		}})
		s.cfg.ClaimInterval = 100 * time.Millisecond
		s.notifier = connectedNotifier{inprocess.NewNotifier()}
		s.put(newStream(uuid.New(), 2, 2, 2))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.loop(ctx, nil) }()
		time.Sleep(3300 * time.Millisecond)
		synctest.Wait()
		s.wakeClaim()
		time.Sleep(150 * time.Millisecond)
		cancel()
		require.NoError(t, <-done)

		const ms = time.Millisecond
		assert.Equal(t, []time.Duration{
			0, 100 * ms, 300 * ms, 700 * ms, 1500 * ms, 2500 * ms,
			2600 * ms, 2800 * ms, 3200 * ms,
			3300 * ms, 3400 * ms,
		}, claims, "slower while idle, and back to the interval after a Run and after a freed slot")
	})
}

func TestAQueuedRunIsClaimedBeforeTheNextTick(t *testing.T) {
	claimed := make(chan struct{}, 8)
	n := inprocess.NewNotifier()
	cfg := Config{Port: 7070, ClaimInterval: time.Hour, HeartbeatInterval: time.Hour, WorkerTTL: 2 * time.Hour}
	s := New(cfg, slog.New(slog.DiscardHandler), &streamStore{claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) {
		claimed <- struct{}{}
		return nil, nil
	}}, nil, nil, n, nil, nil, nil)
	s.put(newStream(uuid.New(), 1, 1, 1))
	start(t, s)
	t.Cleanup(s.Stop)

	for _, when := range []string{"at the start", "after a wake-up"} {
		select {
		case <-claimed:
		case <-time.After(5 * time.Second):
			require.FailNow(t, "no claim "+when)
		}

		require.NoError(t, n.Notify(t.Context(), notifier.TopicRunQueue))
	}
}

func TestListen(t *testing.T) {
	held, lost, ended := assign().Lease, assign().Lease, assign().Lease
	store := &streamStore{notHeld: []domain.Lease{lost}, timedOut: []domain.Lease{held}}
	s := newStreamService(t, store)
	worker := domain.Worker{ID: uuid.New(), Slots: 3}

	freeInAttach, freeAfterRelease := -1, -1
	var claimableInAttach []claimTarget
	freeSlots := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()

		return s.streams[worker.ID].free()
	}
	store.attached = func() {
		freeInAttach = freeSlots()
		s.release(worker.ID, ended)
		freeAfterRelease = freeSlots()
		claimableInAttach = s.claimable()
	}

	var (
		mu   sync.Mutex
		sent []streamMessage
	)
	send := func(msg streamMessage) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, msg)

		return nil
	}

	done := make(chan error, 1)
	go func() { done <- s.Listen(context.Background(), worker, []domain.Lease{held, lost, ended}, send) }()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()

		return len(sent) == 2
	}, 5*time.Second, 10*time.Millisecond)

	s.mu.Lock()
	st := s.streams[worker.ID]
	free := st.free()
	store.cancels = []domain.LeaseCancel{{WorkerID: worker.ID, StreamID: st.id, Lease: held}}
	_, holdsHeld := st.held[held]
	s.mu.Unlock()

	assert.Equal(t, 0, freeInAttach, "every reported attempt takes a slot until it is known not to be held")
	assert.Equal(t, 1, freeAfterRelease, "an attempt that ends during the attach frees its slot")
	assert.Empty(t, claimableInAttach, "a claim before the attach commits would be fenced")
	assert.Len(t, s.claimable(), 1)
	s.sendCancels(context.Background())
	assert.Empty(t, st.out, "the attach already told the worker")
	assert.Equal(t, 2, free, "the held attempt takes a slot, the lost one does not")
	assert.True(t, holdsHeld)
	assert.Equal(t, 5, store.maxLost, "unknown leases count toward the lost cap")

	s.end(worker.ID, st.id)

	select {
	case err := <-done:
		assert.ErrorIs(t, err, errStreamEnded)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "Listen did not return")
	}

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, sent, 2)
	assert.Equal(t, &lost, sent[0].LeaseLost)
	assert.Equal(t, &held, sent[1].TimedOut, "a pending timeout cancel is told again")
}

func TestListenDropsOnlyItsOwnStreamWhenTheAttachFails(t *testing.T) {
	store := &streamStore{err: errors.New("commit transaction: timeout")}
	s := newStreamService(t, store)
	worker := domain.Worker{ID: uuid.New(), Slots: 1}
	send := func(streamMessage) error { return nil }

	err := s.Listen(context.Background(), worker, nil, send)
	require.ErrorIs(t, err, store.err)
	assert.NotContains(t, s.streams, worker.ID)

	newer := newStream(worker.ID, 1, 1, 1)
	store.attached = func() { s.put(newer) }

	err = s.Listen(context.Background(), worker, nil, send)
	require.ErrorIs(t, err, store.err)
	assert.Same(t, newer, s.streams[worker.ID])
}

func TestSendCancels(t *testing.T) {
	lease := domain.Lease{RunID: uuid.New(), Epoch: 4}
	st := newStream(uuid.New(), 2, 2, 2)
	st.held[lease] = false
	f := &streamStore{cancels: []domain.LeaseCancel{
		{WorkerID: st.workerID, StreamID: st.id, Lease: lease},
		{WorkerID: st.workerID, StreamID: st.id, Lease: assign().Lease},
		{WorkerID: uuid.New(), StreamID: uuid.New(), Lease: assign().Lease},
	}}
	s := newStreamService(t, f)
	s.put(st)

	s.sendCancels(context.Background())
	s.sendCancels(context.Background())

	require.Len(t, st.out, 1, "a held attempt is told once")
	assert.Equal(t, &lease, (<-st.out).TimedOut)
	assert.Equal(t, 1, st.free(), "the slot stays taken until the attempt ends")

	newer := newStream(st.workerID, 2, 2, 2)
	newer.held[lease] = false
	s.put(newer)
	s.sendCancels(context.Background())
	assert.Empty(t, newer.out, "the cancel is for the older stream")

	f.cancels[0].StreamID = newer.id
	newer.attached = false
	s.sendCancels(context.Background())
	assert.Empty(t, newer.out, "the attach tells the worker")

	newer.attached = true
	s.sendCancels(context.Background())
	assert.Len(t, newer.out, 1)
}

func TestACancelDoesNotWaitForAClaim(t *testing.T) {
	st := newStream(uuid.New(), 2, 2, 2)
	lease := assign().Lease
	st.held[lease] = false

	claiming, unblock := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s := newStreamService(t, &streamStore{
		cancels: []domain.LeaseCancel{{WorkerID: st.workerID, StreamID: st.id, Lease: lease}},
		claim: func(domain.ClaimRunsParams) ([]domain.Assign, error) {
			once.Do(func() { close(claiming) })
			<-unblock

			return nil, nil
		},
	})
	start(t, s)
	t.Cleanup(s.Stop)
	t.Cleanup(func() { close(unblock) })
	s.put(st)
	s.wakeClaim()
	<-claiming
	require.NoError(t, s.notifier.Notify(t.Context(), notifier.TopicCancel))

	select {
	case msg := <-st.out:
		assert.Equal(t, &lease, msg.TimedOut)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the cancel waits for the claim")
	}
}

func TestSendCancelsEndsTheStreamWhenItsBufferIsFull(t *testing.T) {
	st := newStream(uuid.New(), 1, 1, 0)
	lease := assign().Lease
	st.held[lease] = false
	s := newStreamService(t, &streamStore{cancels: []domain.LeaseCancel{{WorkerID: st.workerID, StreamID: st.id, Lease: lease}}})
	s.put(st)

	s.sendCancels(context.Background())

	assert.True(t, isEnded(st))
}

func TestListenRefusesWhileStopping(t *testing.T) {
	s := newStreamService(t, &streamStore{})
	s.Stop()

	err := s.Listen(context.Background(), domain.Worker{ID: uuid.New(), Slots: 1}, nil, func(streamMessage) error { return nil })

	assert.ErrorContains(t, err, "shutting down")
}
