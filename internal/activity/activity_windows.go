//go:build windows

package activity

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	kernel32             = syscall.NewLazyDLL("kernel32.dll")
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount64   = kernel32.NewProc("GetTickCount64")
)

type lastInputInfo struct {
	CbSize uint32
	DwTime uint32
}

// maxInputAheadMs is how far dwTime may lead the sampled tick and still count
// as fresh input. Input arriving between the two reads puts dwTime slightly
// ahead; the observed lead is one timer tick (~15.6ms), a minute leaves margin.
const maxInputAheadMs = 60_000

type Detector struct{}

func NewDetector() Detector {
	return Detector{}
}

// IdleDuration returns how long since the last keyboard or mouse input.
//
// GetLastInputInfo reports a 32-bit tick count that wraps every 49.7 days,
// while GetTickCount64 does not. Truncating the 64-bit value to 32 bits puts
// both in the same wrapped space, so the subtraction is correct across a wrap
// and after long uptimes.
func (Detector) IdleDuration() (time.Duration, error) {
	info := lastInputInfo{CbSize: uint32(unsafe.Sizeof(lastInputInfo{}))}

	ret, _, err := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		if err != syscall.Errno(0) {
			return 0, fmt.Errorf("GetLastInputInfo: %w", err)
		}
		return 0, fmt.Errorf("GetLastInputInfo failed")
	}

	ticks, _, err := procGetTickCount64.Call()
	if err != syscall.Errno(0) {
		return 0, fmt.Errorf("GetTickCount64: %w", err)
	}

	nowTicks := uint32(ticks)
	diffMs := int64(nowTicks - info.DwTime) // uint32 subtraction: wrap-safe

	// A difference just below 2^32 means dwTime is slightly ahead of the
	// sampled tick (input raced the read), not ~49.7 days old. Report fresh
	// input rather than an absurd idle span.
	if diffMs < 0 {
		if -diffMs <= maxInputAheadMs {
			return 0, nil
		}
		return 0, fmt.Errorf("GetLastInputInfo: dwTime is %dms ahead of tick", -diffMs)
	}

	return time.Duration(diffMs) * time.Millisecond, nil
}
