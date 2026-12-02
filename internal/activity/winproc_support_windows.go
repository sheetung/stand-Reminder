//go:build windows

// Platform plumbing for the activity pump: Win32 struct layouts, the monitor
// power GUID, and small helpers shared across the package.
package activity

import (
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

func runtimeLockOSThread()   { runtime.LockOSThread() }
func runtimeUnlockOSThread() { runtime.UnlockOSThread() }

func timeNowUnixNano() int64 { return time.Now().UnixNano() }

// utf16SliceOf keeps the backing array of a UTF16PtrFromString result alive
// for callers that must pass the pointer but need the memory to persist.
func utf16SliceOf(ptr *uint16) []uint16 {
	n := 0
	for p := unsafe.Pointer(ptr); *(*uint16)(p) != 0; p = unsafe.Pointer(uintptr(p) + 2) {
		n++
	}
	return unsafe.Slice(ptr, n+1)
}

// msgStruct mirrors the Win32 MSG layout.
type msgStruct struct {
	HWND      uintptr
	Message   uint32
	WParam    uintptr
	LParam    uintptr
	Time      uint32
	PtX, PtY  int32
	LPrivate  uintptr
}

// wndClass mirrors the Win32 WNDCLASSW layout (x64).
type wndClass struct {
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  uintptr
	lpszClassName uintptr
}

// monitorPowerGUID is GUID_MONITOR_POWER_ON
// {0E7BDDF8-2E75-46BA-9BC4-07DA0DDB0135} in little-endian GUID layout.
var monitorPowerGUID = guid{
	Data1: 0x0E7BDDF8,
	Data2: 0x2E75,
	Data3: 0x46BA,
	Data4: [8]byte{0x9B, 0xC4, 0x07, 0xDA, 0x0D, 0xDB, 0x01, 0x35},
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// powerBroadcastSetting mirrors POWERBROADCAST_SETTING.
type powerBroadcastSetting struct {
	PowerSetting guid
	DataLength   uint32
	Data         [1]byte
}

const pbtPowerSettingChange = 0x8013

// ensure syscall stays imported for GetLastError use in other files.
var _ = syscall.GetLastError
