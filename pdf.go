package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
)

// pdfPage is one report: a spot message or a periodic snapshot. Subtitle, when
// set, is printed under the header; T is when the report was made.
type pdfPage struct {
	O        *ORU
	Subtitle string
	T        time.Time
}

// WritePDF renders one ORU to path.
func WritePDF(path string, first *ORU, subtitle string, now time.Time) error {
	return WritePDFPages(path, []pdfPage{{O: first, Subtitle: subtitle, T: now}})
}

// WritePDFPages renders every report on a page of its own, in order.
func WritePDFPages(path string, pages []pdfPage) error {
	pdf := fpdf.New("P", "mm", "A4", "")
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	pdf.SetMargins(12, 12, 12)
	pdf.SetAutoPageBreak(true, 15)
	pdf.SetFooterFunc(func() {
		pdf.SetY(-10)
		pdf.SetFont("Helvetica", "", 8)
		pdf.CellFormat(0, 5, fmt.Sprintf("Page %d", pdf.PageNo()), "", 0, "C", false, 0, "")
	})
	for _, pg := range pages {
		pdfReport(pdf, tr, pg.O, pg.Subtitle, pg.T)
	}
	return pdf.OutputFileAndClose(path)
}

func pdfReport(pdf *fpdf.Fpdf, tr func(string) string, first *ORU, subtitle string, now time.Time) {
	pdf.AddPage()

	pdf.SetFont("Helvetica", "B", 15)
	pdf.CellFormat(0, 8, tr(T.Title), "", 1, "L", false, 0, "")
	pdf.SetFont("Helvetica", "", 9)
	pdf.CellFormat(0, 5, tr(fmt.Sprintf(T.Generated,
		now.Format("2006-01-02 15:04:05"), first.SendingApp, first.SendingFac)), "", 1, "L", false, 0, "")
	if subtitle != "" {
		pdf.CellFormat(0, 5, tr(subtitle), "", 1, "L", false, 0, "")
	}
	pdf.Ln(3)

	kv := func(k, v string) {
		pdf.SetFont("Helvetica", "B", 10)
		pdf.CellFormat(35, 6, tr(k), "", 0, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 10)
		pdf.CellFormat(0, 6, tr(v), "", 1, "L", false, 0, "")
	}
	kv(T.PatientID, first.PatientID)
	kv(T.VisitID, first.VisitID)
	kv(T.Name, first.PatientName())
	kv(T.DOB, fmtTS(first.DOB))
	kv(T.Sex, first.Sex)
	kv(T.DeptBed, strings.TrimSpace(first.Dept+" / "+first.Bed))
	kv(T.Device, strings.TrimSpace(first.DeviceID+" "+first.DeviceIP))
	pdf.Ln(3)

	cols := []struct {
		name string
		w    float64
	}{
		{T.Time, 34}, {T.Parameter, 60}, {T.Value, 28}, {T.Unit, 26}, {T.Range, 20}, {T.Flag, 12}, {"St", 6},
	}
	header := func() {
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetFillColor(230, 230, 230)
		for _, c := range cols {
			pdf.CellFormat(c.w, 6, tr(c.name), "1", 0, "L", true, 0, "")
		}
		pdf.Ln(6)
		pdf.SetFont("Helvetica", "", 8)
	}

	{
		o := first
		pdf.SetFont("Helvetica", "B", 10)
		title := fmt.Sprintf("%s  %s  %s", T.kind(o.Kind), fmtTS(o.OBRTime), o.OBRName)
		pdf.CellFormat(0, 7, tr(title), "", 1, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 8)
		pdf.CellFormat(0, 4, tr(fmt.Sprintf(T.Message, o.MsgType, o.ControlID, fmtTS(o.MsgTime))), "", 1, "L", false, 0, "")
		header()
		for _, ob := range o.Obs {
			val := ob.Value
			if ob.Type == "NA" {
				n := strings.Count(val, "^") + 1
				val = fmt.Sprintf(T.Waveform, n)
			}
			t := ob.Time
			if t == "" {
				t = o.OBRTime
			}
			cells := []string{fmtTS(t), displayName(ob), val, displayUnit(ob.Unit), ob.Range, ob.Flag, ob.Status}
			for i, c := range cols {
				pdf.CellFormat(c.w, 5.5, tr(clip(pdf, cells[i], c.w-2)), "1", 0, "L", false, 0, "")
			}
			pdf.Ln(5.5)
		}
		pdf.Ln(4)
	}
}

// displayName turns MDC_PRESS_BLD_NONINV_SYS into "PRESS BLD NONINV SYS (150021)".
func displayName(ob Observation) string {
	n := ob.Name
	for _, p := range []string{"MDC_", "EHC_"} {
		n = strings.TrimPrefix(n, p)
	}
	n = strings.ReplaceAll(n, "_", " ")
	if n == "" {
		n = ob.Code
	} else if ob.Code != "" {
		n += " (" + ob.Code + ")"
	}
	return n
}

// fmtTS turns YYYYMMDDHHMMSS into YYYY-MM-DD HH:MM:SS; other input is returned as-is.
func fmtTS(s string) string {
	if len(s) >= 14 {
		return s[0:4] + "-" + s[4:6] + "-" + s[6:8] + " " + s[8:10] + ":" + s[10:12] + ":" + s[12:14]
	}
	if len(s) == 8 {
		return s[0:4] + "-" + s[4:6] + "-" + s[6:8]
	}
	return s
}

// displayUnit turns MDC_DIM_BEAT_PER_MIN into "BEAT_PER_MIN".
func displayUnit(u string) string {
	return strings.TrimPrefix(u, "MDC_DIM_")
}

// clip truncates text with "..." so it fits width w (mm) in the current font.
func clip(pdf *fpdf.Fpdf, s string, w float64) string {
	if pdf.GetStringWidth(s) <= w {
		return s
	}
	for len(s) > 0 && pdf.GetStringWidth(s+"...") > w {
		s = s[:len(s)-1]
	}
	return s + "..."
}
