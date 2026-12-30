package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// snapshot holds the latest value of every parameter seen for one patient
// since the last flush.
type snapshot struct {
	last   *ORU                   // metadata of the most recent message
	params map[string]Observation // key: code + sub-id
	count  int                    // messages merged since the last PDF
	first  string                 // OBR-7 of the first message since the last PDF
	due    time.Time              // when the next PDF is written
	dirty  bool                   // new data arrived since the last PDF
	lastRx time.Time              // when the most recent message was received
}

// Store keeps a per-patient snapshot of periodic data and writes PDFs.
type Store struct {
	cfg      *Config
	log      *Logger
	include  map[string]bool
	mu       sync.Mutex
	snaps    map[string]*snapshot
	devPat   map[string]string    // device ID -> patient key of its last periodic message
	reported map[string]time.Time // patient key -> time of its last report, persisted in raw_dir
	writeMu  sync.Mutex           // serialises filename choice + PDF write + recovery moves + sessions
	sessions map[string]*session  // patient key -> open multi-page PDF (work_dir), guarded by writeMu
	started  time.Time
}

func NewStore(cfg *Config, log *Logger) *Store {
	s := &Store{cfg: cfg, log: log, snaps: map[string]*snapshot{}, devPat: map[string]string{}, reported: map[string]time.Time{}, include: map[string]bool{}, sessions: map[string]*session{}, started: time.Now()}
	for _, k := range cfg.Include {
		s.include[strings.ToUpper(strings.TrimSpace(k))] = true
	}
	return s
}

// filter applies include list and waveform setting; returns number dropped.
func (s *Store) filter(o *ORU) int {
	kept := o.Obs[:0]
	dropped := 0
	for _, ob := range o.Obs {
		if s.cfg.SkipWaveforms && ob.Type == "NA" {
			dropped++
			continue
		}
		if len(s.include) > 0 && !s.include[strings.ToUpper(ob.Name)] && !s.include[strings.ToUpper(ob.Code)] {
			dropped++
			continue
		}
		kept = append(kept, ob)
	}
	o.Obs = kept
	return dropped
}

func patientKey(o *ORU) string {
	switch {
	case o.PatientID != "":
		return "pid:" + o.PatientID
	case o.VisitID != "":
		return "visit:" + o.VisitID
	case o.Bed != "":
		return "bed:" + o.Dept + "/" + o.Bed
	case o.DeviceID != "":
		return "dev:" + o.DeviceID
	}
	return "unknown"
}

// Handle writes spot data immediately and merges periodic data into the
// patient's snapshot, which is written on the next flush.
func (s *Store) Handle(o *ORU) {
	dropped := s.filter(o)
	if dropped > 0 {
		s.log.Debug("filtered %d observation(s) from %s", dropped, o.ControlID)
	}
	key := patientKey(o)
	if o.Kind == "periodic" {
		s.closePrevious(o.DeviceID, key)
	}
	if len(o.Obs) == 0 {
		s.log.Warn("message %s has no observations left after filtering, no PDF", o.ControlID)
		return
	}
	if !o.HasPatient() && !s.cfg.WriteWithoutPatient {
		s.log.Warn("message %s (%s, device %s) has no patient ID or visit number, no PDF (write_without_patient is false)", o.ControlID, o.Kind, o.DeviceID)
		return
	}
	if o.PatientName() == "" && !s.cfg.WriteWithoutName {
		s.log.Warn("message %s (%s, %s) has no patient name, no PDF (write_without_name is false)", o.ControlID, o.Kind, key)
		return
	}
	immediate := s.cfg.Interval.D == 0 || (s.cfg.SpotImmediate && o.Kind != "periodic")
	if immediate && o.Kind != "periodic" && s.cfg.SpotInReport && s.addToSession(key, o) {
		return
	}
	if immediate {
		s.write(o, "")
		return
	}
	now := time.Now()
	s.mu.Lock()
	sn := s.snaps[key]
	isNew := sn == nil
	if isNew {
		sn = &snapshot{params: map[string]Observation{}, due: now.Add(s.cfg.Interval.D)}
		s.snaps[key] = sn
	}
	sn.merge(o)
	if isNew {
		// First periodic data of a patient: write a report right away so a
		// short monitoring session still produces one.
		first := sn.toORU()
		sn.reset()
		s.markReported(key, now)
		s.mu.Unlock()
		s.log.Info("first periodic data for %s, writing initial report; next report in %s", key, s.cfg.Interval)
		s.report(key, first, T.Initial)
		return
	}
	n, p := sn.count, len(sn.params)
	wait := time.Until(sn.due).Round(time.Second)
	s.mu.Unlock()
	s.log.Info("merged %s for %s (%d message(s), %d parameter(s) current, next report in %s)", o.Kind, key, n, p, wait)
}

// switchDevice records that device now reports for key and returns the
// snapshot of the patient it reported for before, removed from the store, when
// that changed (discharge or new admission). Caller must hold s.mu.
func (s *Store) switchDevice(device, key string) (prevKey string, prev *snapshot) {
	if device == "" {
		return "", nil
	}
	prevKey, seen := s.devPat[device]
	s.devPat[device] = key
	if !seen || prevKey == key {
		return "", nil
	}
	// Only close the previous patient if this device was its latest source;
	// the patient may have been moved to another monitor.
	if sn := s.snaps[prevKey]; sn != nil && sn.last.DeviceID == device {
		delete(s.snaps, prevKey)
		return prevKey, sn
	}
	return prevKey, nil
}

// closePrevious writes the final report of the patient that was on this
// device as soon as the device reports a different patient or none, instead
// of waiting for the end of the running window.
func (s *Store) closePrevious(device, key string) {
	s.mu.Lock()
	prevKey, sn := s.switchDevice(device, key)
	_, moved := s.snaps[prevKey] // still reporting through another monitor
	s.mu.Unlock()
	if prevKey == "" {
		return
	}
	if !moved {
		defer s.closeSession(prevKey)
	}
	if sn == nil || !sn.dirty {
		s.log.Info("device %s changed from %s to %s, no unreported data", device, prevKey, key)
		return
	}
	s.log.Info("device %s changed from %s to %s, writing final report: %d message(s), %d parameter(s)", device, prevKey, key, sn.count, len(sn.params))
	s.mu.Lock()
	s.markReported(prevKey, time.Now())
	s.mu.Unlock()
	s.report(prevKey, sn.toORU(), T.Final+" - "+sn.subtitle())
}

// Discharge closes the patient of an ADT^A03 (discharge on the monitor) at
// once: unreported data goes into a final report and the patient's PDF is
// delivered, without waiting for idle_close.
func (s *Store) Discharge(o *ORU) {
	if !o.HasPatient() {
		return
	}
	key := patientKey(o)
	s.mu.Lock()
	sn := s.snaps[key]
	if sn != nil && sn.last.DeviceID != o.DeviceID {
		s.mu.Unlock()
		return // the patient is reporting through another monitor
	}
	delete(s.snaps, key)
	if s.devPat[o.DeviceID] == key {
		delete(s.devPat, o.DeviceID)
	}
	final := sn != nil && sn.dirty
	if final {
		s.markReported(key, time.Now())
	}
	s.mu.Unlock()
	s.writeMu.Lock()
	_, open := s.sessions[key]
	s.writeMu.Unlock()
	if sn == nil && !open {
		return
	}
	s.log.Info("%s discharged on device %s, closing patient", key, o.DeviceID)
	if final {
		s.report(key, sn.toORU(), T.Final+" - "+sn.subtitle())
	}
	s.closeSession(key)
}

func (sn *snapshot) merge(o *ORU) {
	for _, ob := range o.Obs {
		sn.params[ob.Code+"|"+ob.SubID] = ob
	}
	if sn.first == "" {
		sn.first = o.OBRTime
	}
	sn.last = o
	sn.count++
	sn.dirty = true
	sn.lastRx = time.Now()
}

// reportedFile is kept in raw_dir next to the raw messages.
const reportedFile = "reported.json"

// markReported remembers that key's data up to t is in a PDF and persists
// that in raw_dir, so a restart does not replay and report it again.
// Caller must hold s.mu.
func (s *Store) markReported(key string, t time.Time) {
	s.reported[key] = t
	if s.cfg.RawDir == "" {
		return
	}
	// Replay only looks back one interval; older entries are useless.
	keep := t.Add(-2 * s.cfg.Interval.D)
	for k, v := range s.reported {
		if v.Before(keep) {
			delete(s.reported, k)
		}
	}
	data, _ := json.Marshal(s.reported)
	tmp := filepath.Join(s.cfg.RawDir, reportedFile+".tmp")
	err := os.WriteFile(tmp, data, 0o644)
	if err == nil {
		err = os.Rename(tmp, filepath.Join(s.cfg.RawDir, reportedFile))
	}
	if err != nil {
		s.log.Warn("save %s: %v (a restart may repeat one report)", reportedFile, err)
	}
}

// reset starts a new reporting window; current parameter values are kept.
func (sn *snapshot) reset() {
	sn.count = 0
	sn.first = ""
	sn.dirty = false
}

// FlushDue writes a PDF for every patient whose window ended and who received
// new data in it. Patients without new data are forgotten, so a reconnect
// starts again with an initial report.
func (s *Store) FlushDue(now time.Time) {
	s.mu.Lock()
	var out []*ORU
	var subs, keys, closed []string
	idle := s.cfg.IdleClose.D
	for key, sn := range s.snaps {
		if idle > 0 && now.Sub(sn.lastRx) >= idle {
			// No data for idle_close: the patient left the monitor
			// (discharge, cable off, connection lost).
			if sn.dirty {
				s.log.Info("no data for %s for %s, writing final report: %d message(s), %d parameter(s)", key, idle, sn.count, len(sn.params))
				out = append(out, sn.toORU())
				subs = append(subs, T.Final+" - "+sn.subtitle())
				keys = append(keys, key)
				s.markReported(key, now)
			} else {
				s.log.Info("no data for %s for %s, closing patient", key, idle)
			}
			delete(s.snaps, key)
			closed = append(closed, key)
			continue
		}
		if now.Before(sn.due) {
			continue
		}
		if !sn.dirty && idle > 0 {
			// Nothing to report; idle_close decides when the patient is closed.
			sn.due = now.Add(s.cfg.Interval.D)
			continue
		}
		if !sn.dirty {
			s.log.Info("no new data for %s in the last %s, closing patient", key, s.cfg.Interval)
			delete(s.snaps, key)
			closed = append(closed, key)
			continue
		}
		s.log.Info("report due for %s: %d message(s), %d parameter(s)", key, sn.count, len(sn.params))
		out = append(out, sn.toORU())
		subs = append(subs, sn.subtitle())
		keys = append(keys, key)
		sn.reset()
		sn.due = now.Add(s.cfg.Interval.D)
		s.markReported(key, now)
	}
	s.mu.Unlock()
	for i := range out {
		s.report(keys[i], out[i], subs[i])
	}
	for _, key := range closed {
		s.closeSession(key)
	}
	s.closeIdleSessions(now)
}

// FlushAll writes a PDF for every patient with unreported data (shutdown).
// With work_dir the sessions stay open on disk and resume at the next start.
func (s *Store) FlushAll() {
	s.mu.Lock()
	pending := s.snaps
	s.snaps = map[string]*snapshot{}
	s.mu.Unlock()
	n := 0
	for key, sn := range pending {
		if !sn.dirty {
			continue
		}
		n++
		s.log.Info("flush %s: %d message(s), %d parameter(s)", key, sn.count, len(sn.params))
		s.mu.Lock()
		s.markReported(key, time.Now())
		s.mu.Unlock()
		s.report(key, sn.toORU(), sn.subtitle())
	}
	if n == 0 {
		s.log.Debug("flush: nothing buffered")
	}
}

// toORU turns the snapshot into one ORU holding the latest observation per
// parameter, sorted by name.
func (sn *snapshot) toORU() *ORU {
	o := *sn.last
	o.Obs = make([]Observation, 0, len(sn.params))
	for _, ob := range sn.params {
		o.Obs = append(o.Obs, ob)
	}
	sort.Slice(o.Obs, func(i, j int) bool {
		if o.Obs[i].Name != o.Obs[j].Name {
			return o.Obs[i].Name < o.Obs[j].Name
		}
		return o.Obs[i].SubID < o.Obs[j].SubID
	})
	return &o
}

func (sn *snapshot) subtitle() string {
	return fmt.Sprintf(T.Current, fmtTS(sn.first), fmtTS(sn.last.OBRTime))
}

// RunFlusher checks every second which patients are due until stop is closed.
func (s *Store) RunFlusher(stop <-chan struct{}) {
	if s.cfg.Interval.D == 0 {
		return
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case now := <-t.C:
			s.FlushDue(now)
		case <-stop:
			return
		}
	}
}

// ReplayRaw reads the periodic messages of the last interval back from
// raw_dir after a restart, so the running window is complete again. No
// initial reports are written for replayed data (they were written before).
func (s *Store) ReplayRaw(now time.Time) {
	if s.cfg.RawDir == "" || s.cfg.Interval.D == 0 {
		return
	}
	files, _ := filepath.Glob(filepath.Join(s.cfg.RawDir, "*.hl7"))
	sort.Strings(files)
	cutoff := now.Add(-s.cfg.Interval.D)
	msgs, patients := 0, 0
	s.mu.Lock()
	if data, err := os.ReadFile(filepath.Join(s.cfg.RawDir, reportedFile)); err == nil {
		if err := json.Unmarshal(data, &s.reported); err != nil {
			s.log.Warn("read %s: %v (ignored)", reportedFile, err)
		}
	}
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil || st.ModTime().Before(cutoff) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		m, err := Parse(raw)
		if err != nil {
			continue
		}
		o, err := ExtractORU(m)
		if err != nil || o.Kind != "periodic" {
			continue
		}
		if s.filter(o); len(o.Obs) == 0 {
			continue
		}
		key := patientKey(o)
		// A patient change was already reported before the restart.
		s.switchDevice(o.DeviceID, key)
		if !o.HasPatient() && !s.cfg.WriteWithoutPatient {
			continue
		}
		if o.PatientName() == "" && !s.cfg.WriteWithoutName {
			continue
		}
		if !st.ModTime().After(s.reported[key]) {
			continue // already in a PDF written before the restart
		}
		sn := s.snaps[key]
		if sn == nil {
			sn = &snapshot{params: map[string]Observation{}, due: now.Add(s.cfg.Interval.D)}
			s.snaps[key] = sn
			patients++
		}
		sn.merge(o)
		sn.lastRx = st.ModTime()
		msgs++
	}
	s.mu.Unlock()
	if msgs > 0 {
		s.log.Info("replayed %d unreported periodic message(s) for %d patient(s) from %s (last %s)",
			msgs, patients, s.cfg.RawDir, s.cfg.Interval)
	} else {
		s.log.Info("replay: no unreported periodic messages of the last %s in %s", s.cfg.Interval, s.cfg.RawDir)
	}
}

// RunRawCleanup deletes raw files older than raw_keep_days and leftover
// session folders older than work_keep_days, hourly.
func (s *Store) RunRawCleanup(stop <-chan struct{}) {
	raw := s.cfg.RawDir != "" && s.cfg.RawKeepDays > 0
	if !raw && (s.cfg.WorkDir == "" || s.cfg.WorkKeepDays <= 0) {
		return
	}
	clean := func() {
		s.cleanWork()
		if !raw {
			return
		}
		cutoff := time.Now().AddDate(0, 0, -s.cfg.RawKeepDays)
		files, _ := filepath.Glob(filepath.Join(s.cfg.RawDir, "*.hl7"))
		n := 0
		for _, f := range files {
			if st, err := os.Stat(f); err == nil && st.ModTime().Before(cutoff) {
				if os.Remove(f) == nil {
					n++
				}
			}
		}
		if n > 0 {
			s.log.Info("raw cleanup: removed %d file(s) older than %d days", n, s.cfg.RawKeepDays)
		}
	}
	clean()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			clean()
		case <-stop:
			return
		}
	}
}

// write renders o to a PDF in output_dir, or in fallback_dir when output_dir
// is not reachable.
func (s *Store) write(o *ORU, subtitle string) {
	// Two PDFs for the same patient in the same second (e.g. spot + initial
	// periodic report) must not pick the same file name.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.writeLocked(o, subtitle)
}

func (s *Store) writeLocked(o *ORU, subtitle string) {
	now := time.Now()
	if !s.deliver(o, []pdfPage{{O: o, Subtitle: subtitle, T: now}}, now) {
		s.log.Error("report %s (%s) -- DATA LOST", o.ControlID, o.Kind)
	}
}

// deliver writes pages as one PDF to output_dir, or to fallback_dir when
// output_dir is not reachable; o and t fill the file name. Caller must hold
// s.writeMu. Returns false when the PDF could not be written anywhere.
func (s *Store) deliver(o *ORU, pages []pdfPage, t time.Time) bool {
	path, err := s.writeTo(s.cfg.OutputDir, o, pages, t)
	if err == nil {
		s.log.Info("PDF written: %s (%d page(s))", filepath.Base(path), len(pages))
		return true
	}
	if s.cfg.FallbackDir == "" {
		s.log.Error("write PDF in %s: %v (set fallback_dir to avoid this)", s.cfg.OutputDir, err)
		return false
	}
	s.log.Warn("write PDF in %s: %v -- using fallback_dir", s.cfg.OutputDir, err)
	path, err = s.writeTo(s.cfg.FallbackDir, o, pages, t)
	if err != nil {
		s.log.Error("write PDF in fallback_dir %s: %v", s.cfg.FallbackDir, err)
		return false
	}
	s.log.Info("PDF written to fallback: %s (%d page(s)), will be moved to %s", filepath.Base(path), len(pages), s.cfg.OutputDir)
	return true
}

func (s *Store) writeTo(dir string, o *ORU, pages []pdfPage, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := BuildFilename(dir, s.cfg.Filename, o, o.Kind, now)
	if err := WritePDFPages(path, pages); err != nil {
		os.Remove(path) // no half-written PDFs
		return "", err
	}
	return path, nil
}

// RunRecovery moves PDFs from fallback_dir to output_dir every minute, as
// soon as output_dir is reachable again.
func (s *Store) RunRecovery(stop <-chan struct{}) {
	if s.cfg.FallbackDir == "" {
		return
	}
	s.Recover()
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			s.Recover()
		case <-stop:
			return
		}
	}
}

// Recover performs one move pass; returns the number of files moved.
func (s *Store) Recover() int {
	files, _ := filepath.Glob(filepath.Join(s.cfg.FallbackDir, "*.pdf"))
	if len(files) == 0 {
		return 0
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := os.MkdirAll(s.cfg.OutputDir, 0o755); err != nil {
		s.log.Warn("recovery: %d PDF(s) waiting in fallback_dir, output_dir still not reachable: %v", len(files), err)
		return 0
	}
	moved := 0
	for _, f := range files {
		dst := uniquePath(filepath.Join(s.cfg.OutputDir, filepath.Base(f)))
		if err := moveFile(f, dst); err != nil {
			s.log.Warn("recovery: move %s: %v", filepath.Base(f), err)
			continue
		}
		moved++
	}
	if moved > 0 {
		s.log.Info("recovery: moved %d PDF(s) from fallback_dir to %s", moved, s.cfg.OutputDir)
	}
	return moved
}

// uniquePath appends -1, -2 ... when path already exists.
func uniquePath(path string) string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	p := path
	for i := 1; ; i++ {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
		p = fmt.Sprintf("%s-%d%s", base, i, ext)
	}
}

// moveFile renames, or copies and deletes when src and dst are on different
// volumes (local disk -> network share).
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	return os.Remove(src)
}
