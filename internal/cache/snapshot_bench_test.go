package cache

import (
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// BenchmarkCampusCache_ReadParallel measures concurrent multi-core read throughput
// of our immutable snapshot pointers under CampusCache's sync.RWMutex.
func BenchmarkCampusCache_ReadParallel(b *testing.B) {
	now := time.Now().UTC()
	reg := NewRegistry()
	cc := reg.GetOrCreate("campus-bench")

	rooms := make([]domain.Room, 50)
	eventsByRoom := make(map[string][]domain.Event, 50)
	for i := range rooms {
		code := "ROOM"
		rooms[i] = domain.Room{Code: code, Building: domain.BuildingRef{ID: "BAT-A"}}
		eventsByRoom[code] = []domain.Event{{ID: "e1", Start: now, End: now.Add(time.Hour)}}
	}

	cc.SetMetadata(NewMetadataSnapshot(nil, rooms, now, time.Hour))
	cc.SetEvents(NewEventsSnapshot(eventsByRoom, now, now.Add(24*time.Hour), now, 2*time.Minute))

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			meta := cc.Metadata()
			evts := cc.Events()
			if meta == nil || evts == nil {
				b.Fatal("expected populated snapshots")
			}
		}
	})
}
