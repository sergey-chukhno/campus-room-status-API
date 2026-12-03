package httpapi

import (
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

type buildingsResponse struct {
	Timestamp string        `json:"timestamp"`
	Buildings []buildingDTO `json:"buildings"`
}

type buildingDTO struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Floors  []string `json:"floors"`
}

type buildingRefDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type eventDTO struct {
	Title     string `json:"title"`
	Start     string `json:"start"`
	End       string `json:"end"`
	Organizer string `json:"organizer"`
}

type roomSummaryDTO struct {
	Code         string         `json:"code"`
	Name         string         `json:"name"`
	Building     buildingRefDTO `json:"building"`
	Floor        string         `json:"floor"`
	Capacity     int            `json:"capacity"`
	Type         string         `json:"type"`
	Status       string         `json:"status"`
	CurrentEvent *eventDTO      `json:"current_event"`
	NextEvent    *eventDTO      `json:"next_event"`
}

type roomsListResponse struct {
	Timestamp string           `json:"timestamp"`
	Filters   map[string]any   `json:"filters"`
	Count     int              `json:"count"`
	Rooms     []roomSummaryDTO `json:"rooms"`
}

type roomDetailDTO struct {
	Code          string         `json:"code"`
	Name          string         `json:"name"`
	Building      buildingRefDTO `json:"building"`
	Floor         string         `json:"floor"`
	Capacity      int            `json:"capacity"`
	Type          string         `json:"type"`
	Status        string         `json:"status"`
	CurrentEvent  *eventDTO      `json:"current_event"`
	NextEvent     *eventDTO      `json:"next_event"`
	ScheduleToday []eventDTO     `json:"schedule_today"`
}

type roomDetailResponse struct {
	Timestamp string        `json:"timestamp"`
	Room      roomDetailDTO `json:"room"`
}

type schedulePeriodDTO struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type roomScheduleResponse struct {
	RoomCode string            `json:"room_code"`
	Period   schedulePeriodDTO `json:"period"`
	Events   []eventDTO        `json:"events"`
}

type healthResponse struct {
	Status                     string  `json:"status"`
	Version                    string  `json:"version"`
	GoogleAdminAPIConnected    bool    `json:"google_admin_api_connected"`
	GoogleCalendarAPIConnected bool    `json:"google_calendar_api_connected"`
	LastSync                   *string `json:"last_sync"`
	ResponseTimeMS             int64   `json:"response_time_ms"`
}

func toBuildingDTO(b domain.Building) buildingDTO {
	floors := b.Floors
	if floors == nil {
		floors = []string{}
	}
	return buildingDTO{
		ID:      b.ID,
		Name:    b.Name,
		Address: b.Address,
		Floors:  floors,
	}
}

func toEventDTOPtr(ev *domain.Event) *eventDTO {
	if ev == nil {
		return nil
	}
	dto := toEventDTO(*ev)
	return &dto
}

func toEventDTO(ev domain.Event) eventDTO {
	return eventDTO{
		Title:     ev.Title,
		Start:     ev.Start.UTC().Format(time.RFC3339),
		End:       ev.End.UTC().Format(time.RFC3339),
		Organizer: ev.Organizer,
	}
}

func toRoomSummaryDTO(r room.RoomWithStatus) roomSummaryDTO {
	return roomSummaryDTO{
		Code: r.Room.Code,
		Name: r.Room.Name,
		Building: buildingRefDTO{
			ID:   r.Room.Building.ID,
			Name: r.Room.Building.Name,
		},
		Floor:        r.Room.Floor,
		Capacity:     r.Room.Capacity,
		Type:         r.Room.Type,
		Status:       string(r.Evaluation.Status),
		CurrentEvent: toEventDTOPtr(r.Evaluation.CurrentEvent),
		NextEvent:    toEventDTOPtr(r.Evaluation.NextEvent),
	}
}

func toRoomDetailDTO(r room.RoomWithStatus) roomDetailDTO {
	schedule := make([]eventDTO, 0, len(r.Evaluation.ScheduleToday))
	for _, ev := range r.Evaluation.ScheduleToday {
		schedule = append(schedule, toEventDTO(ev))
	}
	return roomDetailDTO{
		Code: r.Room.Code,
		Name: r.Room.Name,
		Building: buildingRefDTO{
			ID:   r.Room.Building.ID,
			Name: r.Room.Building.Name,
		},
		Floor:         r.Room.Floor,
		Capacity:      r.Room.Capacity,
		Type:          r.Room.Type,
		Status:        string(r.Evaluation.Status),
		CurrentEvent:  toEventDTOPtr(r.Evaluation.CurrentEvent),
		NextEvent:     toEventDTOPtr(r.Evaluation.NextEvent),
		ScheduleToday: schedule,
	}
}

func toHealthResponse(h domain.HealthStatus) healthResponse {
	var lastSync *string
	if h.LastSync != nil {
		formatted := h.LastSync.UTC().Format(time.RFC3339)
		lastSync = &formatted
	}
	return healthResponse{
		Status:                     h.Status,
		Version:                    h.Version,
		GoogleAdminAPIConnected:    h.GoogleAdminAPIConnected,
		GoogleCalendarAPIConnected: h.GoogleCalendarAPIConnected,
		LastSync:                   lastSync,
		ResponseTimeMS:             h.ResponseTimeMS,
	}
}
