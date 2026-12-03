//go:build windows

package ipc

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"stand-reminder/internal/app"
	"stand-reminder/internal/pipe"
)

// Listen accepts desktop-shell and notification-action clients. The default
// Windows pipe security restricts access to the creating user and administrators.
func Listen(application *app.App) error {
	pipeName, err := windows.UTF16PtrFromString(pipe.Name())
	if err != nil {
		return err
	}
	for {
		handle, err := windows.CreateNamedPipe(
			pipeName,
			windows.PIPE_ACCESS_DUPLEX,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
			windows.PIPE_UNLIMITED_INSTANCES,
			64*1024,
			64*1024,
			0,
			nil,
		)
		if err != nil {
			return fmt.Errorf("create desktop pipe: %w", err)
		}
		if err := windows.ConnectNamedPipe(handle, nil); err != nil {
			switch err {
			case windows.ERROR_PIPE_CONNECTED:
				// A client connected before ConnectNamedPipe was called.
			case windows.ERROR_NO_DATA:
				// The client connected and disconnected immediately; discard
				// this instance and keep accepting instead of stopping the app.
				_ = windows.CloseHandle(handle)
				continue
			default:
				_ = windows.CloseHandle(handle)
				return fmt.Errorf("accept desktop pipe: %w", err)
			}
		}
		go func() {
			// os.File owns the handle now, so close it exactly once through the
			// file API. The finalizer must not see an already-closed handle.
			file := os.NewFile(uintptr(handle), pipe.Name())
			defer file.Close()
			_ = Serve(file, application)
			_ = windows.DisconnectNamedPipe(handle)
		}()
	}
}
