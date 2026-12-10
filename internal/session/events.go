package session

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/dana-team/studio/internal/ports"
)

// subscriberBuffer is how many events a subscriber may fall behind before
// it is dropped; a dropped subscriber's channel closes and it reconnects
// with the last id it saw.
const subscriberBuffer = 256

// bus fans a session's events out to its subscribers. Publishing never blocks.
type bus struct {
	mu   sync.Mutex
	subs map[string]map[*subscriber]struct{}
}

type subscriber struct {
	ch     chan ports.Event
	closed bool
}

func newBus() *bus { return &bus{subs: map[string]map[*subscriber]struct{}{}} }

func (b *bus) add(sessionID string) *subscriber {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := &subscriber{ch: make(chan ports.Event, subscriberBuffer)}
	if b.subs[sessionID] == nil {
		b.subs[sessionID] = map[*subscriber]struct{}{}
	}
	b.subs[sessionID][s] = struct{}{}
	return s
}

func (b *bus) remove(sessionID string, s *subscriber) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dropLocked(sessionID, s)
}

func (b *bus) dropLocked(sessionID string, s *subscriber) {
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
	delete(b.subs[sessionID], s)
	if len(b.subs[sessionID]) == 0 {
		delete(b.subs, sessionID)
	}
}

func (b *bus) publish(ev ports.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs[ev.SessionID] {
		select {
		case s.ch <- ev:
		default:
			b.dropLocked(ev.SessionID, s)
		}
	}
}

// emit records a persisted event in the Store (which numbers it) and sends
// it to the session's subscribers; a transient event (Seq 0) is only sent.
func (s *Service) emit(sessionID, eventType string, data any, persist bool) {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	var ev ports.Event
	if persist {
		var err error
		ev, err = s.d.Store.AppendEvent(context.Background(), sessionID, eventType, data)
		if err != nil {
			s.d.Log.Error("recording event", "session", sessionID, "type", eventType, "error", err)
			return
		}
	} else {
		b, err := json.Marshal(data)
		if err != nil {
			s.d.Log.Error("encoding event", "session", sessionID, "type", eventType, "error", err)
			return
		}
		ev = ports.Event{SessionID: sessionID, Type: eventType, Data: b, At: s.d.Now()}
	}
	s.bus.publish(ev)
}

// Subscribe replays the session's persisted events after seq `after`, then
// sends live ones. The channel closes when ctx ends, stop is called, or the
// subscriber falls too far behind.
func (s *Service) Subscribe(ctx context.Context, c ports.Caller, sessionID string, after int64) (<-chan ports.Event, func(), error) {
	if _, err := s.owned(ctx, c, sessionID); err != nil {
		return nil, nil, err
	}
	sub := s.bus.add(sessionID) // before reading the Store, so nothing falls in between
	past, err := s.d.Store.EventsAfter(ctx, sessionID, after)
	if err != nil {
		s.bus.remove(sessionID, sub)
		return nil, nil, err
	}
	out := make(chan ports.Event, subscriberBuffer)
	ctx, stop := context.WithCancel(ctx)
	go func() {
		defer close(out)
		defer s.bus.remove(sessionID, sub)
		send := func(ev ports.Event) bool {
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		last := after
		for _, ev := range past {
			if !send(ev) {
				return
			}
			last = ev.Seq
		}
		for {
			select {
			case ev, ok := <-sub.ch:
				if !ok {
					return
				}
				if ev.Seq > 0 {
					if ev.Seq <= last {
						continue
					}
					last = ev.Seq
				}
				if !send(ev) {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, stop, nil
}
