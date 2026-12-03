//go:build windows

// The one thread that talks to Windows about what is happening.
//
// It owns a hidden popup window, WinEvent hooks, session and power
// notifications, and the message loop all of them need. Everything it learns
// leaves through a channel; nothing is decided here. The window is deliberately
// not message-only: HWND_MESSAGE windows receive no broadcasts, so
// WM_POWERBROADCAST and WM_ENDSESSION would never arrive.
package activity

import (
	"sync"
	"syscall"
	"unsafe"
)

var (
	procSetWinEventHook   = user32.NewProc("SetWinEventHook")
	procUnhookWinEvent    = user32.NewProc("UnhookWinEvent")
	procRegisterClassW    = user32.NewProc("RegisterClassW")
	procCreateWindowExW   = user32.NewProc("CreateWindowExW")
	procDestroyWindow     = user32.NewProc("DestroyWindow")
	procDefWindowProcW    = user32.NewProc("DefWindowProcW")
	procGetMessageW       = user32.NewProc("GetMessageW")
	procTranslateMessage  = user32.NewProc("TranslateMessage")
	procDispatchMessageW  = user32.NewProc("DispatchMessageW")
	procPostQuitMessage   = user32.NewProc("PostQuitMessage")
	procGetModuleHandleW  = kernel32Lib.NewProc("GetModuleHandleW")
	procGetCurrentThreadId = kernel32Lib.NewProc("GetCurrentThreadId")
	procPostThreadMessageW = user32.NewProc("PostThreadMessageW")

	wtsapi32                            = syscall.NewLazyDLL("wtsapi32.dll")
	procWTSRegisterSessionNotification  = wtsapi32.NewProc("WTSRegisterSessionNotification")
	procWTSUnRegisterSessionNotification = wtsapi32.NewProc("WTSUnRegisterSessionNotification")

	user32RegisterPowerSetting = user32.NewProc("RegisterPowerSettingNotification")
	user32UnregisterPowerSetting = user32.NewProc("UnregisterPowerSettingNotification")
)

const (
	eventSystemForeground = 0x0003
	wineventOutOfContext  = 0x0000
	wineventSkipOwnProcess = 0x0002

	objidWindow = 0x0000
	childidSelf = 0

	wmPowerBroadcast    = 0x0218
	pbtApmSuspend       = 0x0004
	pbtApmResumeAutomatic = 0x0012
	pbtApmResumeSuspend = 0x0010

	wmWtsSessionChange  = 0x0311
	wtsSessionLock      = 0x7
	wtsSessionUnlock    = 0x8
	wtsSessionLogoff    = 0x9
	notifyForThisSession = 0

	wmEndSession = 0x0016
	wmQuit       = 0x0012
	wmApp        = 0x8000

	wmPumpStop = wmApp + 1

	// MonitorOn/MonitorOff are the values carried in KindMonitor events.
	MonitorOff = 0
	MonitorOn  = 1
)

// Event is what the pump reports to consumers.
type Event struct {
	Kind        EventKind
	At          int64 // unix nanoseconds, stamped at the source
	Foreground  ForegroundInfo
	PowerSetting int // MonitorOff/MonitorOn, only for KindMonitor
}

type EventKind int

const (
	KindForeground EventKind = iota
	KindSuspend
	KindResume
	KindLock
	KindUnlock
	KindLogoff
	KindEndSession
	KindMonitor
)

// Pump runs the Windows message loop on its own OS thread and forwards
// foreground, session and power events to its channel.
type Pump struct {
	events chan Event

	startedOnce sync.Once
	started     chan struct{} // closed when the message loop is running

	stopOnce sync.Once
	stopped  chan struct{} // closed when the message loop has exited

	threadID uintptr // set once the loop thread has registered itself
}

// StartPump launches the pump thread and waits until the message loop is
// running. The returned Pump's Events channel is never closed; consumers
// should Stop before process exit.
func StartPump(buffer int) (*Pump, error) {
	p := &Pump{
		events:  make(chan Event, buffer),
		started: make(chan struct{}),
		stopped: make(chan struct{}),
	}
	if err := p.start(); err != nil {
		return nil, err
	}
	return p, nil
}

// Events receives pump events. Senders never block the hook callback: the
// channel has a buffer and a full channel drops the event (the low-frequency
// poller compensates).
func (p *Pump) Events() <-chan Event {
	return p.events
}

// Stop posts WM_PUMP_STOP to the pump thread and waits for the loop to exit.
func (p *Pump) Stop() {
	p.stopOnce.Do(func() {
		if tid := p.threadID; tid != 0 {
			procPostThreadMessageW.Call(tid, uintptr(wmPumpStop), 0, 0)
		}
		<-p.stopped
	})
}

// pumpState is what the hook callback and wnd_proc reach through. There is
// exactly one pump thread, and both run inside its GetMessage dispatch, so an
// unsynchronized pointer is safe.
type pumpState struct {
	pump  *Pump
	hwnd  uintptr
	power bool // power-setting notification registered
}

var currentPump *pumpState

// windowClassOnce registers the pump window class once per process.
var windowClassOnce sync.Once

func (p *Pump) start() error {
	started := make(chan error, 1)
	go func() {
		runtimeLockOSThread()
		defer runtimeUnlockOSThread()
		defer close(p.stopped)

		if err := runPump(p); err != nil {
			started <- err
			return
		}
	}()

	// Wait for setup to succeed, or fail fast.
	select {
	case err := <-started:
		return err
	case <-p.started:
		return nil
	}
}

func runPump(p *Pump) error {
	tid, _, _ := procGetCurrentThreadId.Call()
	p.threadID = tid

	windowClassOnce.Do(registerPumpClass)

	instance, _, _ := procGetModuleHandleW.Call(0)
	if instance == 0 {
		return syscall.GetLastError()
	}

	classNamePtr, err := syscall.UTF16PtrFromString("StandReminderActivityPump")
	if err != nil {
		return err
	}
	titlePtr, err := syscall.UTF16PtrFromString("Stand Reminder Activity")
	if err != nil {
		return err
	}

	// WS_EX_TOOLWINDOW with no WS_VISIBLE keeps it out of the taskbar and
	// Alt-Tab; WS_POPUP without a parent makes it receive broadcasts.
	const (
		wsExToolwindow = 0x80
		wsPopup        = 0x80000000
	)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExToolwindow),
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsPopup),
		0, 0, 0, 0,
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		return syscall.GetLastError()
	}

	currentPump = &pumpState{pump: p, hwnd: hwnd}

	// Foreground switches, delivered out of context, skipping our own process.
	hook, _, _ := procSetWinEventHook.Call(
		uintptr(eventSystemForeground), uintptr(eventSystemForeground),
		0, syscall.NewCallback(winEventCallback),
		0, 0, uintptr(wineventOutOfContext|wineventSkipOwnProcess),
	)

	if ret, _, _ := procWTSRegisterSessionNotification.Call(hwnd, uintptr(notifyForThisSession)); ret != 0 {
		// Session notifications registered; keep them registered until stop.
		defer procWTSUnRegisterSessionNotification.Call(hwnd)
	}

	// Monitor on/off via power-setting notification.
	if ps, _, _ := user32RegisterPowerSetting.Call(
		hwnd, uintptr(unsafe.Pointer(&monitorPowerGUID)), 0); ps != 0 {
		currentPump.power = true
		defer func() {
			user32UnregisterPowerSetting.Call(ps)
		}()
	}

	sendEvent(p, Event{Kind: KindForeground, Foreground: currentForeground()})

	// Signal the starter that setup succeeded.
	p.startedOnce.Do(func() { close(p.started) })

	var msg msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(
			uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		// GetMessage returns -1 on error, 0 on WM_QUIT.
		if int32(ret) <= 0 || msg.Message == wmQuit {
			break
		}
		if msg.Message == wmPumpStop {
			procPostQuitMessage.Call(0)
			continue
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	currentPump = nil
	if hook != 0 {
		procUnhookWinEvent.Call(hook)
	}
	procDestroyWindow.Call(hwnd)
	return nil
}

// winEventCallback is invoked for desktop-wide foreground events; the cheap
// tests come first, and only a top-level window's own event proceeds.
func winEventCallback(_ uintptr, event uint32, hwnd uintptr, idObject int32, idChild int32, _ uint32, _ uint32) uintptr {
	if idObject != objidWindow || idChild != childidSelf {
		return 0
	}
	if event == eventSystemForeground {
		info, ok := readForegroundWindow()
		if ok {
			sendEvent(currentPump.pump, Event{Kind: KindForeground, Foreground: info})
		}
	}
	return 0
}

func sendEvent(p *Pump, ev Event) {
	if p == nil {
		return
	}
	ev.At = nowUnixNano()
	select {
	case p.events <- ev:
	default:
		// Consumer is slow; drop rather than stall the message loop. The
		// poller fallback re-reads the foreground window within a second.
	}
}
func wndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	state := currentPump
	switch msg {
	case wmPowerBroadcast:
		if state != nil {
			switch wparam {
			case uintptr(pbtApmSuspend):
				sendEvent(state.pump, Event{Kind: KindSuspend})
			case uintptr(pbtApmResumeAutomatic), uintptr(pbtApmResumeSuspend):
				sendEvent(state.pump, Event{Kind: KindResume})
			case uintptr(pbtPowerSettingChange):
				if lparam != 0 {
					// lparam points to a POWERBROADCAST_SETTING owned by
					// Windows and valid for the duration of this call; the
					// conversion is unavoidable and vet's uintptr warning is
					// a known false positive for callback parameters.
					setting := (*powerBroadcastSetting)(unsafe.Pointer(lparam)) //nolint:govet
					if setting.PowerSetting == monitorPowerGUID && setting.DataLength >= 4 {
						on := *(*uint32)(unsafe.Pointer(&setting.Data[0])) != 0
						ev := Event{Kind: KindMonitor}
						if on {
							ev.PowerSetting = MonitorOn
						} else {
							ev.PowerSetting = MonitorOff
						}
						sendEvent(statePump(), ev)
					}
				}
			}
		}
		return 1

	case wmWtsSessionChange:
		if state != nil {
			switch wparam {
			case uintptr(wtsSessionLock), uintptr(wtsSessionLogoff):
				kind := KindLock
				if wparam == uintptr(wtsSessionLogoff) {
					kind = KindLogoff
				}
				sendEvent(state.pump, Event{Kind: kind})
			case uintptr(wtsSessionUnlock):
				sendEvent(state.pump, Event{Kind: KindUnlock})
			}
		}
		return 0

	case wmEndSession:
		if state != nil && wparam != 0 {
			sendEvent(state.pump, Event{Kind: KindEndSession})
			procPostQuitMessage.Call(0)
		}
		return 0

	default:
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
		return ret
	}
}

// statePump returns the current pump, guarding against teardown races.
func statePump() *Pump {
	if currentPump == nil {
		return nil
	}
	return currentPump.pump
}

func registerPumpClass() {
	name := mustUTF16("StandReminderActivityPump")
	wc := wndClass{
		lpfnWndProc:   syscall.NewCallback(wndProc),
		lpszClassName: uintptr(unsafe.Pointer(&name[0])),
	}
	instance, _, _ := procGetModuleHandleW.Call(0)
	wc.hInstance = instance
	procRegisterClassW.Call(uintptr(unsafe.Pointer(&wc)))
}

func mustUTF16(s string) []uint16 {
	ptr, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	// Keep the slice alive; the pointer alone does not own the backing array.
	return utf16SliceOf(ptr)
}

func currentForeground() ForegroundInfo {
	info, ok := readForegroundWindow()
	if !ok {
		return ForegroundInfo{}
	}
	return info
}

func nowUnixNano() int64 {
	return timeNowUnixNano()
}
