//go:build windows

// Package activity provides multi-source user-activity detection for Windows.
//
// This file resolves the foreground window to an application identity:
// executable path, process id, window class, and a display name taken from
// the executable's version resource.
package activity

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")

	kernel32Lib                  = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess              = kernel32Lib.NewProc("OpenProcess")
	procCloseHandle              = kernel32Lib.NewProc("CloseHandle")
	procQueryFullProcessImageNameW = kernel32Lib.NewProc("QueryFullProcessImageNameW")

	versionLib              = syscall.NewLazyDLL("version.dll")
	procGetFileVersionInfoSizeW = versionLib.NewProc("GetFileVersionInfoSizeW")
	procGetFileVersionInfoW     = versionLib.NewProc("GetFileVersionInfoW")
	procVerQueryValueW          = versionLib.NewProc("VerQueryValueW")
)

const (
	processQueryLimitedInformation = 0x1000
	processNameWin32Format         = 0
	maxClassLength                 = 256
	maxPathUTF16                   = 520 // MAX_PATH*2 covers long paths
)

// uwpHostProcess is the host process every UWP window claims to belong to.
// Calculator, Settings and the Store would otherwise merge into one app.
const uwpHostProcess = "applicationframehost.exe"

// ForegroundInfo describes the foreground window's owning application.
type ForegroundInfo struct {
	HWND        uintptr
	PID         uint32
	Executable  string // full image path
	ExeName     string // lower-case base name; the app_key
	DisplayName string // FileDescription from the version resource; empty falls back to ExeName
	Title       string
	ClassName   string
	Visible     bool
	Minimized   bool
}

// AppKey is the long-term application identity. Derived from the executable
// base name (lower-cased) — stable across restarts and process id reuse.
// UWP package identity would be better but is not reliably available without
// further API surface; the exe name distinguishes every practical case.
func (f ForegroundInfo) AppKey() string {
	if f.ExeName == "" {
		return ""
	}
	return f.ExeName
}

// readForegroundWindow resolves the current foreground window.
// Returns ok=false when there is nothing to report (no foreground window, or
// one whose process we cannot name). A blank title is still reported: some
// apps genuinely have none, and dropping them would silently lose time.
func readForegroundWindow() (ForegroundInfo, bool) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return ForegroundInfo{}, false
	}

	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ForegroundInfo{}, false
	}

	exePath := processImagePath(pid)
	if exePath == "" {
		return ForegroundInfo{}, false
	}

	exeName := strings.ToLower(filepath.Base(exePath))

	// UWP windows surface under ApplicationFrameHost; walk child windows to
	// find the real application process.
	if exeName == uwpHostProcess {
		if childPID := frameChildPID(hwnd, pid); childPID != 0 {
			if childPath := processImagePath(childPID); childPath != "" {
				pid = childPID
				exePath = childPath
				exeName = strings.ToLower(filepath.Base(exePath))
			}
		}
	}

	visible, _, _ := procIsWindowVisible.Call(hwnd)
	minimized, _, _ := procIsIconic.Call(hwnd)
	info := ForegroundInfo{
		HWND:        hwnd,
		PID:         pid,
		Executable:  exePath,
		ExeName:     exeName,
		Title:       windowTitle(hwnd),
		ClassName:   windowClassName(hwnd),
		DisplayName: fileDescription(exePath),
		Visible:     visible == 1,
		Minimized:   minimized == 1,
	}
	if info.DisplayName == "" {
		info.DisplayName = filepath.Base(exePath)
	}

	return info, true
}

// processImagePath returns the full image path of a process id, or "".
// PROCESS_QUERY_LIMITED_INFORMATION is the weakest right that answers this
// and is why an unelevated process can still name most others. A few system
// processes refuse anyway and become "" rather than a guess.
func processImagePath(pid uint32) string {
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer procCloseHandle.Call(handle)

	buf := make([]uint16, maxPathUTF16)
	size := uint32(len(buf))
	ret, _, _ := procQueryFullProcessImageNameW.Call(
		handle,
		uintptr(processNameWin32Format),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret == 0 || size == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

// frameChildPID finds the real process behind an ApplicationFrameHost window.
// The frame is shell-owned chrome around a child window belonging to the
// actual app, found by walking children for one whose process differs.
func frameChildPID(frameHWND uintptr, hostPID uint32) uint32 {
	var found uint32
	callback := syscall.NewCallback(func(childHWND uintptr, _ uintptr) uintptr {
		var pid uint32
		procGetWindowThreadProcessId.Call(childHWND, uintptr(unsafe.Pointer(&pid)))
		if pid != 0 && pid != hostPID && found == 0 {
			found = pid
			return 0 // stop enumerating
		}
		return 1 // continue
	})
	procEnumChildWindows.Call(frameHWND, callback, 0)
	return found
}

func windowTitle(hwnd uintptr) string {
	length, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if length == 0 {
		return ""
	}
	buf := make([]uint16, length+1)
	written, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if written == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:written])
}

// windowClassName never touches the target process (the class is registered
// with the window manager at creation), so it cannot hang on a hung app.
func windowClassName(hwnd uintptr) string {
	buf := make([]uint16, maxClassLength)
	written, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if written == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:written])
}

// fileDescription reads FileDescription from an executable's version resource
// — "Google Chrome" for chrome.exe. Absent for many programs; the caller
// falls back to the file name. Read once per app and cached by the tracker,
// because it touches the disk.
func fileDescription(exePath string) string {
	path, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return ""
	}

	size, _, _ := procGetFileVersionInfoSizeW.Call(uintptr(unsafe.Pointer(path)), 0)
	if size == 0 {
		return ""
	}

	data := make([]byte, size)
	ret, _, _ := procGetFileVersionInfoW.Call(uintptr(unsafe.Pointer(path)), 0, size, uintptr(unsafe.Pointer(&data[0])))
	if ret == 0 {
		return ""
	}

	// The resource is keyed by language and codepage; ask the file which it
	// has rather than assuming US English.
	lang, codepage, ok := versionTranslation(data)
	if !ok {
		return ""
	}

	key, err := syscall.UTF16PtrFromString(
		"\\StringFileInfo\\"+hex4(lang)+hex4(codepage)+"\\FileDescription")
	if err != nil {
		return ""
	}

	var valuePtr uintptr
	var valueLen uint32
	ret, _, _ = procVerQueryValueW.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&valuePtr)),
		uintptr(unsafe.Pointer(&valueLen)),
	)
	if ret == 0 || valuePtr == 0 || valueLen == 0 {
		return ""
	}

	// VerQueryValue returns a pointer into the data buffer; locate it by
	// offset so Go owns all the pointer arithmetic.
	offset := valuePtr - uintptr(unsafe.Pointer(&data[0]))
	if offset+uintptr(valueLen)*2 > uintptr(len(data)) {
		return ""
	}
	chars := unsafe.Slice((*uint16)(unsafe.Pointer(&data[offset])), valueLen)
	name := strings.TrimSpace(syscall.UTF16ToString(chars))
	return name
}

// versionTranslation returns the first language/codepage pair the file declares.
func versionTranslation(data []byte) (uint16, uint16, bool) {
	key, err := syscall.UTF16PtrFromString("\\VarFileInfo\\Translation")
	if err != nil {
		return 0, 0, false
	}
	var valuePtr uintptr
	var valueLen uint32
	ret, _, _ := procVerQueryValueW.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(unsafe.Pointer(key)),
		uintptr(unsafe.Pointer(&valuePtr)),
		uintptr(unsafe.Pointer(&valueLen)),
	)
	if ret == 0 || valuePtr == 0 || valueLen < 4 {
		return 0, 0, false
	}
	offset := valuePtr - uintptr(unsafe.Pointer(&data[0]))
	if offset+4 > uintptr(len(data)) {
		return 0, 0, false
	}
	pair := unsafe.Slice((*uint16)(unsafe.Pointer(&data[offset])), 2)
	return pair[0], pair[1], true
}

func hex4(v uint16) string {
	const digits = "0123456789abcdef"
	return string([]byte{
		digits[(v>>12)&0xF], digits[(v>>8)&0xF], digits[(v>>4)&0xF], digits[v&0xF],
	})
}

// ReadForeground resolves the foreground window on demand — used after a
// resume, when no foreground event fires on its own, and by the poll
// fallback. It is safe to call from any thread.
func ReadForeground() (ForegroundInfo, bool) {
	return readForegroundWindow()
}
