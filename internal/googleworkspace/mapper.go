package googleworkspace

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	admin "google.golang.org/api/admin/directory/v1"
	calendar "google.golang.org/api/calendar/v3"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	defaultBuildingID   = "DEFAULT"
	defaultBuildingName = "Campus"
)

// MapBuilding converts a Google Admin SDK Building into a domain.Building.
func MapBuilding(b *admin.Building) domain.Building {
	if b == nil {
		return domain.Building{}
	}

	var addrParts []string
	if b.Address != nil {
		for _, line := range b.Address.AddressLines {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				addrParts = append(addrParts, trimmed)
			}
		}
		cityLine := strings.TrimSpace(strings.TrimSpace(b.Address.PostalCode) + " " + strings.TrimSpace(b.Address.Locality))
		if cityLine != "" {
			addrParts = append(addrParts, cityLine)
		}
	}

	floors := make([]string, len(b.FloorNames))
	copy(floors, b.FloorNames)

	name := strings.TrimSpace(b.BuildingName)
	if name == "" {
		name = strings.TrimSpace(b.BuildingId)
	}

	return domain.Building{
		ID:      strings.TrimSpace(b.BuildingId),
		Name:    name,
		Address: strings.Join(addrParts, ", "),
		Floors:  floors,
	}
}

// MapCalendarResource converts a Google Admin SDK CalendarResource into a domain.Room
// using deterministic fallbacks for code, type, and building when Workspace fields are absent.
func MapCalendarResource(r *admin.CalendarResource, buildingNames map[string]string) domain.Room {
	if r == nil {
		return domain.Room{}
	}

	name := strings.TrimSpace(r.ResourceName)
	code := deriveRoomCode(r.ResourceId, name)

	buildingID := strings.TrimSpace(r.BuildingId)
	buildingName := ""
	if buildingID == "" {
		buildingID = defaultBuildingID
		buildingName = defaultBuildingName
	} else if bn, ok := buildingNames[buildingID]; ok && bn != "" {
		buildingName = bn
	} else {
		buildingName = buildingID
	}

	roomType := strings.TrimSpace(r.ResourceType)
	if roomType == "" {
		roomType = mapResourceCategory(r.ResourceCategory)
	}

	return domain.Room{
		Code:          code,
		Name:          name,
		ResourceID:    strings.TrimSpace(r.ResourceId),
		ResourceEmail: strings.TrimSpace(r.ResourceEmail),
		Building: domain.BuildingRef{
			ID:   buildingID,
			Name: buildingName,
		},
		Floor:    strings.TrimSpace(r.FloorName),
		Capacity: int(r.Capacity),
		Type:     roomType,
	}
}

// MapCalendarEvent converts a Google Calendar Event into a domain.Event.
// Returns (event, false) if the event lacks valid start/end timestamps.
// Only Organizer.DisplayName is extracted (raw email addresses are never exposed).
func MapCalendarEvent(ev *calendar.Event) (domain.Event, bool) {
	if ev == nil || ev.Start == nil || ev.End == nil {
		return domain.Event{}, false
	}

	start, ok := parseGoogleEventTime(ev.Start)
	if !ok {
		return domain.Event{}, false
	}
	end, ok := parseGoogleEventTime(ev.End)
	if !ok || !end.After(start) {
		return domain.Event{}, false
	}

	organizer := ""
	if ev.Organizer != nil {
		organizer = strings.TrimSpace(ev.Organizer.DisplayName)
	}

	return domain.Event{
		ID:        strings.TrimSpace(ev.Id),
		Title:     strings.TrimSpace(ev.Summary),
		Start:     start,
		End:       end,
		Organizer: organizer,
		Cancelled: strings.EqualFold(strings.TrimSpace(ev.Status), "cancelled"),
	}, true
}

// ApplyMetadataOverrides merges optional per-campus PostgreSQL metadata overrides
// onto discovered buildings and rooms without mutating the input slices.
func ApplyMetadataOverrides(meta MetadataResult, overrides []domain.MetadataOverride) MetadataResult {
	bldgOverrides := make(map[string]domain.MetadataOverride)
	roomOverrides := make(map[string]domain.MetadataOverride)

	for _, ov := range overrides {
		switch ov.EntityType {
		case domain.OverrideEntityBuilding:
			bldgOverrides[ov.ExternalKey] = ov
		case domain.OverrideEntityRoom:
			roomOverrides[ov.ExternalKey] = ov
		}
	}

	buildings := make([]domain.Building, len(meta.Buildings))
	buildingNames := make(map[string]string, len(meta.Buildings))
	for i, b := range meta.Buildings {
		bCopy := b
		bCopy.Floors = slices.Clone(b.Floors)
		if ov, ok := bldgOverrides[b.ID]; ok {
			if ov.CodeOverride != nil && *ov.CodeOverride != "" {
				bCopy.ID = *ov.CodeOverride
			}
			if ov.NameOverride != nil && *ov.NameOverride != "" {
				bCopy.Name = *ov.NameOverride
			}
			if ov.AddressOverride != nil && *ov.AddressOverride != "" {
				bCopy.Address = *ov.AddressOverride
			}
			if len(ov.FloorsOverride) > 0 {
				bCopy.Floors = slices.Clone(ov.FloorsOverride)
			}
		}
		buildings[i] = bCopy
		buildingNames[bCopy.ID] = bCopy.Name
	}

	rooms := make([]domain.Room, len(meta.Rooms))
	seenCodes := make(map[string]int, len(meta.Rooms))
	for i, r := range meta.Rooms {
		rCopy := r
		if ov, ok := roomOverrides[r.ResourceEmail]; ok {
			if ov.CodeOverride != nil && *ov.CodeOverride != "" {
				rCopy.Code = *ov.CodeOverride
			}
			if ov.NameOverride != nil && *ov.NameOverride != "" {
				rCopy.Name = *ov.NameOverride
			}
			if ov.BuildingCodeOverride != nil && *ov.BuildingCodeOverride != "" {
				rCopy.Building.ID = *ov.BuildingCodeOverride
			}
			if ov.FloorOverride != nil && *ov.FloorOverride != "" {
				rCopy.Floor = *ov.FloorOverride
			}
			if ov.TypeOverride != nil && *ov.TypeOverride != "" {
				rCopy.Type = *ov.TypeOverride
			}
		}

		if bn, ok := buildingNames[rCopy.Building.ID]; ok && bn != "" {
			rCopy.Building.Name = bn
		}

		// Guarantee deterministic unique room codes even if two resources share a name.
		baseCode := rCopy.Code
		if baseCode == "" {
			baseCode = fmt.Sprintf("ROOM-%d", i+1)
		}
		if count := seenCodes[baseCode]; count > 0 {
			rCopy.Code = fmt.Sprintf("%s-%d", baseCode, count+1)
		} else {
			rCopy.Code = baseCode
		}
		seenCodes[baseCode]++

		rooms[i] = rCopy
	}

	return MetadataResult{
		Buildings: buildings,
		Rooms:     rooms,
	}
}

func parseGoogleEventTime(dt *calendar.EventDateTime) (time.Time, bool) {
	if dt == nil {
		return time.Time{}, false
	}
	if s := strings.TrimSpace(dt.DateTime); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
	if d := strings.TrimSpace(dt.Date); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}

func mapResourceCategory(cat string) string {
	switch strings.ToUpper(strings.TrimSpace(cat)) {
	case "CONFERENCE_ROOM":
		return "Salle de réunion"
	case "OTHER":
		return "Autre"
	default:
		return "Salle"
	}
}

// deriveRoomCode keeps resourceId when it looks like a clean human code (e.g. "AMPHI-A"),
// otherwise generates an uppercase ASCII slug from resourceName.
func deriveRoomCode(resourceID, resourceName string) string {
	id := strings.TrimSpace(resourceID)
	if isCleanRoomCode(id) {
		return strings.ToUpper(id)
	}
	if slug := slugifyCode(resourceName); slug != "" {
		return slug
	}
	return strings.ToUpper(id)
}

func isCleanRoomCode(s string) bool {
	if len(s) < 2 || len(s) > 32 {
		return false
	}
	hasLetter := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			hasLetter = true
		case r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return hasLetter
}

func slugifyCode(s string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.TrimSpace(s) {
		r = foldAccent(r)
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(unicode.ToUpper(r))
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func foldAccent(r rune) rune {
	switch r {
	case 'à', 'â', 'ä', 'À', 'Â', 'Ä':
		return 'A'
	case 'é', 'è', 'ê', 'ë', 'É', 'È', 'Ê', 'Ë':
		return 'E'
	case 'î', 'ï', 'Î', 'Ï':
		return 'I'
	case 'ô', 'ö', 'Ô', 'Ö':
		return 'O'
	case 'ù', 'û', 'ü', 'Ù', 'Û', 'Ü':
		return 'U'
	case 'ç', 'Ç':
		return 'C'
	default:
		return r
	}
}
