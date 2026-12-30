package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// With work_dir set, the periodic reports of one patient are collected as
// pages of a single PDF. Every page is appended to pages.jsonl in the
// patient's session folder (the source of truth, survives a restart) and
// current.pdf there is rebuilt from it. When the patient is closed the PDF is
// delivered to output_dir and the session folder is removed.

const (
	pagesFile   = "pages.jsonl"
	currentFile = "current.pdf"
)

type session struct {
	dir   string
	start time.Time // first page; used for {date} and {time} in the file name
	last  time.Time // most recent page
	pages []pdfPage
}

// pageRecord is one line of pages.jsonl.
type pageRecord struct {
	Key      string
	T        time.Time
	Subtitle string
	O        *ORU
}

// report writes one periodic report: a page in the patient's session when
// work_dir is set, a PDF of its own otherwise.
func (s *Store) report(key string, o *ORU, subtitle string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.cfg.WorkDir == "" {
		s.writeLocked(o, subtitle)
		return
	}
	now := time.Now()
	sess := s.sessions[key]
	if sess == nil {
		sess = &session{dir: filepath.Join(s.cfg.WorkDir, safe(key)+"_"+now.Format("20060102-150405")), start: now}
	} else if subtitle == T.Initial && sess.hasPeriodic() {
		// Data resumed after a restart: not the first page of this PDF.
		subtitle = fmt.Sprintf(T.Current, fmtTS(o.OBRTime), fmtTS(o.OBRTime))
	}
	s.addPageLocked(key, sess, o, subtitle, now)
}

// hasPeriodic reports whether the session holds a periodic report page.
func (sess *session) hasPeriodic() bool {
	for _, p := range sess.pages {
		if p.O.Kind == "periodic" {
			return true
		}
	}
	return false
}

// addToSession adds a spot message as a page to the patient's report. A
// patient without a running report gets one: periodic data that follows is
// added to it, and without periodic data it is closed after idle_close.
// Returns false without work_dir, so the caller writes a PDF.
func (s *Store) addToSession(key string, o *ORU) bool {
	if s.cfg.WorkDir == "" {
		return false
	}
	now := time.Now()
	s.writeMu.Lock()
	sess := s.sessions[key]
	if sess == nil {
		sess = &session{dir: filepath.Join(s.cfg.WorkDir, safe(key)+"_"+now.Format("20060102-150405")), start: now}
	}
	s.addPageLocked(key, sess, o, "", now)
	s.writeMu.Unlock()
	// The patient is still there: do not close on idle_close.
	s.mu.Lock()
	if sn := s.snaps[key]; sn != nil {
		sn.lastRx = time.Now()
	}
	s.mu.Unlock()
	return true
}

// addPageLocked saves one page in sess and rebuilds current.pdf. Caller must
// hold s.writeMu.
func (s *Store) addPageLocked(key string, sess *session, o *ORU, subtitle string, now time.Time) {
	if err := appendPage(sess.dir, pageRecord{Key: key, T: now, Subtitle: subtitle, O: o}); err != nil {
		s.log.Error("save page for %s in %s: %v -- writing it as a separate PDF instead", key, sess.dir, err)
		s.writeLocked(o, subtitle)
		return
	}
	s.sessions[key] = sess
	sess.pages = append(sess.pages, pdfPage{O: o, Subtitle: subtitle, T: now})
	sess.last = now
	// The data is safe in pages.jsonl; a failure here only means current.pdf
	// is one page behind until the next page.
	tmp := filepath.Join(sess.dir, currentFile+".tmp")
	err := WritePDFPages(tmp, sess.pages)
	if err == nil {
		err = os.Rename(tmp, filepath.Join(sess.dir, currentFile))
	}
	if err != nil {
		s.log.Warn("update %s for %s: %v (page is saved, PDF is rebuilt with the next page)", currentFile, key, err)
	}
	s.log.Info("page %d added for %s (%s, %d observation(s))", len(sess.pages), key, o.Kind, len(o.Obs))
}

// appendPage adds one line to pages.jsonl and forces it to disk.
func appendPage(dir string, rec pageRecord) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, pagesFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// closeSession delivers the patient's PDF to output_dir (or fallback_dir) and
// removes the session folder. No-op without an open session.
func (s *Store) closeSession(key string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.closeSessionLocked(key)
}

func (s *Store) closeSessionLocked(key string) {
	sess := s.sessions[key]
	if sess == nil {
		return
	}
	delete(s.sessions, key)
	// The last page has the most complete patient data for the file name; a
	// file with a periodic page is the periodic report, also when its last
	// page is a spot message.
	last := *sess.pages[len(sess.pages)-1].O
	if sess.hasPeriodic() {
		last.Kind = "periodic"
	}
	o := &last
	if !s.deliver(o, sess.pages, sess.start) {
		s.log.Error("session of %s (%d page(s)) could not be delivered, kept in %s; it is retried at the next start", key, len(sess.pages), sess.dir)
		return
	}
	if err := os.RemoveAll(sess.dir); err != nil {
		s.log.Warn("remove %s: %v", sess.dir, err)
	}
}

// LoadSessions reads the open sessions back from work_dir after a restart.
func (s *Store) LoadSessions() {
	if s.cfg.WorkDir == "" {
		return
	}
	entries, _ := os.ReadDir(s.cfg.WorkDir)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(s.cfg.WorkDir, e.Name())
		key, sess, bad := readSession(dir)
		if bad > 0 {
			s.log.Warn("%s: skipped %d unreadable line(s) in %s", e.Name(), bad, pagesFile)
		}
		if sess == nil {
			continue // empty or foreign folder: left for work_keep_days
		}
		// An older session of the same patient was not delivered before.
		s.closeSessionLocked(key)
		s.sessions[key] = sess
		s.log.Info("resumed session of %s: %d page(s), last at %s", key, len(sess.pages), sess.last.Format("2006-01-02 15:04:05"))
	}
}

// readSession returns nil when dir holds no readable page. A torn last line
// (crash while writing) is skipped and counted in bad.
func readSession(dir string) (key string, sess *session, bad int) {
	f, err := os.Open(filepath.Join(dir, pagesFile))
	if err != nil {
		return "", nil, 0
	}
	defer f.Close()
	sess = &session{dir: dir}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var rec pageRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.O == nil || rec.Key == "" {
			bad++
			continue
		}
		// Pages saved before an upgrade or a change of the ID lengths get the
		// same patient ID / visit number as new messages.
		rec.O.fixIDs()
		key = patientKey(rec.O)
		sess.pages = append(sess.pages, pdfPage{O: rec.O, Subtitle: rec.Subtitle, T: rec.T})
	}
	if len(sess.pages) == 0 {
		return "", nil, bad
	}
	sess.start = sess.pages[0].T
	sess.last = sess.pages[len(sess.pages)-1].T
	return key, sess, bad
}

// closeIdleSessions delivers sessions that no longer have a patient in memory
// (after a restart) once no data arrived for idle_close; the time since the
// start counts too, so a patient who is still on the monitor resumes first.
func (s *Store) closeIdleSessions(now time.Time) {
	if s.cfg.WorkDir == "" {
		return
	}
	limit := s.cfg.IdleClose.D
	if limit == 0 {
		limit = s.cfg.Interval.D
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for key, sess := range s.sessions {
		s.mu.Lock()
		_, active := s.snaps[key]
		s.mu.Unlock()
		since := sess.last
		if s.started.After(since) {
			since = s.started
		}
		if !active && now.Sub(since) >= limit {
			s.log.Info("no data for %s for %s, closing its report", key, limit)
			s.closeSessionLocked(key)
		}
	}
}

// cleanWork removes session folders older than work_keep_days that are not in
// use. Normally there are none: a closed session removes its own folder.
func (s *Store) cleanWork() {
	if s.cfg.WorkDir == "" || s.cfg.WorkKeepDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -s.cfg.WorkKeepDays)
	entries, _ := os.ReadDir(s.cfg.WorkDir)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	open := map[string]bool{}
	for _, sess := range s.sessions {
		open[sess.dir] = true
	}
	for _, e := range entries {
		dir := filepath.Join(s.cfg.WorkDir, e.Name())
		st, err := e.Info()
		if err != nil || !e.IsDir() || open[dir] || !st.ModTime().Before(cutoff) {
			continue
		}
		if os.RemoveAll(dir) == nil {
			s.log.Warn("work cleanup: removed %s (older than %d days)", e.Name(), s.cfg.WorkKeepDays)
		}
	}
}
