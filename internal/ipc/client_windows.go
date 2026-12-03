//go:build windows

package ipc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"stand-reminder/internal/pipe"
	webui "stand-reminder/internal/web"
)

// SendAction is used by a notification's short-lived protocol process. It does
// not open the application database or start another reminder engine.
func SendAction(action string) error {
	file, err := openPipe()
	if err != nil {
		return err
	}
	defer file.Close()
	response, err := send(file, webui.Request{
		Method: "POST",
		Path:   "/api/action",
		Body:   mustJSON(map[string]string{"action": action}),
	})
	if err != nil {
		return err
	}
	if response.Status < 200 || response.Status >= 300 {
		return fmt.Errorf("desktop action failed: %s", response.Body)
	}
	return nil
}

func mustJSON(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

func send(file *os.File, request webui.Request) (webui.Response, error) {
	if err := json.NewEncoder(file).Encode(request); err != nil {
		return webui.Response{}, fmt.Errorf("send desktop request: %w", err)
	}
	var response webui.Response
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&response); err != nil {
		return webui.Response{}, fmt.Errorf("read desktop response: %w", err)
	}
	return response, nil
}

func openPipe() (*os.File, error) {
	name, err := windows.UTF16PtrFromString(pipe.Name())
	if err != nil {
		return nil, err
	}
	var lastErr error
	// The listener starts in a goroutine and may not be accepting yet when a
	// short-lived notification action runs; retry briefly like the shell does.
	for attempt := 0; attempt < 30; attempt++ {
		handle, err := windows.CreateFile(
			name,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			return os.NewFile(uintptr(handle), pipe.Name()), nil
		}
		lastErr = err
		if err != windows.ERROR_FILE_NOT_FOUND && err != windows.ERROR_PIPE_BUSY {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("connect desktop pipe (is Stand Reminder running?): %w", lastErr)
}
