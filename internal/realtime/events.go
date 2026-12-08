package realtime

import (
	"crypto/rand"
	"fmt"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// EventType identifies the kind of real-time campus event emitted by the broker.
type EventType string

const (
	EventRoomStatusChanged EventType = "room.status_changed"
	EventClosureCreated    EventType = "closure.created"
	EventClosureDeleted    EventType = "closure.deleted"
)

// Event is the canonical zero-PII real-time envelope shared by SSE (M5-E1) and Webhooks (M5-E2).
type Event struct {
	ID           string    `json:"id"`
	Type         EventType `json:"type"`
	CampusID     string    `json:"campus_id"`
	CampusSlug   string    `json:"campus_slug,omitempty"`
	BuildingCode string    `json:"building_code,omitempty"`
	RoomCode     string    `json:"room_code,omitempty"`
	OccurredAt   time.Time `json:"occurred_at"`
	Data         any       `json:"data"`
}

// RoomStatusChangedData is the payload for EventRoomStatusChanged.
type RoomStatusChangedData struct {
	RoomCode       string            `json:"room_code"`
	BuildingCode   string            `json:"building_code"`
	PreviousStatus domain.RoomStatus `json:"previous_status"`
	CurrentStatus  domain.RoomStatus `json:"current_status"`
}

// ClosureEventData is the payload for EventClosureCreated and EventClosureDeleted.
type ClosureEventData struct {
	ClosureID  string              `json:"closure_id"`
	ScopeType  domain.ClosureScope `json:"scope_type,omitempty"`
	TargetCode string              `json:"target_code,omitempty"`
	StartsAt   *time.Time          `json:"starts_at,omitempty"`
	EndsAt     *time.Time          `json:"ends_at,omitempty"`
	Reason     string              `json:"reason,omitempty"`
}

// newUUIDv4 generates a random RFC 4122 version 4 UUID using crypto/rand.
func newUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
