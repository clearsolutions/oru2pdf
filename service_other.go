//go:build !windows

package main

import "fmt"

func isWindowsService() bool { return false }

func runAsService(string) error { return fmt.Errorf("service mode is only available on Windows") }

func serviceCommand(cmd, _ string) error {
	return fmt.Errorf("command %q is only available on Windows (install/uninstall/start/stop)", cmd)
}
