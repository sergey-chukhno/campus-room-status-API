package domain

import "time"

// OccupancyQuery defines the bounded query window and optional filters
// for campus occupancy statistics.
type OccupancyQuery struct {
	CampusID     string
	From         time.Time
	To           time.Time
	BuildingCode string
	RoomCode     string
}

// StatusCounts holds raw observation counts across all four room statuses.
type StatusCounts struct {
	Total       int
	Available   int
	Occupied    int
	Upcoming    int
	Maintenance int
}

// RoomOccupancyRow holds aggregated counts for a single room.
type RoomOccupancyRow struct {
	RoomCode     string
	BuildingCode string
	Counts       StatusCounts
}

// BuildingOccupancyRow holds aggregated counts for a single building.
type BuildingOccupancyRow struct {
	BuildingCode string
	Counts       StatusCounts
}

// HourOccupancyRow holds aggregated counts for a campus-local hour of day (0-23).
type HourOccupancyRow struct {
	SlotHour int
	Counts   StatusCounts
}

// WeekdayOccupancyRow holds aggregated counts for a campus-local weekday (0=Sunday..6=Saturday).
type WeekdayOccupancyRow struct {
	DayOfWeek int
	Counts    StatusCounts
}

// OccupancyAggregates groups all SQL breakdowns returned for an OccupancyQuery.
type OccupancyAggregates struct {
	Summary     StatusCounts
	ByRoom      []RoomOccupancyRow
	ByBuilding  []BuildingOccupancyRow
	ByHour      []HourOccupancyRow
	ByDayOfWeek []WeekdayOccupancyRow
}

// PredictionQuery defines the exact pattern lookup for explainable availability prediction.
type PredictionQuery struct {
	CampusID  string
	RoomCode  string
	DayOfWeek int
	SlotHour  int
	Since     time.Time
	Until     time.Time
}
