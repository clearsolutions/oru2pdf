//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceName = "oru2pdf"

func isWindowsService() bool {
	is, err := svc.IsWindowsService()
	return err == nil && is
}

// handler bridges the Windows service control manager and serve().
type handler struct{ cfgPath string }

func (h *handler) Execute(_ []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- serve(h.cfgPath, stop) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			// serve() ended on its own: startup failure. Exit code 1 makes
			// the service manager apply the recovery actions.
			if err != nil {
				return true, 1
			}
			return false, 0
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				close(stop)
				<-done
				return false, 0
			}
		}
	}
}

func runAsService(cfgPath string) error {
	return svc.Run(serviceName, &handler{cfgPath: cfgPath})
}

func serviceCommand(cmd, cfgPath string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service manager (run as Administrator): %w", err)
	}
	defer m.Disconnect()

	switch cmd {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		absCfg, err := filepath.Abs(cfgPath)
		if err != nil {
			return err
		}
		if _, err := LoadConfig(absCfg); err != nil {
			return fmt.Errorf("config check failed: %w", err)
		}
		if s, err := m.OpenService(serviceName); err == nil {
			s.Close()
			return fmt.Errorf("service %s already installed", serviceName)
		}
		s, err := m.CreateService(serviceName, exe, mgr.Config{
			DisplayName:  "oru2pdf HL7 ORU to PDF",
			Description:  "Receives HL7 ORU messages from the EDAN GW1 gateway and writes PDF reports.",
			StartType:    mgr.StartAutomatic,
			ErrorControl: mgr.ErrorNormal,
		}, "-config", absCfg)
		if err != nil {
			return fmt.Errorf("create service: %w", err)
		}
		defer s.Close()
		// Restart 10 s after a crash, every time; failure counter resets after a day.
		restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 10 * time.Second}
		if err := s.SetRecoveryActions([]mgr.RecoveryAction{restart, restart, restart}, 86400); err != nil {
			return fmt.Errorf("set recovery actions: %w", err)
		}
		fmt.Printf("service %s installed (config %s). Starting...\n", serviceName, absCfg)
		if err := s.Start(); err != nil {
			return fmt.Errorf("start: %w", err)
		}
		fmt.Println("started")
		return nil

	case "uninstall", "start", "stop":
		s, err := m.OpenService(serviceName)
		if err != nil {
			return fmt.Errorf("service %s not installed", serviceName)
		}
		defer s.Close()
		switch cmd {
		case "start":
			if err := s.Start(); err != nil {
				return err
			}
			fmt.Println("started")
		case "stop":
			if err := stopService(s); err != nil {
				return err
			}
			fmt.Println("stopped")
		case "uninstall":
			_ = stopService(s)
			if err := s.Delete(); err != nil {
				return err
			}
			fmt.Println("service removed")
		}
		return nil
	}
	return fmt.Errorf("unknown command %q (install, uninstall, start, stop)", cmd)
}

func stopService(s *mgr.Service) error {
	st, err := s.Control(svc.Stop)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for st.State != svc.Stopped {
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for service to stop")
		}
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return err
		}
	}
	return nil
}
