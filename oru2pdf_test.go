package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func load(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParsePeriodic(t *testing.T) {
	m, err := Parse(load(t, "periodic.hl7"))
	if err != nil {
		t.Fatal(err)
	}
	o, err := ExtractORU(m)
	if err != nil {
		t.Fatal(err)
	}
	if o.MsgType != "ORU^R01" || o.Kind != "periodic" || o.Version != "2.5" {
		t.Errorf("type/kind/version = %s/%s/%s", o.MsgType, o.Kind, o.Version)
	}
	if o.PatientID != "M22" || o.LastName != "X33" || o.FirstName != "M55" || o.Sex != "F" {
		t.Errorf("patient = %+v", o)
	}
	if o.Bed != "4" || o.DeviceID != "5BD6-B54D-6900-538F73071C52" || o.DeviceIP != "192.168.52.242" {
		t.Errorf("location = bed %q dev %q ip %q", o.Bed, o.DeviceID, o.DeviceIP)
	}
	if len(o.Obs) != 11 {
		t.Fatalf("obs = %d", len(o.Obs))
	}
	hr := o.Obs[3]
	if hr.Code != "149514" || hr.Name != "MDC_PULS_RATE" || hr.Value != "60" || hr.Unit != "MDC_DIM_BEAT_PER_MIN" || hr.Range != "50-120" || hr.Status != "P" || hr.Time != "20211111154916" {
		t.Errorf("obx4 = %+v", hr)
	}
	if o.Obs[4].Value != "EHC_SOURCE_PULS_OXIM_SAT_O2" {
		t.Errorf("CWE value = %q", o.Obs[4].Value)
	}
}

func TestParseKinds(t *testing.T) {
	for name, want := range map[string]string{"nibp.hl7": "aperiodic", "alarm.hl7": "alarm"} {
		m, err := Parse(load(t, name))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := ExtractORU(m)
		if o.Kind != want {
			t.Errorf("%s kind = %s, want %s", name, o.Kind, want)
		}
	}
}

func TestParseTextFileLineEndings(t *testing.T) {
	raw := bytes.ReplaceAll(load(t, "nibp.hl7"), []byte("\r"), []byte("\r\n"))
	m, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.All("OBX")) != 7 {
		t.Errorf("OBX count = %d", len(m.All("OBX")))
	}
}

func TestMLLPRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	WriteMLLP(&buf, []byte("MSH|^~\\&|a\rPID|1\r"))
	WriteMLLP(&buf, []byte("MSH|^~\\&|b\r"))
	r := bufio.NewReader(&buf)
	a, err := ReadMLLP(r)
	if err != nil || string(a) != "MSH|^~\\&|a\rPID|1\r" {
		t.Fatalf("first = %q %v", a, err)
	}
	b, err := ReadMLLP(r)
	if err != nil || string(b) != "MSH|^~\\&|b\r" {
		t.Fatalf("second = %q %v", b, err)
	}
}

func TestACK(t *testing.T) {
	m, _ := Parse(load(t, "periodic.hl7"))
	ack := string(BuildACK(m, "AA", ""))
	if !strings.Contains(ack, "|ACK^R01^ACK|") || !strings.HasSuffix(ack, "MSA|AA|Gateway-RTD-5BD6-B54D-6900-538F73071C52-20211111154917.1447\r") {
		t.Errorf("ack = %q", ack)
	}
	am, _ := Parse([]byte(ack))
	if am.Segment("MSH").Field(5) != "EDAN" || am.Segment("MSH").Field(12) != "2.5" {
		t.Errorf("ack receiving app / version wrong: %q", ack)
	}
}

func TestFilename(t *testing.T) {
	dir := t.TempDir()
	o := &ORU{PatientID: "M/22:x", LastName: "Van*Den", FirstName: "Berg", Bed: "4", ControlID: "c1"}
	now := time.Date(2026, 10, 29, 13, 5, 9, 0, time.UTC)
	p := BuildFilename(dir, "{pid}_{name}_{date}_{time}_{kind}.pdf", o, "periodic", now)
	if filepath.Base(p) != "M_22_x_Van_Den Berg_20261029_130509_periodic.pdf" {
		t.Errorf("got %s", filepath.Base(p))
	}
	os.WriteFile(p, nil, 0o644)
	p2 := BuildFilename(dir, "{pid}_{name}_{date}_{time}_{kind}.pdf", o, "periodic", now)
	if filepath.Base(p2) != "M_22_x_Van_Den Berg_20261029_130509_periodic-1.pdf" {
		t.Errorf("collision got %s", filepath.Base(p2))
	}
}

func TestIncludeFilter(t *testing.T) {
	cfg := &Config{Include: []string{"mdc_puls_rate", "150021"}, SkipWaveforms: true}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	m, _ := Parse(load(t, "periodic.hl7"))
	o, _ := ExtractORU(m)
	o.Obs = append(o.Obs, Observation{Type: "NA", Name: "MDC_PULS_RATE", Value: "1^2^3"})
	s.filter(o)
	if len(o.Obs) != 2 || o.Obs[0].Name != "MDC_PULS_RATE" || o.Obs[1].Code != "150021" {
		t.Errorf("filtered obs = %+v", o.Obs)
	}
}

// End to end: server receives one spot message (immediate PDF) and two
// periodic messages (buffered, flushed on FlushAll).
func TestEndToEnd(t *testing.T) {
	out := t.TempDir()
	cfg := &Config{
		Listen: "127.0.0.1:0", OutputDir: out, Filename: "{pid}_{name}_{kind}_{time}.pdf",
		Interval: Duration{time.Hour}, SpotImmediate: true, SkipWaveforms: true, IncludeAlarms: true,
	}
	log, _ := NewLogger("", 0, 0, true)
	store := NewStore(cfg, log)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go (&Server{cfg: cfg, log: log, store: store}).Run(ln, stop)

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	for _, f := range []string{"nibp.hl7", "periodic.hl7", "periodic.hl7", "alarm.hl7"} {
		if err := WriteMLLP(conn, load(t, f)); err != nil {
			t.Fatal(err)
		}
		ack, err := ReadMLLP(r)
		if err != nil || !strings.Contains(string(ack), "MSA|AA|") {
			t.Fatalf("%s: ack %q err %v", f, ack, err)
		}
	}
	// Bad message gets AE and does not kill the connection.
	WriteMLLP(conn, []byte("GARBAGE"))
	ack, err := ReadMLLP(r)
	if err != nil || !strings.Contains(string(ack), "MSA|AE|") {
		t.Fatalf("garbage: ack %q err %v", ack, err)
	}

	time.Sleep(200 * time.Millisecond)
	store.FlushAll()
	files, _ := filepath.Glob(filepath.Join(out, "*.pdf"))
	if len(files) != 4 {
		t.Fatalf("expected 4 PDFs (spot, alarm, initial periodic, periodic flush), got %v", files)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if !bytes.HasPrefix(b, []byte("%PDF")) {
			t.Errorf("%s is not a PDF", f)
		}
	}
}

// Two periodic messages for one patient merge into one snapshot: the second
// value of a repeated parameter wins, new parameters are added.
func TestSnapshotMerge(t *testing.T) {
	cfg := &Config{Interval: Duration{time.Hour}, SpotImmediate: true, SkipWaveforms: true, OutputDir: t.TempDir(), Filename: "{kind}.pdf"}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	m, _ := Parse(load(t, "periodic.hl7"))
	a, _ := ExtractORU(m)
	a.Obs = []Observation{{Type: "NM", Code: "147842", Name: "MDC_ECG_HEART_RATE", Value: "60", Time: "20260101100000"}}
	m2, _ := Parse(load(t, "periodic.hl7"))
	b, _ := ExtractORU(m2)
	b.OBRTime = "20260101100500"
	b.Obs = []Observation{
		{Type: "NM", Code: "147842", Name: "MDC_ECG_HEART_RATE", Value: "72", Time: "20260101100500"},
		{Type: "NM", Code: "150456", Name: "MDC_PULS_OXIM_SAT_O2", Value: "98", Time: "20260101100500"},
	}
	s.Handle(a)
	s.Handle(b)
	s.mu.Lock()
	if len(s.snaps) != 1 {
		t.Fatalf("snaps = %d, want 1", len(s.snaps))
	}
	var sn *snapshot
	for _, v := range s.snaps {
		sn = v
	}
	s.mu.Unlock()
	// First message produced the initial report; window now holds only b.
	o := sn.toORU()
	if sn.count != 1 || len(o.Obs) != 2 || o.Obs[0].Value != "72" || o.Obs[1].Code != "150456" {
		t.Errorf("snapshot count=%d obs=%+v", sn.count, o.Obs)
	}
	if got := sn.subtitle(); got != "Current values from 2026-01-01 10:05:00 to 2026-01-01 10:05:00" {
		t.Errorf("subtitle = %q", got)
	}
	if _, err := os.Stat(filepath.Join(cfg.OutputDir, "periodic.pdf")); err != nil {
		t.Errorf("initial report not written: %v", err)
	}
	// Not due yet: nothing written. Due with new data: report. Due again
	// without new data: patient closed.
	s.FlushDue(time.Now())
	if _, err := os.Stat(filepath.Join(cfg.OutputDir, "periodic-1.pdf")); err == nil {
		t.Errorf("report written before window ended")
	}
	s.FlushDue(time.Now().Add(2 * time.Hour))
	if _, err := os.Stat(filepath.Join(cfg.OutputDir, "periodic-1.pdf")); err != nil {
		t.Errorf("due report not written: %v", err)
	}
	s.FlushDue(time.Now().Add(4 * time.Hour))
	s.mu.Lock()
	left := len(s.snaps)
	s.mu.Unlock()
	if left != 0 {
		t.Errorf("patient without new data not closed, snaps=%d", left)
	}
}

// Log rotation: small max size, two generations kept.
func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.log")
	l, err := NewLogger(p, 0, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	l.maxBytes = 300
	for i := 0; i < 30; i++ {
		l.Info("line %02d some padding text to fill the file", i)
	}
	for _, f := range []string{"x.log", "x.log.1", "x.log.2"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s missing", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "x.log.3")); err == nil {
		t.Errorf("x.log.3 should not exist (keep=2)")
	}
}

// Replay: a periodic message saved in raw_dir within the interval is merged
// into the snapshot without writing an initial report.
func TestReplayRaw(t *testing.T) {
	raw := t.TempDir()
	out := t.TempDir()
	os.WriteFile(filepath.Join(raw, "recent.hl7"), load(t, "periodic.hl7"), 0o644)
	os.WriteFile(filepath.Join(raw, "spot.hl7"), load(t, "nibp.hl7"), 0o644)
	old := filepath.Join(raw, "old.hl7")
	os.WriteFile(old, load(t, "periodic.hl7"), 0o644)
	os.Chtimes(old, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	cfg := &Config{Interval: Duration{time.Hour}, RawDir: raw, OutputDir: out, Filename: "{kind}.pdf", SkipWaveforms: true}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	s.ReplayRaw(time.Now())
	s.mu.Lock()
	n := len(s.snaps)
	var sn *snapshot
	for _, v := range s.snaps {
		sn = v
	}
	s.mu.Unlock()
	if n != 1 || sn.count != 1 || !sn.dirty {
		t.Fatalf("snaps=%d count=%v", n, sn)
	}
	if files, _ := filepath.Glob(filepath.Join(out, "*.pdf")); len(files) != 0 {
		t.Errorf("replay must not write PDFs, got %v", files)
	}
	s.FlushDue(time.Now().Add(2 * time.Hour))
	if _, err := os.Stat(filepath.Join(out, "periodic.pdf")); err != nil {
		t.Errorf("report after replay not written: %v", err)
	}
}

// Fallback: output_dir unusable (a file, not a directory) -> PDF goes to
// fallback_dir; once output_dir is fixed, Recover moves it.
func TestFallbackAndRecover(t *testing.T) {
	base := t.TempDir()
	out := filepath.Join(base, "out")
	os.WriteFile(out, []byte("blocker"), 0o644) // MkdirAll fails on a file
	fb := filepath.Join(base, "fb")
	cfg := &Config{OutputDir: out, FallbackDir: fb, Filename: "{kind}.pdf", SpotImmediate: true, SkipWaveforms: true}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	m, _ := Parse(load(t, "nibp.hl7"))
	o, _ := ExtractORU(m)
	s.Handle(o)
	if _, err := os.Stat(filepath.Join(fb, "aperiodic.pdf")); err != nil {
		t.Fatalf("PDF not in fallback: %v", err)
	}
	if s.Recover() != 0 {
		t.Errorf("recover should fail while output_dir is blocked")
	}
	os.Remove(out)
	if s.Recover() != 1 {
		t.Errorf("recover should move 1 file")
	}
	if _, err := os.Stat(filepath.Join(out, "aperiodic.pdf")); err != nil {
		t.Errorf("PDF not moved to output_dir: %v", err)
	}
	if files, _ := filepath.Glob(filepath.Join(fb, "*.pdf")); len(files) != 0 {
		t.Errorf("fallback not emptied: %v", files)
	}
}

// A monitor that starts reporting without a patient (discharge) triggers the
// previous patient's final report at once; the patient-less data gets no PDF.
func TestFinalReportOnPatientChange(t *testing.T) {
	cfg := &Config{Interval: Duration{time.Hour}, SpotImmediate: true, SkipWaveforms: true, OutputDir: t.TempDir(), Filename: "{pid}_{kind}.pdf"}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	msg := func(pid, hr string) *ORU {
		m, _ := Parse(load(t, "periodic.hl7"))
		o, _ := ExtractORU(m)
		o.PatientID, o.DeviceID = pid, "D1"
		o.Obs = []Observation{{Type: "NM", Code: "147842", Name: "MDC_ECG_HEART_RATE", Value: hr}}
		return o
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(cfg.OutputDir, name))
		return err == nil
	}
	s.Handle(msg("P1", "60")) // initial report
	s.Handle(msg("P1", "70")) // buffered
	if exists("P1_periodic-1.pdf") {
		t.Fatal("report written before patient change")
	}
	s.Handle(msg("", "80")) // discharge: same device, no patient
	if !exists("P1_periodic.pdf") || !exists("P1_periodic-1.pdf") {
		t.Errorf("initial or final report missing")
	}
	files, _ := os.ReadDir(cfg.OutputDir)
	if len(files) != 2 {
		t.Errorf("files = %d, want 2 (no PDF without patient)", len(files))
	}
	s.mu.Lock()
	left := len(s.snaps)
	s.mu.Unlock()
	if left != 0 {
		t.Errorf("snaps = %d, want 0", left)
	}
	// Next patient on the same device starts with an initial report.
	s.Handle(msg("P2", "65"))
	if !exists("P2_periodic.pdf") {
		t.Errorf("initial report of next patient missing")
	}
}

// write_without_patient: off = no PDF, on = PDF named after the device.
func TestWriteWithoutPatient(t *testing.T) {
	for _, on := range []bool{false, true} {
		cfg := &Config{SpotImmediate: true, SkipWaveforms: true, OutputDir: t.TempDir(), Filename: "{pid}_{kind}.pdf", WriteWithoutPatient: on}
		log, _ := NewLogger("", 0, 0, false)
		s := NewStore(cfg, log)
		m, _ := Parse(load(t, "nibp.hl7"))
		o, _ := ExtractORU(m)
		o.PatientID, o.DeviceID = "", "D1"
		s.Handle(o)
		_, err := os.Stat(filepath.Join(cfg.OutputDir, "device-D1_"+o.Kind+".pdf"))
		if on != (err == nil) {
			t.Errorf("write_without_patient=%v: file present=%v", on, err == nil)
		}
	}
}

// idle_close: a patient without new data for that long gets the final report
// at once and is closed; before that nothing extra is written.
func TestIdleClose(t *testing.T) {
	cfg := &Config{Interval: Duration{time.Hour}, IdleClose: Duration{2 * time.Minute}, SkipWaveforms: true, OutputDir: t.TempDir(), Filename: "{kind}.pdf"}
	log, _ := NewLogger("", 0, 0, false)
	s := NewStore(cfg, log)
	for i := 0; i < 2; i++ { // initial report + one buffered message
		m, _ := Parse(load(t, "periodic.hl7"))
		o, _ := ExtractORU(m)
		s.Handle(o)
	}
	final := filepath.Join(cfg.OutputDir, "periodic-1.pdf")
	s.FlushDue(time.Now().Add(time.Minute))
	if _, err := os.Stat(final); err == nil {
		t.Fatal("final report written before idle_close elapsed")
	}
	s.FlushDue(time.Now().Add(3 * time.Minute))
	if _, err := os.Stat(final); err != nil {
		t.Errorf("final report not written after idle_close: %v", err)
	}
	s.mu.Lock()
	left := len(s.snaps)
	s.mu.Unlock()
	if left != 0 {
		t.Errorf("idle patient not closed, snaps=%d", left)
	}
}

// Messages that were already in a PDF before a restart are not replayed, and
// the report state survives the restart via reported.json in raw_dir.
func TestReplaySkipsReported(t *testing.T) {
	raw := t.TempDir()
	cfg := &Config{Interval: Duration{time.Hour}, RawDir: raw, OutputDir: t.TempDir(), Filename: "{kind}.pdf", SkipWaveforms: true}
	log, _ := NewLogger("", 0, 0, false)
	os.WriteFile(filepath.Join(raw, "a.hl7"), load(t, "periodic.hl7"), 0o644)

	// First run: the message is received and reported (initial report).
	s1 := NewStore(cfg, log)
	m, _ := Parse(load(t, "periodic.hl7"))
	o, _ := ExtractORU(m)
	s1.Handle(o)
	if _, err := os.Stat(filepath.Join(raw, reportedFile)); err != nil {
		t.Fatalf("report state not persisted: %v", err)
	}

	// Restart: nothing to replay.
	s2 := NewStore(cfg, log)
	s2.ReplayRaw(time.Now())
	if n := len(s2.snaps); n != 0 {
		t.Errorf("reported message replayed, snaps=%d", n)
	}

	// A message received after the last report is replayed.
	later := filepath.Join(raw, "b.hl7")
	os.WriteFile(later, load(t, "periodic.hl7"), 0o644)
	os.Chtimes(later, time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	s3 := NewStore(cfg, log)
	s3.ReplayRaw(time.Now().Add(2 * time.Minute))
	if n := len(s3.snaps); n != 1 {
		t.Errorf("unreported message not replayed, snaps=%d", n)
	}
}

// Every language must define every label, or a PDF would show an empty cell.
func TestLanguagesComplete(t *testing.T) {
	for lang, tx := range languages {
		v := reflect.ValueOf(tx)
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).String() == "" {
				t.Errorf("language %s: %s is empty", lang, v.Type().Field(i).Name)
			}
		}
	}
}

func TestPatientIDFromVisitNumber(t *testing.T) {
	raw := "MSH|^~\\&|EDAN|Gateway|||20261130134500||ORU^R01^ORU_R01|c1|P|2.5\r" +
		"PID|||||Doe^John||19700101|M\r" +
		"PV1|||UR1^^^dev1&10.0.0.1|||||||||||||||0|V123\r" +
		"OBR|||||||20261130134500\r"
	m, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	o, err := ExtractORU(m)
	if err != nil {
		t.Fatal(err)
	}
	if o.PatientID != "V123" {
		t.Fatalf("PatientID = %q, want V123 (from PV1-19)", o.PatientID)
	}
	// PID-3 wins when present.
	m, _ = Parse([]byte(strings.Replace(raw, "PID|||||", "PID|||P9||", 1)))
	if o, _ = ExtractORU(m); o.PatientID != "P9" {
		t.Fatalf("PatientID = %q, want P9 (from PID-3)", o.PatientID)
	}
}
