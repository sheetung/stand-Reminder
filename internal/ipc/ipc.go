package ipc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"stand-reminder/internal/app"
	webui "stand-reminder/internal/web"
)

const maxRequestSize = 1024 * 1024

// Serve handles newline-delimited JSON over a private byte stream. The Windows
// implementation uses a named pipe, never a TCP listener. The size limit
// applies to each request, not to the lifetime of the persistent connection.
func Serve(stream io.ReadWriter, application *app.App) error {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 64*1024), maxRequestSize)
	encoder := json.NewEncoder(stream)
	server := webui.NewServer(application)
	for scanner.Scan() {
		var request webui.Request
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			return fmt.Errorf("read desktop request: %w", err)
		}
		if err := encoder.Encode(server.Handle(request)); err != nil {
			return fmt.Errorf("write desktop response: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read desktop request: %w", err)
	}
	return nil
}
