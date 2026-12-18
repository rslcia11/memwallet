//go:build windows

package mcpserver

import (
	"os/exec"
	"syscall"
)

// detachProcess aísla el daemon hijo en un grupo de procesos nuevo en Windows
// (patrón gopls/watchman): evita que un Ctrl+C o señal de consola sobre el
// proceso padre cierre el daemon compartido por otras sesiones.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}
