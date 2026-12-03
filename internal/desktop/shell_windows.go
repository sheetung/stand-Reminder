//go:build windows

// Package desktop launches the Tauri shell that hosts the control center.
//
// The shell is a separate executable so the window gets the platform's own
// frameless behavior — drag regions, rounded corners, snapping — instead of
// a hand-rolled imitation. It is a single-instance app: launching it again
// raises the window that is already open.
package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"stand-reminder/internal/pipe"
)

const shellName = "stand-reminder-desktop.exe"
const shellTitle = "Stand Reminder"

var (
	user32      = windows.NewLazySystemDLL("user32.dll")
	findWindow  = user32.NewProc("FindWindowW")
	postMessage = user32.NewProc("PostMessageW")
)

const wmClose = 0x0010

var instanceMutex windows.Handle

// AcquireSingleInstance prevents a second reminder engine from tracking the
// same database and sending duplicate notifications. The mutex is scoped to the
// logon session and released automatically when this process exits.
func AcquireSingleInstance() bool {
	if instanceMutex != 0 {
		return true
	}
	base := strings.TrimPrefix(pipe.Name(), `\\.\pipe\`)
	name, err := windows.UTF16PtrFromString(`Local\` + base)
	if err != nil {
		return true
	}
	handle, err := windows.CreateMutex(nil, false, name)
	if err != nil || handle == 0 {
		// Never block startup because the mutex itself failed.
		return true
	}
	if windows.GetLastError() == windows.ERROR_ALREADY_EXISTS {
		_ = windows.CloseHandle(handle)
		return false
	}
	instanceMutex = handle
	return true
}

// Close asks the control-center window to close without terminating another
// process by name. FindWindow is restricted to the Tauri window class and the
// shell's title, and works for visible, background, and minimized windows.
func Close() error {
	class, err := windows.UTF16PtrFromString("Tauri Window")
	if err != nil {
		return err
	}
	title, err := windows.UTF16PtrFromString(shellTitle)
	if err != nil {
		return err
	}
	hwnd, _, err := findWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		// ERROR_SUCCESS means no matching window: the shell was not open.
		if err == windows.ERROR_SUCCESS {
			return nil
		}
		return fmt.Errorf("find control center window: %w", err)
	}
	result, _, err := postMessage.Call(hwnd, wmClose, 0, 0)
	if result == 0 {
		return fmt.Errorf("close control center window: %w", err)
	}
	return nil
}

// Open starts the shell or asks its single running instance to raise the window.
func Open() error {
	path, err := findShell()
	if err != nil {
		return err
	}
	if err := launch(path); err != nil {
		return fmt.Errorf("start control center: %w", err)
	}
	return nil
}

func launch(path string) error {
	cmd := exec.Command(path)
	environment := make([]string, 0, len(os.Environ())+1)
	for _, value := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(value), "STAND_REMINDER_PIPE=") {
			environment = append(environment, value)
		}
	}
	cmd.Env = append(environment, "STAND_REMINDER_PIPE="+pipe.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	// The shell outlives this process; release it so it is not a zombie.
	go func() { _ = cmd.Wait() }()
	return nil
}

// findShell looks beside the running executable first, so a build in the
// project directory is found before anything installed system-wide.
func findShell() (string, error) {
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), shellName)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
		// go run uses a temporary executable directory; the development shell
		// is built beside the module root instead.
		if cwd, err := os.Getwd(); err == nil {
			candidate := filepath.Join(cwd, shellName)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	if path, err := exec.LookPath(shellName); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("control center shell not found: %s", shellName)
}
