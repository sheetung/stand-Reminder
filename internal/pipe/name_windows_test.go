//go:build windows

package pipe

import (
	"strings"
	"testing"
)

func TestNameIsStableAndSessionScoped(t *testing.T) {
	t.Setenv("STAND_REMINDER_PIPE", "")
	first := Name()
	if second := Name(); first != second {
		t.Fatalf("pipe name is not stable: %q vs %q", first, second)
	}
	if !strings.HasPrefix(first, `\\.\pipe\StandReminder-`) {
		t.Fatalf("unexpected pipe name: %q", first)
	}
}

func TestNameHonoursOverride(t *testing.T) {
	const override = `\\.\pipe\StandReminder-Test-Override`
	t.Setenv("STAND_REMINDER_PIPE", override)
	if got := Name(); got != override {
		t.Fatalf("override ignored: %q", got)
	}
}
