package agent

import (
	"sync"
	"time"
)

type EventType string

const (
	EventRunStatus         EventType = "run_status"
	EventThinkingDelta     EventType = "thinking_delta"
	EventContentDelta      EventType = "content_delta"
	EventToolStart         EventType = "tool_start"
	EventToolEnd           EventType = "tool_end"
	EventValidationRetry   EventType = "validation_retry"
	EventApprovalRequired  EventType = "approval_required"
	EventUserInputRequired EventType = "user_input_required"
	EventRunUsage          EventType = "run_usage"
	EventRunDone           EventType = "run_done"
	EventRunError          EventType = "run_error"
)

type Event struct {
	Seq       int       `json:"seq"`
	RunID     string    `json:"run_id"`
	Type      EventType `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload"`
}

type runChannel struct {
	history []Event
	closed  bool
	subs    map[chan Event]struct{}
}

// EventBus buffers per-run events for late-joining SSE clients and broadcasts live updates.
type EventBus struct {
	mu   sync.Mutex
	runs map[string]*runChannel
}

func NewEventBus() *EventBus {
	return &EventBus{
		runs: make(map[string]*runChannel),
	}
}

func (b *EventBus) Publish(runID string, typ EventType, payload any) {
	b.mu.Lock()
	defer b.mu.Unlock()

	rc, ok := b.runs[runID]
	if !ok {
		rc = &runChannel{subs: make(map[chan Event]struct{})}
		b.runs[runID] = rc
	}
	ev := Event{
		Seq:       len(rc.history) + 1,
		RunID:     runID,
		Type:      typ,
		Timestamp: time.Now().UTC(),
		Payload:   payload,
	}
	rc.history = append(rc.history, ev)
	for ch := range rc.subs {
		select {
		case ch <- ev:
		default:
			// Slow consumer: avoid blocking agent runtime.
		}
	}
}

func (b *EventBus) CloseRun(runID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rc, ok := b.runs[runID]
	if !ok || rc.closed {
		return
	}
	rc.closed = true
	for ch := range rc.subs {
		close(ch)
		delete(rc.subs, ch)
	}
}

// Subscribe replays buffered events for runID and returns a live channel plus an unsubscribe func.
func (b *EventBus) Subscribe(runID string) ([]Event, <-chan Event, bool, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	rc, ok := b.runs[runID]
	if !ok {
		rc = &runChannel{subs: make(map[chan Event]struct{})}
		b.runs[runID] = rc
	}

	replay := make([]Event, len(rc.history))
	copy(replay, rc.history)

	if rc.closed {
		ch := make(chan Event)
		close(ch)
		return replay, ch, true, func() {}
	}

	ch := make(chan Event, 128)
	rc.subs[ch] = struct{}{}
	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if cur, exists := b.runs[runID]; exists {
			if _, stillSub := cur.subs[ch]; stillSub {
				delete(cur.subs, ch)
				close(ch)
			}
		}
	}
	return replay, ch, false, unsub
}
