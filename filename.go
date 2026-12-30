package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var unsafeChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)
var multiSpace = regexp.MustCompile(`\s+`)

func safe(s string) string {
	s = unsafeChars.ReplaceAllString(s, "_")
	s = multiSpace.ReplaceAllString(strings.TrimSpace(s), " ")
	if s == "" {
		return "unknown"
	}
	return s
}

// BuildFilename expands the template for the first ORU of a batch and returns
// a path inside dir that does not exist yet (suffix -1, -2, ... if needed).
func BuildFilename(dir, template string, o *ORU, kind string, now time.Time) string {
	// {pid} and {visit} stay empty when the message does not have them, so a
	// file name never shows one number in the place of the other.
	pid := o.PatientID
	if !o.HasPatient() && o.DeviceID != "" {
		// Only reached with write_without_patient: make the source visible.
		pid = "device-" + o.DeviceID
	}
	r := strings.NewReplacer(
		"{pid}", unsafeChars.ReplaceAllString(pid, "_"),
		"{visit}", unsafeChars.ReplaceAllString(o.VisitID, "_"),
		"{name}", safe(o.PatientName()),
		"{lastname}", safe(o.LastName),
		"{firstname}", safe(o.FirstName),
		"{bed}", safe(o.Bed),
		"{dept}", safe(o.Dept),
		"{device}", safe(o.DeviceID),
		"{date}", now.Format("20060102"),
		"{time}", now.Format("150405"),
		"{kind}", kind,
		"{msgid}", safe(o.ControlID),
	)
	name := safe(r.Replace(template))
	base := strings.TrimSuffix(name, filepath.Ext(name))
	ext := filepath.Ext(name)
	path := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return path
		}
		path = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
}
