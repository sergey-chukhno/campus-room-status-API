package realtime

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const defaultSubscriberBuffer = 64

// Filter narrows which events a subscriber receives.
// Empty fields act as wildcards.
type Filter struct {
	CampusID     string
	BuildingCode string
	RoomCode     string
}

func (f Filter) matches(evt Event) bool {
	if f.CampusID != "" && evt.CampusID != f.CampusID {
		return false
	}
	if f.BuildingCode != "" && !strings.EqualFold(evt.BuildingCode, f.BuildingCode) {
		return false
	}
	if f.RoomCode != "" && !strings.EqualFold(evt.RoomCode, f.RoomCode) {
		return false
	}
	return true
}

type subscriber struct {
	id     uint64
	filter Filter
	ch     chan Event
}

// Broker is a thread-safe in-process pub/sub hub for real-time campus events.
// Slow subscribers have excess events dropped non-blockingly so they can never
// stall the syncer, admin API, or other active SSE clients.
type Broker struct {
	mu      sync.RWMutex
	subs    map[uint64]*subscriber
	nextID  atomic.Uint64
	bufSize int
	nowFn   func() time.Time
}

// NewBroker constructs a Broker with bounded per-subscriber buffers.
func NewBroker() *Broker {
	return &Broker{
		subs:    make(map[uint64]*subscriber),
		bufSize: defaultSubscriberBuffer,
		nowFn:   func() time.Time { return time.Now().UTC() },
	}
}

// Subscribe registers a listener matching filter and returns a read-only event channel
// along with an idempotent unsubscribe function that removes the listener and closes the channel.
func (b *Broker) Subscribe(filter Filter) (<-chan Event, func()) {
	id := b.nextID.Add(1)
	sub := &subscriber{
		id: id,
		filter: Filter{
			CampusID:     strings.TrimSpace(filter.CampusID),
			BuildingCode: strings.TrimSpace(filter.BuildingCode),
			RoomCode:     strings.TrimSpace(filter.RoomCode),
		},
		ch: make(chan Event, b.bufSize),
	}

	b.mu.Lock()
	b.subs[id] = sub
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if s, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(s.ch)
			}
			b.mu.Unlock()
		})
	}

	return sub.ch, unsubscribe
}

// Publish fans out evt to all matching subscribers without ever blocking.
func (b *Broker) Publish(evt Event) Event {
	if evt.ID == "" {
		evt.ID = newUUIDv4()
	}
	if evt.OccurredAt.IsZero() {
		evt.OccurredAt = b.nowFn().UTC()
	}

	b.mu.RLock()
	for _, sub := range b.subs {
		if !sub.filter.matches(evt) {
			continue
		}
		select {
		case sub.ch <- evt:
		default:
			// Slow consumer: drop event rather than blocking publishers or other screens.
		}
	}
	b.mu.RUnlock()

	return evt
}

// SubscriberCount returns the number of currently active subscribers.
func (b *Broker) SubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}
