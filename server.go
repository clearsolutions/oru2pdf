package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Server accepts MLLP connections from the gateway.
type Server struct {
	cfg   *Config
	log   *Logger
	store *Store
}

func (s *Server) Run(ln net.Listener, stop <-chan struct{}) {
	go func() {
		<-stop
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stop:
				return
			default:
			}
			s.log.Error("accept: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	remote := conn.RemoteAddr().String()
	s.log.Info("[%s] connected", remote)
	defer func() {
		// A bug triggered by one malformed message must not take down the
		// connections of all other monitors.
		if r := recover(); r != nil {
			s.log.Error("[%s] internal error, closing connection: %v", remote, r)
		}
		conn.Close()
		s.log.Info("[%s] disconnected", remote)
	}()
	r := bufio.NewReaderSize(conn, 64<<10)
	for {
		raw, err := ReadMLLP(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			s.log.Error("[%s] read: %v", remote, err)
			return
		}
		s.log.Info("[%s] received %d bytes", remote, len(raw))
		s.log.Debug("[%s] raw message:\n%s", remote, strings.ReplaceAll(string(raw), "\r", "\n"))
		s.saveRaw(raw)

		msg, err := Parse(raw)
		if err != nil {
			s.log.Error("[%s] parse failed: %v -> ACK AE", remote, err)
			s.sendACK(conn, remote, nil, "AE", err.Error())
			continue
		}
		oru, err := ExtractORU(msg)
		if err != nil {
			s.log.Error("[%s] extract failed: %v -> ACK AE", remote, err)
			s.sendACK(conn, remote, msg, "AE", err.Error())
			continue
		}
		s.sendACK(conn, remote, msg, "AA", "")

		s.log.Info("[%s] %s v%s ctrl=%s kind=%s patient=%q visit=%q name=%q bed=%q device=%s obs=%d",
			remote, oru.MsgType, oru.Version, oru.ControlID, oru.Kind, oru.PatientID, oru.VisitID, oru.PatientName(), oru.Bed, oru.DeviceID, len(oru.Obs))
		for _, ob := range oru.Obs {
			s.log.Debug("    OBX %-3s %-6s %-40s %-12s %-20s range=%s flag=%s st=%s t=%s",
				ob.SetID, ob.Code, ob.Name, short(ob.Value, 12), ob.Unit, ob.Range, ob.Flag, ob.Status, ob.Time)
		}

		if oru.MsgType == "ADT^A03" {
			s.store.Discharge(oru)
			continue
		}
		if !strings.HasPrefix(oru.MsgType, "ORU^") {
			s.log.Info("[%s] ignored %s (not an ORU)", remote, oru.MsgType)
			continue
		}
		if oru.Kind == "alarm" && !s.cfg.IncludeAlarms {
			s.log.Info("[%s] ignored alarm %s (include_alarms is false)", remote, oru.ControlID)
			continue
		}
		s.store.Handle(oru)
	}
}

func (s *Server) sendACK(conn net.Conn, remote string, msg *Message, code, text string) {
	ack := BuildACK(msg, code, text)
	if err := WriteMLLP(conn, ack); err != nil {
		s.log.Error("[%s] send ACK: %v", remote, err)
		return
	}
	s.log.Debug("[%s] sent ACK %s", remote, code)
}

func (s *Server) saveRaw(raw []byte) {
	if s.cfg.RawDir == "" {
		return
	}
	if err := os.MkdirAll(s.cfg.RawDir, 0o755); err != nil {
		s.log.Error("create raw dir: %v", err)
		return
	}
	name := fmt.Sprintf("%s.hl7", time.Now().Format("20060102-150405.000000"))
	if err := os.WriteFile(filepath.Join(s.cfg.RawDir, name), raw, 0o644); err != nil {
		s.log.Error("save raw: %v", err)
	}
}

func short(s string, n int) string {
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}
