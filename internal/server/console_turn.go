package server

import (
	"context"
	"errors"
	"sync"
	"time"
)

// One message to the assistant is a turn. It has a budget of time for the assistant's work, which time spent waiting
// for the person does not use up, and once it is over nothing it asked can still be answered.

// maxPersonWait is the most waiting that is not counted, so a turn that only ever waits ends too.
var maxPersonWait = time.Hour

type turnState struct {
	ctx context.Context // cancelled when the turn is over; the cards and questions wait on it
	end context.CancelFunc

	mu    sync.Mutex
	open  int // how many cards or questions are waiting now
	since time.Time
	total time.Duration
}

type turnKey struct{}

func newTurn(parent context.Context) *turnState {
	ctx, end := context.WithCancel(parent)
	return &turnState{ctx: ctx, end: end}
}

func turnFrom(ctx context.Context) *turnState {
	t, _ := ctx.Value(turnKey{}).(*turnState)
	return t
}

// waiting marks the start of a wait for the person; call what it returns when the wait is over. Waits that overlap
// count once.
func (t *turnState) waiting() func() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == 0 {
		t.since = time.Now()
	}
	t.open++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.open--; t.open == 0 {
			t.total += time.Since(t.since)
		}
	}
}

// waited is how long the turn has waited for the person so far.
func (t *turnState) waited() time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open > 0 {
		return t.total + time.Since(t.since)
	}
	return t.total
}

var errWorkBudget = errors.New("the time for this message is used up")

// withWorkBudget is a context that ends after budget of time not spent waiting for the person. When it does, the turn
// is over too, so a card left open cannot be answered into a run that has stopped.
func withWorkBudget(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	t := turnFrom(parent)
	start, before, uncounted := time.Now(), t.waited(), maxPersonWait
	go func() {
		for {
			left := budget - (time.Since(start) - min(t.waited()-before, uncounted))
			if left <= 0 {
				if t != nil {
					t.end()
				}
				cancel(errWorkBudget)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(max(left, 10*time.Millisecond), time.Second)):
			}
		}
	}()
	return ctx, func() { cancel(context.Canceled) }
}
