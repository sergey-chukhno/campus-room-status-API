package domain

import (
	"errors"
	"time"
)

// Domain sentinel errors shared across application layers.
var (
	ErrCampusNotFound   = errors.New("campus not found")
	ErrBuildingNotFound = errors.New("building not found")
	ErrRoomNotFound     = errors.New("room not found")
	ErrCacheNotReady    = errors.New("cache not ready")
	ErrInvalidPeriod    = errors.New("invalid time period")
	ErrClosureOverlap   = errors.New("closure overlaps with existing closure")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrWebhookNotFound  = errors.New("webhook subscription not found")
	ErrInvalidWebhook   = errors.New("invalid webhook configuration")
)

// RoomStatus represents the mandatory room availability statuses.
type RoomStatus string

const (
	StatusAvailable   RoomStatus = "available"
	StatusOccupied    RoomStatus = "occupied"
	StatusUpcoming    RoomStatus = "upcoming"
	StatusMaintenance RoomStatus = "maintenance"
)

// IsValid reports whether s is one of the four mandatory room statuses.
func (s RoomStatus) IsValid() bool {
	switch s {
	case StatusAvailable, StatusOccupied, StatusUpcoming, StatusMaintenance:
		return true
	default:
		return false
	}
}

// ClosureScope defines whether an administrative closure targets a room or an entire building.
type ClosureScope string

const (
	ClosureScopeRoom     ClosureScope = "room"
	ClosureScopeBuilding ClosureScope = "building"
)

// Campus represents a physical campus associated with one Google Workspace configuration.
type Campus struct {
	ID        string
	Slug      string
	Name      string
	Timezone  string
	IsDefault bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// WorkspaceConfig holds non-secret Google Workspace integration settings for a campus.
type WorkspaceConfig struct {
	ID                  string
	CampusID            string
	ProviderMode        string
	CustomerID          string
	Domain              string
	DelegatedAdminEmail string
	CredentialsRef      string
	MetadataTTL         time.Duration
	EventsTTL           time.Duration
	Enabled             bool
}

// Building represents a campus building returned by GET /api/v1/buildings.
type Building struct {
	ID      string
	Name    string
	Address string
	Floors  []string
}

// BuildingRef is the compact building reference nested inside a room response.
type BuildingRef struct {
	ID   string
	Name string
}

// Room represents a campus room resource discovered from Google Workspace.
type Room struct {
	Code          string
	Name          string
	ResourceID    string
	ResourceEmail string
	Building      BuildingRef
	Floor         string
	Capacity      int
	Type          string
}

// Event represents a Google Calendar event on a room calendar.
type Event struct {
	ID        string
	Title     string
	Start     time.Time
	End       time.Time
	Organizer string
	Cancelled bool
}

// Closure represents an administrative maintenance/closure period for a room or building.
type Closure struct {
	ID         string
	CampusID   string
	ScopeType  ClosureScope
	TargetCode string
	StartsAt   time.Time
	EndsAt     time.Time
	Reason     string
	CreatedBy  string
	CreatedAt  time.Time
}

// RoomEvaluation is the deterministic availability state of a room at a point in time.
type RoomEvaluation struct {
	Status        RoomStatus
	CurrentEvent  *Event
	NextEvent     *Event
	ScheduleToday []Event
	ActiveClosure *Closure
}

// HealthStatus represents the application and Google API connectivity state for GET /api/v1/health.
type HealthStatus struct {
	Status                     string
	Version                    string
	GoogleAdminAPIConnected    bool
	GoogleCalendarAPIConnected bool
	LastSync                   *time.Time
	ResponseTimeMS             int64
}

// OverrideEntityType defines whether a metadata override applies to a building or a room.
type OverrideEntityType string

const (
	OverrideEntityBuilding OverrideEntityType = "building"
	OverrideEntityRoom     OverrideEntityType = "room"
)

// MetadataOverride represents an optional per-campus override for Google Workspace
// building or room metadata when Workspace fields are missing or opaque.
type MetadataOverride struct {
	ID                   string
	CampusID             string
	EntityType           OverrideEntityType
	ExternalKey          string
	CodeOverride         *string
	NameOverride         *string
	AddressOverride      *string
	FloorsOverride       []string
	BuildingCodeOverride *string
	FloorOverride        *string
	TypeOverride         *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// OccupancyObservation represents one 15-minute bucketed historical status sample
// for a room, persisted in occupancy_observations for analytics and predictions.
type OccupancyObservation struct {
	CampusID     string
	RoomCode     string
	BuildingCode string
	ObservedAt   time.Time
	DayOfWeek    int // 0=Sunday .. 6=Saturday in campus local timezone
	SlotHour     int // 0..23 in campus local timezone
	Status       RoomStatus
}

// WebhookDeliveryStatus tracks the lifecycle of a durable webhook delivery attempt.
type WebhookDeliveryStatus string

const (
	WebhookDeliveryPending   WebhookDeliveryStatus = "pending"
	WebhookDeliveryDelivered WebhookDeliveryStatus = "delivered"
	WebhookDeliveryFailed    WebhookDeliveryStatus = "failed"
	WebhookDeliveryDead      WebhookDeliveryStatus = "dead"
)

// WebhookSubscription represents an admin-registered outbound webhook target for a campus.
type WebhookSubscription struct {
	ID               string
	CampusID         string
	URL              string
	Events           []string
	SigningSecretRef string
	Active           bool
	CreatedAt        time.Time
}

// WebhookDelivery represents a single durable outbound event delivery row.
type WebhookDelivery struct {
	ID             string
	SubscriptionID string
	EventID        string
	EventType      string
	Payload        []byte
	Status         WebhookDeliveryStatus
	Attempts       int
	NextAttemptAt  time.Time
	LastHTTPStatus *int
	LastError      string
	CreatedAt      time.Time
	DeliveredAt    *time.Time
}

// ClaimedWebhookDelivery pairs a claimed delivery row with its target subscription details.
type ClaimedWebhookDelivery struct {
	WebhookDelivery
	TargetURL        string
	SigningSecretRef string
}
