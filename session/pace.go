package session

import (
	"cmp"
	"context"
	"sync"
	"time"
)

const (
	// limitPeriod is what Cloudflare counts a user's requests over: more than 1,200 in it have all of them refused for as long again (https://developers.cloudflare.com/fundamentals/api/reference/limits/).
	limitPeriod = 5 * time.Minute
	// usualPace leaves the dashboard and the user's other programs a part of the 1,200.
	usualPace = 1000
)

// Pace keeps requests under Cloudflare's limit for a user, which the dashboard counts towards too: one that would be too many waits until it is not, or its context ends. The zero value is ready to use, and must not be copied after that.
type Pace struct {
	// Requests is how many may start within any five minutes, 1,000 when zero.
	Requests int

	mu    sync.Mutex
	sent  []time.Time
	head  int
	count int
}

// wait returns once another request may start, and counts it.
func (p *Pace) wait(ctx context.Context) error {
	for {
		left := p.take()
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(left):
		}
	}
}

// take counts a request that starts now, or returns how long it has to wait before it asks again.
func (p *Pace) take() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for p.count > 0 && now.Sub(p.sent[p.head]) >= limitPeriod {
		p.head++
		if p.head == len(p.sent) {
			p.head = 0
		}
		p.count--
	}
	limit := max(1, cmp.Or(p.Requests, usualPace))
	if p.count >= limit {
		return limitPeriod - now.Sub(p.sent[p.head])
	}
	if p.count == len(p.sent) {
		size := min(limit, max(16, len(p.sent)*2))
		next := make([]time.Time, size)
		n := copy(next, p.sent[p.head:])
		copy(next[n:], p.sent[:p.head])
		p.sent = next
		p.head = 0
	}
	tail := p.head + p.count
	if tail >= len(p.sent) {
		tail -= len(p.sent)
	}
	p.sent[tail] = now
	p.count++
	return 0
}
