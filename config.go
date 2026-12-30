package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is loaded from a YAML file; see ExampleConfig for documentation.
type Config struct {
	Listen          string   `yaml:"listen"`
	OutputDir       string   `yaml:"output_dir"`
	FallbackDir     string   `yaml:"fallback_dir"`
	Filename        string   `yaml:"filename"`
	PatientIDLength int      `yaml:"patient_id_length"`
	VisitIDLength   int      `yaml:"visit_id_length"`
	Language        string   `yaml:"language"`
	Interval        Duration `yaml:"interval"`
	IdleClose       Duration `yaml:"idle_close"`
	SpotImmediate   bool     `yaml:"spot_immediate"`
	SpotInReport    bool     `yaml:"spot_in_report"`
	Include         []string `yaml:"include"`
	SkipWaveforms   bool     `yaml:"skip_waveforms"`
	IncludeAlarms   bool     `yaml:"include_alarms"`
	// WriteWithoutPatient: also write PDFs for messages without a patient ID.
	WriteWithoutPatient bool `yaml:"write_without_patient"`
	// WriteWithoutName: also write PDFs for patients without a name.
	WriteWithoutName bool   `yaml:"write_without_name"`
	RawDir           string `yaml:"raw_dir"`
	RawKeepDays      int    `yaml:"raw_keep_days"`
	WorkDir          string `yaml:"work_dir"`
	WorkKeepDays     int    `yaml:"work_keep_days"`
	LogFile          string `yaml:"log_file"`
	LogMaxMB         int    `yaml:"log_max_mb"`
	LogKeep          int    `yaml:"log_keep"`
	Debug            bool   `yaml:"debug"`
}

const ExampleConfig = `# oru2pdf configuration
# Address the GW1 gateway sends ORU messages to (configure as a channel in
# Config tool -> Network Configuration -> Channel configuration).
listen: "0.0.0.0:3360"

# Folder where PDF files are written. Created if missing.
output_dir: "C:\\oru2pdf\\reports"

# Optional local folder used when output_dir is not reachable (e.g. a network
# share that is down). PDFs land here and are moved to output_dir automatically
# as soon as it is reachable again (checked every minute).
fallback_dir: "C:\\oru2pdf\\fallback"

# File name template. Placeholders:
#   {pid} (patient ID, PID-3) {visit} (visit number, PV1-19)
#   {name} {lastname} {firstname} {bed} {dept} {device}
#   {date} {time} (YYYYMMDD / HHMMSS of PDF creation)
#   {kind} (periodic / aperiodic / alarm) {msgid} (MSH-10 of first message)
# {pid} and {visit} are left empty when the monitor did not send them, e.g.
# "P_V12345678_..." for a patient admitted with a visit number only.
# Characters not allowed in Windows file names are replaced by '_'.
filename: "P{pid}_V{visit}_{name}_{date}_{time}_{kind}.pdf"

# Length of a patient ID and of a visit number in your hospital. When both are
# set (and differ), a number that was scanned into the wrong field on the
# monitor is put where it belongs: a value with the length of a visit number
# in the patient ID field is moved to {visit}, and the other way round.
# 0 = no check, the fields are used as the monitor sends them.
patient_id_length: 0
visit_id_length: 0

# Language of the fixed texts in the PDF: en, fr or nl. Parameter names and
# units come from the monitor and are not translated.
language: en

# How often a PDF is written for periodic (streaming) data.
#   0   -> one PDF per received message
#   15m -> first periodic message of a patient: PDF at once (initial report),
#          then one PDF per patient every 15 minutes with the latest value of
#          every parameter received in that window
interval: 15m

# Close a patient when no data arrived for this long (monitor disconnected,
# connection lost): the final report with the data
# received so far is written at once instead of at the end of the interval.
# New data after that starts again with an initial report. Must be longer than
# the gateway's periodic send interval (60 s by default); with a margin of a
# few intervals one missed message does not split the report. A discharge on
# the monitor (ADT^A03) closes the patient at once, whatever this value.
# 0 = off.
idle_close: 2m

# One PDF per patient instead of one per interval: with work_dir set, every
# periodic report becomes a page of a single PDF that is kept in this folder
# while the patient is on the monitor (current.pdf in the patient's subfolder
# is always up to date). When the patient is closed (idle_close, or another
# patient on the monitor) the PDF is moved to output_dir; {date} and {time} in
# its name are the start of the monitoring. Survives a restart of the service.
# Use a local folder. Empty = off (a separate PDF per interval).
work_dir: "C:\\oru2pdf\\work"

# Delete leftover folders in work_dir older than this many days (0 = never).
# Normally there are none: a closed patient removes its own folder.
work_keep_days: 7

# Spot measurements (NIBP, quick temp, score, ...) and alarms get their own
# PDF immediately regardless of interval, also with work_dir set.
spot_immediate: true

# With work_dir: add spot measurements and alarms as pages to the patient's
# report instead of writing a PDF for each (a monitor measuring NIBP every 10
# minutes otherwise gives 6 files an hour). A measurement taken before the
# first periodic data opens the report; when no periodic data follows, the
# measurements of that patient are delivered together as one PDF after
# idle_close (or after interval when idle_close is 0), or at once on a
# discharge on the monitor.
spot_in_report: false

# Which parameters to include. Match on MDC name (OBX-3.2) or code (OBX-3.1),
# case-insensitive. Empty list = everything.
include: []
#include:
#  - MDC_ECG_HEART_RATE
#  - MDC_PULS_OXIM_SAT_O2
#  - 150021   # NIBP systolic
#  - 150022   # NIBP diastolic
#  - 150023   # NIBP mean
#  - MDC_TEMP

# Skip waveform OBX rows (type NA, e.g. C.O. curves).
skip_waveforms: true

# Also write PDFs for alarm events (ORU^R40).
include_alarms: true

# Messages without a patient ID and visit number (monitor measuring while no patient is
# admitted, e.g. after a discharge). false = no PDF, only a WARN line in the log
# (the raw message is still saved in raw_dir). true = write the PDF; {pid} in
# the file name then becomes "device-<device id>".
write_without_patient: false

# Patients without a name (number typed or scanned on the monitor, but not
# found in the hospital system). true = write the PDF, {name} in the file name
# becomes "unknown". false = no PDF, only a WARN line in the log, so a report
# always carries both a number and a name.
write_without_name: true

# Save every received raw HL7 message as .hl7 here. Recommended: after a
# restart or crash the periodic messages of the last <interval> are read back
# from this folder so the next report is complete. Also useful for debugging.
# Empty = off (no replay after restart).
raw_dir: "C:\\oru2pdf\\raw"

# Delete raw files older than this many days (0 = keep forever).
raw_keep_days: 7

# Log file (console output is always on). Empty = console only.
log_file: "C:\\oru2pdf\\oru2pdf.log"

# Rotate the log file when it exceeds log_max_mb; keep log_keep old files
# (oru2pdf.log.1 ... oru2pdf.log.5).
log_max_mb: 20
log_keep: 5

# Debug: log full raw messages and every parsed observation.
debug: false
`

// Duration accepts "5m", "90s" or a bare 0 in YAML.
type Duration struct{ D time.Duration }

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v := strings.TrimSpace(n.Value)
	if v == "" || v == "0" {
		d.D = 0
		return nil
	}
	parsed, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("duration %q: use e.g. 0, 30s, 5m, 1h", v)
	}
	d.D = parsed
	return nil
}

func (d Duration) String() string { return d.D.String() }

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		Listen:           "0.0.0.0:3360",
		Filename:         "P{pid}_V{visit}_{name}_{date}_{time}_{kind}.pdf",
		Language:         "en",
		IdleClose:        Duration{2 * time.Minute},
		SpotImmediate:    true,
		SkipWaveforms:    true,
		WriteWithoutName: true,
		IncludeAlarms:    true,
		RawKeepDays:      7,
		WorkKeepDays:     7,
		LogMaxMB:         20,
		LogKeep:          5,
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if strings.TrimSpace(cfg.OutputDir) == "" {
		return nil, fmt.Errorf("%s: output_dir is required", path)
	}
	cfg.Language = strings.ToLower(strings.TrimSpace(cfg.Language))
	if _, ok := languages[cfg.Language]; !ok {
		return nil, fmt.Errorf("%s: language %q is not supported (use en, fr or nl)", path, cfg.Language)
	}
	if cfg.Interval.D < 0 || cfg.IdleClose.D < 0 {
		return nil, fmt.Errorf("%s: interval and idle_close must be >= 0", path)
	}
	if cfg.PatientIDLength < 0 || cfg.VisitIDLength < 0 {
		return nil, fmt.Errorf("%s: patient_id_length and visit_id_length must be >= 0", path)
	}
	if cfg.PatientIDLength > 0 && cfg.PatientIDLength == cfg.VisitIDLength {
		return nil, fmt.Errorf("%s: patient_id_length and visit_id_length are equal, so the two cannot be told apart; set both to 0 to switch the check off", path)
	}
	if !strings.HasSuffix(strings.ToLower(cfg.Filename), ".pdf") {
		cfg.Filename += ".pdf"
	}
	if cfg.FallbackDir != "" && filepath.Clean(cfg.FallbackDir) == filepath.Clean(cfg.OutputDir) {
		return nil, fmt.Errorf("%s: fallback_dir must differ from output_dir", path)
	}
	if cfg.WorkDir != "" {
		for _, d := range []string{cfg.OutputDir, cfg.FallbackDir, cfg.RawDir} {
			if d != "" && filepath.Clean(d) == filepath.Clean(cfg.WorkDir) {
				return nil, fmt.Errorf("%s: work_dir must be a folder of its own", path)
			}
		}
	}
	return cfg, nil
}
