package analytics

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func sampleOccupancyReport() OccupancyReport {
	return OccupancyReport{
		From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 12, 7, 23, 59, 0, 0, time.UTC),
		Summary: OccupancySummary{
			TotalObservations: 10,
			AvailableCount:    4,
			OccupiedCount:     5,
			UpcomingCount:     1,
			OccupancyRate:     0.5,
		},
		ByBuilding: []BuildingOccupancyStat{
			{BuildingCode: "BAT-A", OccupancySummary: OccupancySummary{TotalObservations: 10, AvailableCount: 4, OccupiedCount: 5, UpcomingCount: 1, OccupancyRate: 0.5}},
		},
		ByRoom: []RoomOccupancyStat{
			{RoomCode: "AMPHI-A", BuildingCode: "BAT-A", OccupancySummary: OccupancySummary{TotalObservations: 6, OccupiedCount: 4, AvailableCount: 2, OccupancyRate: 0.6667}},
			{RoomCode: "=HYPERLINK(1)", BuildingCode: "BAT-A", OccupancySummary: OccupancySummary{TotalObservations: 4, OccupiedCount: 1, AvailableCount: 2, UpcomingCount: 1, OccupancyRate: 0.25}},
		},
		ByHour: []HourOccupancyStat{
			{SlotHour: 10, OccupancySummary: OccupancySummary{TotalObservations: 10, OccupiedCount: 5, AvailableCount: 4, UpcomingCount: 1, OccupancyRate: 0.5}},
		},
		ByDayOfWeek: []WeekdayOccupancyStat{
			{DayOfWeek: 1, DayName: "Monday", OccupancySummary: OccupancySummary{TotalObservations: 10, OccupiedCount: 5, AvailableCount: 4, UpcomingCount: 1, OccupancyRate: 0.5}},
		},
	}
}

func TestRenderCSV_SchemaAndFormulaNeutralization(t *testing.T) {
	campus := domain.Campus{ID: "c-1", Slug: "paris", Name: "Paris Campus"}
	report := sampleOccupancyReport()

	var buf bytes.Buffer
	if err := RenderCSV(&buf, campus, report); err != nil {
		t.Fatalf("RenderCSV: %v", err)
	}

	records, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("parse rendered CSV: %v", err)
	}

	// 1 header + 1 summary + 1 building + 2 rooms + 1 hour + 1 weekday = 7 rows
	if len(records) != 7 {
		t.Fatalf("CSV row count = %d, want 7", len(records))
	}
	for i, row := range records {
		if len(row) != 11 {
			t.Errorf("row %d has %d columns, want 11", i, len(row))
		}
	}

	// Verify CSV formula-injection neutralization on "=HYPERLINK(1)"
	if records[4][2] != "'=HYPERLINK(1)" {
		t.Errorf("room cell = %q, want formula-neutralized \"'=HYPERLINK(1)\"", records[4][2])
	}
}

func TestRenderPDF_ValidSignatureAndEmptyState(t *testing.T) {
	campus := domain.Campus{ID: "c-1", Slug: "marseille", Name: "Campus Marseille Luminy"}

	// Populated report
	var buf bytes.Buffer
	if err := RenderPDF(&buf, campus, sampleOccupancyReport()); err != nil {
		t.Fatalf("RenderPDF populated: %v", err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("%PDF-")) {
		t.Fatalf("PDF output missing %%PDF- header (got %q)", buf.Bytes()[:min(16, buf.Len())])
	}
	if buf.Len() < 1000 {
		t.Errorf("PDF output unexpectedly small: %d bytes", buf.Len())
	}

	// Empty report
	var emptyBuf bytes.Buffer
	emptyReport := OccupancyReport{
		From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
	}
	if err := RenderPDF(&emptyBuf, campus, emptyReport); err != nil {
		t.Fatalf("RenderPDF empty: %v", err)
	}
	if !bytes.HasPrefix(emptyBuf.Bytes(), []byte("%PDF-")) {
		t.Fatalf("empty PDF output missing %%PDF- header")
	}
}
