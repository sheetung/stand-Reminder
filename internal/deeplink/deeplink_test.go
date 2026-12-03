package deeplink

import (
	"testing"

	"stand-reminder/internal/protocol"
)

func TestOpenActionUsesDesktopProtocol(t *testing.T) {
	action, ok := protocol.ParseActionArg([]string{protocol.OpenURL})
	if !ok || action != "open" {
		t.Fatalf("expected desktop open action, got %q", action)
	}
}
