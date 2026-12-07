package analytics

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/go-pdf/fpdf"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// RenderCSV writes report as a flat, spreadsheet-safe 11-column CSV document.
func RenderCSV(w io.Writer, _ domain.Campus, report OccupancyReport) error {
	cw := csv.NewWriter(w)

	header := []string{
		"section",
		"building_code",
		"room_code",
		"slot_hour",
		"day_of_week",
		"total_observations",
		"available_count",
		"occupied_count",
		"upcoming_count",
		"maintenance_count",
		"occupancy_rate",
	}
	if err := cw.Write(header); err != nil {
		return fmt.Errorf("write csv header: %w", err)
	}

	writeRow := func(section, building, room, hour, weekday string, s OccupancySummary) error {
		return cw.Write([]string{
			section,
			sanitizeCSVCell(building),
			sanitizeCSVCell(room),
			hour,
			weekday,
			strconv.Itoa(s.TotalObservations),
			strconv.Itoa(s.AvailableCount),
			strconv.Itoa(s.OccupiedCount),
			strconv.Itoa(s.UpcomingCount),
			strconv.Itoa(s.MaintenanceCount),
			fmt.Sprintf("%.4f", s.OccupancyRate),
		})
	}

	if err := writeRow("summary", report.BuildingCode, report.RoomCode, "", "", report.Summary); err != nil {
		return fmt.Errorf("write csv summary: %w", err)
	}
	for _, b := range report.ByBuilding {
		if err := writeRow("building", b.BuildingCode, "", "", "", b.OccupancySummary); err != nil {
			return fmt.Errorf("write csv building %s: %w", b.BuildingCode, err)
		}
	}
	for _, rm := range report.ByRoom {
		if err := writeRow("room", rm.BuildingCode, rm.RoomCode, "", "", rm.OccupancySummary); err != nil {
			return fmt.Errorf("write csv room %s: %w", rm.RoomCode, err)
		}
	}
	for _, hr := range report.ByHour {
		if err := writeRow("hour", "", "", fmt.Sprintf("%02d:00", hr.SlotHour), "", hr.OccupancySummary); err != nil {
			return fmt.Errorf("write csv hour %d: %w", hr.SlotHour, err)
		}
	}
	for _, wd := range report.ByDayOfWeek {
		if err := writeRow("weekday", "", "", "", wd.DayName, wd.OccupancySummary); err != nil {
			return fmt.Errorf("write csv weekday %s: %w", wd.DayName, err)
		}
	}

	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("flush csv writer: %w", err)
	}
	return nil
}

// sanitizeCSVCell neutralizes spreadsheet formula injection (CSV/DDE injection)
// on text fields starting with =, +, -, @, tab, or carriage return.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

// RenderPDF writes a formatted A4 executive occupancy report using pure-Go fpdf.
func RenderPDF(w io.Writer, campus domain.Campus, report OccupancyReport) error {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(14, 14, 14)
	pdf.SetAutoPageBreak(true, 16)
	pdf.AddPage()

	tr := pdf.UnicodeTranslatorFromDescriptor("")

	// Title banner
	pdf.SetFillColor(15, 23, 42)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetFont("Helvetica", "B", 15)
	pdf.CellFormat(182, 11, tr("RoomStatusCampus - Occupancy Report"), "", 1, "L", true, 0, "")

	pdf.SetFont("Helvetica", "", 9.5)
	campusLabel := campus.Name
	if campusLabel == "" {
		campusLabel = campus.Slug
	}
	metaLine := fmt.Sprintf(
		"Campus: %s (%s)   |   Period: %s to %s (UTC)",
		campusLabel,
		campus.Slug,
		report.From.UTC().Format("2006-01-02 15:04"),
		report.To.UTC().Format("2006-01-02 15:04"),
	)
	pdf.CellFormat(182, 7, tr(metaLine), "", 1, "L", true, 0, "")

	if report.BuildingCode != "" || report.RoomCode != "" {
		var parts []string
		if report.BuildingCode != "" {
			parts = append(parts, "Building="+report.BuildingCode)
		}
		if report.RoomCode != "" {
			parts = append(parts, "Room="+report.RoomCode)
		}
		pdf.CellFormat(182, 6, tr("Filters: "+strings.Join(parts, ", ")), "", 1, "L", true, 0, "")
	}

	pdf.Ln(5)
	pdf.SetTextColor(15, 23, 42)

	// Executive summary KPI row
	pdf.SetFont("Helvetica", "B", 11)
	pdf.CellFormat(182, 7, tr("Executive Summary"), "", 1, "L", false, 0, "")

	kpis := []struct {
		label string
		value string
	}{
		{"Observations", strconv.Itoa(report.Summary.TotalObservations)},
		{"Occupied", strconv.Itoa(report.Summary.OccupiedCount)},
		{"Available", strconv.Itoa(report.Summary.AvailableCount)},
		{"Upcoming", strconv.Itoa(report.Summary.UpcomingCount)},
		{"Maintenance", strconv.Itoa(report.Summary.MaintenanceCount)},
		{"Occupancy Rate", fmt.Sprintf("%.1f%%", report.Summary.OccupancyRate*100)},
	}
	colW := 182.0 / float64(len(kpis))
	pdf.SetFillColor(241, 245, 249)
	pdf.SetDrawColor(203, 213, 225)
	pdf.SetFont("Helvetica", "B", 8.5)
	for _, k := range kpis {
		pdf.CellFormat(colW, 6, tr(k.label), "LTR", 0, "C", true, 0, "")
	}
	pdf.Ln(-1)
	pdf.SetFont("Helvetica", "B", 10.5)
	for _, k := range kpis {
		pdf.CellFormat(colW, 7, tr(k.value), "LBR", 0, "C", false, 0, "")
	}
	pdf.Ln(11)

	if report.Summary.TotalObservations == 0 {
		pdf.SetFillColor(248, 250, 252)
		pdf.SetFont("Helvetica", "I", 10)
		pdf.CellFormat(182, 10, tr("No occupancy observations were recorded for this campus during the selected period."), "1", 1, "C", true, 0, "")
		return pdf.Output(w)
	}

	// Table helper
	renderTable := func(title string, headers []string, widths []float64, rows [][]string) {
		if len(rows) == 0 {
			return
		}
		pdf.SetFont("Helvetica", "B", 11)
		pdf.SetTextColor(15, 23, 42)
		pdf.CellFormat(182, 7, tr(title), "", 1, "L", false, 0, "")

		pdf.SetFillColor(30, 41, 59)
		pdf.SetTextColor(255, 255, 255)
		pdf.SetFont("Helvetica", "B", 8.5)
		for i, h := range headers {
			align := "R"
			if i == 0 || (len(headers) == 7 && i == 1) {
				align = "L"
			}
			pdf.CellFormat(widths[i], 6.5, tr(h), "1", 0, align, true, 0, "")
		}
		pdf.Ln(-1)

		pdf.SetTextColor(15, 23, 42)
		pdf.SetFont("Helvetica", "", 8.5)
		for rIdx, row := range rows {
			fill := rIdx%2 == 1
			if fill {
				pdf.SetFillColor(248, 250, 252)
			}
			for i, cell := range row {
				align := "R"
				if i == 0 || (len(headers) == 7 && i == 1) {
					align = "L"
				}
				pdf.CellFormat(widths[i], 6, tr(cell), "1", 0, align, fill, 0, "")
			}
			pdf.Ln(-1)
		}
		pdf.Ln(5)
	}

	// By Building
	bldgRows := make([][]string, 0, len(report.ByBuilding))
	for _, b := range report.ByBuilding {
		bldgRows = append(bldgRows, []string{
			b.BuildingCode,
			strconv.Itoa(b.TotalObservations),
			strconv.Itoa(b.OccupiedCount),
			strconv.Itoa(b.AvailableCount),
			strconv.Itoa(b.MaintenanceCount),
			fmt.Sprintf("%.1f%%", b.OccupancyRate*100),
		})
	}
	renderTable(
		"Occupancy by Building",
		[]string{"Building", "Total", "Occupied", "Available", "Maintenance", "Occupancy"},
		[]float64{52, 26, 26, 26, 26, 26},
		bldgRows,
	)

	// By Room
	roomRows := make([][]string, 0, len(report.ByRoom))
	for _, rm := range report.ByRoom {
		roomRows = append(roomRows, []string{
			rm.RoomCode,
			rm.BuildingCode,
			strconv.Itoa(rm.TotalObservations),
			strconv.Itoa(rm.OccupiedCount),
			strconv.Itoa(rm.AvailableCount),
			strconv.Itoa(rm.MaintenanceCount),
			fmt.Sprintf("%.1f%%", rm.OccupancyRate*100),
		})
	}
	renderTable(
		"Occupancy by Room",
		[]string{"Room", "Building", "Total", "Occupied", "Available", "Maintenance", "Occupancy"},
		[]float64{38, 34, 22, 22, 22, 22, 22},
		roomRows,
	)

	// By Hour
	hourRows := make([][]string, 0, len(report.ByHour))
	for _, hr := range report.ByHour {
		hourRows = append(hourRows, []string{
			fmt.Sprintf("%02d:00", hr.SlotHour),
			strconv.Itoa(hr.TotalObservations),
			strconv.Itoa(hr.OccupiedCount),
			strconv.Itoa(hr.AvailableCount),
			strconv.Itoa(hr.MaintenanceCount),
			fmt.Sprintf("%.1f%%", hr.OccupancyRate*100),
		})
	}
	renderTable(
		"Occupancy by Hour of Day (Campus Local Time)",
		[]string{"Hour", "Total", "Occupied", "Available", "Maintenance", "Occupancy"},
		[]float64{52, 26, 26, 26, 26, 26},
		hourRows,
	)

	// By Day of Week
	wdRows := make([][]string, 0, len(report.ByDayOfWeek))
	for _, wd := range report.ByDayOfWeek {
		wdRows = append(wdRows, []string{
			wd.DayName,
			strconv.Itoa(wd.TotalObservations),
			strconv.Itoa(wd.OccupiedCount),
			strconv.Itoa(wd.AvailableCount),
			strconv.Itoa(wd.MaintenanceCount),
			fmt.Sprintf("%.1f%%", wd.OccupancyRate*100),
		})
	}
	renderTable(
		"Occupancy by Day of Week",
		[]string{"Day", "Total", "Occupied", "Available", "Maintenance", "Occupancy"},
		[]float64{52, 26, 26, 26, 26, 26},
		wdRows,
	)

	return pdf.Output(w)
}
