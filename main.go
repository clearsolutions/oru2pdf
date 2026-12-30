// oru2pdf receives HL7 ORU messages from an EDAN GW1 gateway over MLLP and
// writes the observations to PDF files.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// version is shown at startup and matches the delivered zip name (oru2pdf-vN.zip).
const version = "v13"

const usage = `oru2pdf %s

  oru2pdf.exe -config C:\oru2pdf\config.yaml      run in a console
  oru2pdf.exe install -config C:\oru2pdf\config.yaml
                                                   install as Windows service
                                                   (auto start, restart on crash)
  oru2pdf.exe uninstall | start | stop             manage the service
  oru2pdf.exe -send FILE_OR_DIR -to HOST:PORT      send .hl7 test messages
  oru2pdf.exe -example-config                      print a config template
`

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to config file")
	example := flag.Bool("example-config", false, "print an example config and exit")
	send := flag.String("send", "", "test mode: send .hl7 file (or all *.hl7 in a folder) to -to and exit")
	to := flag.String("to", "127.0.0.1:3360", "destination for -send")
	delay := flag.Duration("delay", time.Second, "pause between messages for -send")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, usage, version)
		flag.PrintDefaults()
	}
	// Allow "oru2pdf.exe install -config ..." (command first, then flags).
	var cmd string
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	flag.CommandLine.Parse(args)

	switch {
	case *example:
		fmt.Print(ExampleConfig)
		return
	case *send != "":
		if err := sendFiles(*send, *to, *delay); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	case cmd != "":
		if err := serviceCommand(cmd, *cfgPath); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	if isWindowsService() {
		if err := runAsService(*cfgPath); err != nil {
			os.Exit(1)
		}
		return
	}

	stop := make(chan struct{})
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		close(stop)
	}()
	if err := serve(*cfgPath, stop); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// serve runs the receiver until stop is closed, then flushes buffered data.
// Errors before the listener is up are returned; later errors are logged.
func serve(cfgPath string, stop <-chan struct{}) error {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return fmt.Errorf("config error: %w (run with -example-config to print a template)", err)
	}
	T = languages[cfg.Language]
	patientIDLen, visitIDLen = cfg.PatientIDLength, cfg.VisitIDLength
	log, err := NewLogger(cfg.LogFile, cfg.LogMaxMB, cfg.LogKeep, cfg.Debug)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		if cfg.FallbackDir == "" {
			log.Error("output_dir %s: %v", cfg.OutputDir, err)
			return err
		}
		log.Warn("output_dir %s not reachable (%v), PDFs go to fallback_dir until it is", cfg.OutputDir, err)
	}
	if cfg.FallbackDir != "" {
		if err := os.MkdirAll(cfg.FallbackDir, 0o755); err != nil {
			log.Error("fallback_dir %s: %v", cfg.FallbackDir, err)
			return err
		}
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Error("listen %s: %v", cfg.Listen, err)
		return err
	}
	log.Info("oru2pdf %s started, listening on %s", version, cfg.Listen)
	log.Info("output_dir=%s fallback_dir=%q filename=%q language=%s interval=%s idle_close=%s spot_immediate=%v spot_in_report=%v write_without_name=%v include=%v skip_waveforms=%v include_alarms=%v debug=%v",
		cfg.OutputDir, cfg.FallbackDir, cfg.Filename, cfg.Language, cfg.Interval, cfg.IdleClose, cfg.SpotImmediate, cfg.SpotInReport, cfg.WriteWithoutName, cfg.Include, cfg.SkipWaveforms, cfg.IncludeAlarms, cfg.Debug)
	if patientIDLen > 0 || visitIDLen > 0 {
		log.Info("ID check: patient ID has %d characters, visit number %d (0 = not checked); a number in the wrong field is moved", patientIDLen, visitIDLen)
	}
	if cfg.RawDir != "" {
		log.Info("raw messages saved to %s (kept %d days)", cfg.RawDir, cfg.RawKeepDays)
	}

	if cfg.WorkDir != "" {
		if err := os.MkdirAll(cfg.WorkDir, 0o755); err != nil {
			log.Error("work_dir %s: %v", cfg.WorkDir, err)
			return err
		}
		log.Info("periodic reports are collected per patient in %s (leftovers removed after %d days)", cfg.WorkDir, cfg.WorkKeepDays)
	}

	store := NewStore(cfg, log)
	store.LoadSessions()
	store.ReplayRaw(time.Now())
	go store.RunFlusher(stop)
	go store.RunRecovery(stop)
	go store.RunRawCleanup(stop)
	srv := &Server{cfg: cfg, log: log, store: store}
	go srv.Run(ln, stop)

	<-stop
	log.Info("shutting down, flushing buffered data")
	ln.Close()
	store.FlushAll()
	log.Info("stopped")
	return nil
}

// sendFiles is a small test client: sends each file as one MLLP message and
// prints the ACK.
func sendFiles(path, to string, delay time.Duration) error {
	var files []string
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.IsDir() {
		files, _ = filepath.Glob(filepath.Join(path, "*.hl7"))
		sort.Strings(files)
	} else {
		files = []string{path}
	}
	if len(files) == 0 {
		return fmt.Errorf("no .hl7 files in %s", path)
	}
	conn, err := net.Dial("tcp", to)
	if err != nil {
		return err
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	for i, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		// Normalise line endings from text editors to HL7 segment separator.
		raw = []byte(strings.NewReplacer("\r\n", "\r", "\n", "\r").Replace(string(raw)))
		if err := WriteMLLP(conn, raw); err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		ack, err := ReadMLLP(r)
		if err != nil {
			return fmt.Errorf("%s: waiting for ACK: %w", filepath.Base(f), err)
		}
		fmt.Printf("%s -> %s\n", filepath.Base(f), strings.ReplaceAll(string(ack), "\r", " | "))
		if i < len(files)-1 {
			time.Sleep(delay)
		}
	}
	return nil
}
