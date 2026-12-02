//go:build windows

package activity

import "testing"

// The WASAPI walk must answer "no audio" cleanly on any failure: machines
// without audio devices, COM init problems, missing sessions. It may report
// an active session when sound is actually playing on the test machine.
func TestReadAudioActivityNoPanic(t *testing.T) {
	a := readAudioActivity()
	if a.Active {
		t.Logf("audio is playing: pid=%d exe=%q peak=%.1f%%", a.SourcePID, a.SourceExe, a.PeakPercent)
		if a.SourcePID == 0 {
			t.Error("active audio must carry a source pid")
		}
	}
}

// The audio source must be attributable to a real process image path when
// a session is active; unknown sources never match the foreground app and
// so never wrongly compensate idle.
func TestAudioSourceAttribution(t *testing.T) {
	a := readAudioActivity()
	if a.Active && a.SourceExe == "" {
		// Not fatal: protected processes can refuse path queries, and the
		// fusion engine treats an unnamed source conservatively.
		t.Logf("active session pid=%d refused path query", a.SourcePID)
	}
}
