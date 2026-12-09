package discord

import "sync"

// statusQueue carries an agent's updates from its reading loop to the
// goroutine that posts them. push never blocks.
type statusQueue struct {
	mu     sync.Mutex
	items  []string
	closed bool
	ready  chan struct{}
}

func newStatusQueue() *statusQueue {
	return &statusQueue{ready: make(chan struct{}, 1)}
}

func (q *statusQueue) push(status string) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items, status)
	q.mu.Unlock()
	q.signal()
}

// close ends the queue once what is in it has been taken.
func (q *statusQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.signal()
}

func (q *statusQueue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// wait returns everything queued, waiting for something if empty. ok is
// false once the queue is closed and drained.
func (q *statusQueue) wait() (items []string, ok bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			items, q.items = q.items, nil
			q.mu.Unlock()
			return items, true
		}
		if q.closed {
			q.mu.Unlock()
			return nil, false
		}
		q.mu.Unlock()
		<-q.ready
	}
}
