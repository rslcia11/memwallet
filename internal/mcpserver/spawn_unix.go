//go:build !windows

package mcpserver

import (
	"os/exec"
	"syscall"
)

// detachProcess crea una nueva sesión POSIX (setsid) para que el daemon hijo
// sobreviva al cierre del proceso padre mcp-serve o de su terminal (patrón
// gopls/watchman).
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
