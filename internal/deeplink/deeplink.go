package deeplink

import (
	"stand-reminder/internal/desktop"
	"stand-reminder/internal/ipc"
)

func ForwardAction(action string) error {
	if action == "open" {
		return desktop.Open()
	}
	return ipc.SendAction(action)
}
