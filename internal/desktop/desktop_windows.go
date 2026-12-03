//go:build windows

// Package desktop hosts the local control center in a native WebView2 window.
package desktop

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

var (
	mu      sync.Mutex
	current *Window
	hosts   sync.Map // HWND to its owner-thread host

	user32              = windows.NewLazySystemDLL("user32.dll")
	registerClass       = user32.NewProc("RegisterClassExW")
	createWindow        = user32.NewProc("CreateWindowExW")
	defWindowProc       = user32.NewProc("DefWindowProcW")
	destroyWindow       = user32.NewProc("DestroyWindow")
	getMessage          = user32.NewProc("GetMessageW")
	translateMessage    = user32.NewProc("TranslateMessage")
	dispatchMessage     = user32.NewProc("DispatchMessageW")
	postMessage         = user32.NewProc("PostMessageW")
	postQuitMessage     = user32.NewProc("PostQuitMessage")
	loadCursor          = user32.NewProc("LoadCursorW")
	getSystemMetrics    = user32.NewProc("GetSystemMetrics")
	showWindow          = user32.NewProc("ShowWindow")
	isIconic            = user32.NewProc("IsIconic")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")

	className = windows.StringToUTF16Ptr("StandReminderControlCenter")
)

const (
	wmDestroy    = 0x0002
	wmMove       = 0x0003
	wmSize       = 0x0005
	wmActivate   = 0x0006
	wmClose      = 0x0010
	wmMoving     = 0x0216
	wmRaise      = 0x8001 // WM_APP + 1
	swShow       = 5
	swRestore    = 9
	wsOverlapped = 0x00CF0000 // WS_OVERLAPPEDWINDOW
	idcArrow     = 32512
	windowWidth  = 1100
	windowHeight = 820
)

type winMessage struct {
	hwnd           uintptr
	message        uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type windowClass struct {
	size, style          uint32
	wndProc              uintptr
	classExtra, wndExtra int32
	instance             windows.Handle
	icon, cursor, brush  uintptr
	menuName, className  *uint16
	smallIcon            uintptr
}

// Window tracks one open-to-close lifecycle of the control center.
type Window struct {
	ready chan struct{}
	done  chan struct{}
	err   error // published by closing ready

	hwnd    uintptr // guarded by mu, published when initialization finishes
	closing bool    // guarded by mu
}

type host struct {
	window   *Window
	view     *edge.Chromium
	embedded bool
}

// Open starts the control center or requests activation of its existing window.
// All WebView2 calls run on the window's dedicated STA thread.
func Open(url string) *Window {
	mu.Lock()
	defer mu.Unlock()

	if w := current; w != nil && !w.closing {
		if w.hwnd != 0 {
			postMessage.Call(w.hwnd, wmRaise, 0, 0)
		}
		return w
	}

	previous := current
	w := &Window{ready: make(chan struct{}), done: make(chan struct{})}
	current = w
	go w.run(url, previous)
	return w
}

// WaitReady waits for the native window and its WebView2 controller to initialize.
func (w *Window) WaitReady(ctx context.Context) error {
	select {
	case <-w.ready:
		return w.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close requests closure and returns a channel that closes after thread cleanup.
func (w *Window) Close() <-chan struct{} {
	mu.Lock()
	defer mu.Unlock()
	if !w.closing {
		w.closing = true
		if w.hwnd != 0 {
			postMessage.Call(w.hwnd, wmClose, 0, 0)
		}
	}
	return w.done
}

func (w *Window) run(url string, previous *Window) {
	if previous != nil {
		<-previous.done
	}
	err := w.runOnThread(url)

	mu.Lock()
	defer mu.Unlock()
	w.closing = true
	w.hwnd = 0
	if current == w {
		current = nil
	}
	if err != nil {
		w.err = err
		close(w.ready)
	}
	close(w.done)
}

var registerHostClass = sync.OnceValues(func() (windows.Handle, error) {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &instance); err != nil {
		return 0, err
	}
	cursor, _, _ := loadCursor.Call(0, idcArrow)
	wc := windowClass{
		size:      uint32(unsafe.Sizeof(windowClass{})),
		wndProc:   windows.NewCallback(windowProc),
		instance:  instance,
		cursor:    cursor,
		className: className,
	}
	if atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return 0, fmt.Errorf("register control center window class: %w", err)
	}
	return instance, nil
})

func (w *Window) runOnThread(url string) error {
	mu.Lock()
	closing := w.closing
	mu.Unlock()
	if closing {
		return context.Canceled
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// x/sys reports S_FALSE as an error, but it is a successful initialization.
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(windows.S_FALSE) {
		return fmt.Errorf("initialize WebView2 STA: %w", err)
	}
	defer windows.CoUninitialize()

	version, err := webviewloader.GetInstalledVersion()
	if err != nil {
		return fmt.Errorf("check WebView2 runtime: %w", err)
	}
	if version == "" {
		return fmt.Errorf("WebView2 runtime is missing")
	}

	instance, err := registerHostClass()
	if err != nil {
		return err
	}
	width, _, _ := getSystemMetrics.Call(0)  // SM_CXSCREEN
	height, _, _ := getSystemMetrics.Call(1) // SM_CYSCREEN
	title := windows.StringToUTF16Ptr("Stand Reminder")
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
		wsOverlapped, uintptr(max(0, (int(width)-windowWidth)/2)), uintptr(max(0, (int(height)-windowHeight)/2)),
		windowWidth, windowHeight, 0, 0, uintptr(instance), 0)
	if hwnd == 0 {
		return fmt.Errorf("create control center window: %w", err)
	}

	h := &host{window: w, view: edge.NewChromium()}
	hosts.Store(hwnd, h)
	defer func() {
		if _, exists := hosts.Load(hwnd); exists {
			destroyWindow.Call(hwnd)
		}
	}()

	// Create the controller against a visible parent, as in the WebView2
	// host example. Embed pumps messages, so defer WM_CLOSE until it returns.
	showWindow.Call(hwnd, swShow)
	h.view.SetPermission(edge.CoreWebView2PermissionKindClipboardRead, edge.CoreWebView2PermissionStateAllow)
	if !h.view.Embed(hwnd) {
		return fmt.Errorf("embed WebView2 controller")
	}
	h.embedded = true
	if settings, err := h.view.GetSettings(); err == nil {
		_ = settings.PutAreDefaultContextMenusEnabled(false)
		_ = settings.PutAreDevToolsEnabled(false)
	}
	mu.Lock()
	closing = w.closing
	if !closing {
		w.hwnd = hwnd
	}
	mu.Unlock()
	if closing {
		return context.Canceled
	}

	// ShowWindow controls the HWND, not the controller's drawing surface.
	// Size and show that surface before the first navigation.
	h.view.Resize()
	if err := h.view.Show(); err != nil {
		log.Printf("showing WebView2 controller: %v", err)
	}
	h.view.Navigate(url)
	setForegroundWindow.Call(hwnd)
	close(w.ready)

	var msg winMessage
	for {
		result, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(result) {
		case -1:
			log.Printf("control center message loop: %v", err)
			return nil
		case 0:
			return nil
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func windowProc(hwnd, message, wParam, lParam uintptr) uintptr {
	value, ok := hosts.Load(hwnd)
	if !ok {
		result, _, _ := defWindowProc.Call(hwnd, message, wParam, lParam)
		return result
	}
	h := value.(*host)
	switch message {
	case wmMove, wmMoving:
		_ = h.view.NotifyParentWindowPositionChanged()
	case wmSize:
		h.view.Resize()
	case wmActivate:
		if uint16(wParam) != 0 {
			h.view.Focus()
		}
	case wmRaise:
		if !h.embedded {
			return 0
		}
		if minimized, _, _ := isIconic.Call(hwnd); minimized != 0 {
			showWindow.Call(hwnd, swRestore)
		}
		setForegroundWindow.Call(hwnd)
		return 0
	case wmClose:
		mu.Lock()
		h.window.closing = true
		mu.Unlock()
		if h.embedded {
			destroyWindow.Call(hwnd)
		}
		return 0
	case wmDestroy:
		mu.Lock()
		h.window.closing = true
		h.window.hwnd = 0
		mu.Unlock()
		hosts.Delete(hwnd)
		postQuitMessage.Call(0)
		return 0
	}
	result, _, _ := defWindowProc.Call(hwnd, message, wParam, lParam)
	return result
}
