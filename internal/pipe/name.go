//go:build windows

package pipe

import (
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

var (
	nameOnce sync.Once
	name     string
)

// Name identifies this session's desktop pipe. It is deterministic so that a
// short-lived protocol process (for example the one a notification click
// launches) can find the already-running service without inheriting an
// environment variable. The override still lets tests and the desktop shell
// use an explicit name.
func Name() string {
	if override := os.Getenv("STAND_REMINDER_PIPE"); override != "" {
		return override
	}
	nameOnce.Do(func() {
		name = fmt.Sprintf(`\\.\pipe\StandReminder-%d`, sessionID())
	})
	return name
}

func sessionID() uint32 {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return 0
	}
	return session
}
