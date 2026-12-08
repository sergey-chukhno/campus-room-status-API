package realtime

import (
	"sync"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestBroker_FilteringCampusIsolationAndUnsubscribe(t *testing.T) {
	b := NewBroker()

	chAllA, unsubAllA := b.Subscribe(Filter{CampusID: "campus-a"})
	defer unsubAllA()

	chRoomA, unsubRoomA := b.Subscribe(Filter{CampusID: "campus-a", RoomCode: "amphi-a"})
	defer unsubRoomA()

	chCampusB, unsubB := b.Subscribe(Filter{CampusID: "campus-b"})
	defer unsubB()

	if got := b.SubscriberCount(); got != 3 {
		t.Fatalf("SubscriberCount = %d, want 3", got)
	}

	published := b.Publish(Event{
		Type:         EventRoomStatusChanged,
		CampusID:     "campus-a",
		CampusSlug:   "paris",
		BuildingCode: "BAT-A",
		RoomCode:     "AMPHI-A",
		Data: RoomStatusChangedData{
			RoomCode:       "AMPHI-A",
			BuildingCode:   "BAT-A",
			PreviousStatus: domain.StatusAvailable,
			CurrentStatus:  domain.StatusOccupied,
		},
	})
	if published.ID == "" || published.OccurredAt.IsZero() {
		t.Fatalf("Publish should auto-populate ID and OccurredAt, got %+v", published)
	}

	// Both campus-a subscribers receive it (case-insensitive room filter)
	select {
	case evt := <-chAllA:
		if evt.ID != published.ID {
			t.Errorf("chAllA got id %q, want %q", evt.ID, published.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting on chAllA")
	}

	select {
	case evt := <-chRoomA:
		if evt.RoomCode != "AMPHI-A" {
			t.Errorf("chRoomA got room %q, want AMPHI-A", evt.RoomCode)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting on chRoomA")
	}

	// Campus B must NOT receive campus A's event
	select {
	case evt := <-chCampusB:
		t.Fatalf("campus-b received leaked campus-a event: %+v", evt)
	case <-time.After(30 * time.Millisecond):
	}

	// Idempotent unsubscribe closes channel and decrements count
	unsubRoomA()
	unsubRoomA()
	if got := b.SubscriberCount(); got != 2 {
		t.Fatalf("SubscriberCount after unsub = %d, want 2", got)
	}
	if _, ok := <-chRoomA; ok {
		t.Fatal("expected chRoomA to be closed after unsubscribe")
	}
}

func TestBroker_SlowConsumerDoesNotBlockAndConcurrentRace(t *testing.T) {
	b := NewBroker()

	// Subscriber that never reads from its channel (slow consumer)
	_, unsubSlow := b.Subscribe(Filter{CampusID: "c1"})
	defer unsubSlow()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				b.Publish(Event{
					Type:     EventRoomStatusChanged,
					CampusID: "c1",
					RoomCode: "A101",
				})
			}
		}()
	}

	// Concurrent subscribe/unsubscribe churn
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_, unsub := b.Subscribe(Filter{CampusID: "c1"})
				unsub()
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Publish blocked on slow consumer")
	}
}
