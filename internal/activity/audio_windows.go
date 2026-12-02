//go:build windows

// Audio activity detection via Core Audio (WASAPI).
//
// Answers one question: is any application currently rendering sound, and
// which process owns it. This is the evidence that stops a two-hour film
// from being logged as idle — but only for media belonging to what is on
// screen; background music never holds the session open (the fusion engine
// enforces that; this file only reports facts).
//
// Only session state and peak meter values are read. No audio content is
// captured, no microphone is touched. Every failure answers "no audio" and
// leaves the rest of detection unaffected: a machine with sound disabled
// degrades to input-only evidence.
//
// COM interfaces are walked through hand-written vtable offsets because the
// pure-Go stack has no WASAPI bindings. Each call below comments its slot
// in the interface's documented method order (after IUnknown's three).
package activity

import (
	"syscall"
	"unsafe"
)

var ole32 = syscall.NewLazyDLL("ole32.dll")

var (
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
)

const (
	coinitApartmentThreaded = 0x0
	clsctxAll               = 23 // CLSCTX_ALL
	eRender                 = 0
	eMultimedia             = 1
	audioSessionStateActive = 1
)

// guid mirrors the Win32 GUID layout.
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// CLSID_MMDeviceEnumerator {BCDE0395-E52F-467C-8E3D-C4579291692E}
var clsidDeviceEnumerator = guid{
	Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C,
	Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E},
}

// IID_IMMDeviceEnumerator {A95664D2-9614-4F35-A746-DE8DB63617E6}
var iidMMDeviceEnumerator = guid{
	Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35,
	Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6},
}

// IID_IAudioSessionManager2 {77AA99A0-1BD6-484F-8BC7-2C654C9A9B6F}
var iidAudioSessionManager2 = guid{
	Data1: 0x77AA99A0, Data2: 0x1BD6, Data3: 0x484F,
	Data4: [8]byte{0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F},
}

// IID_IAudioSessionControl2 {bfb7ff88-7239-4fc9-8fa2-07c950be9c6d}
var iidAudioSessionControl2 = guid{
	Data1: 0xBFB7FF88, Data2: 0x7239, Data3: 0x4FC9,
	Data4: [8]byte{0x8F, 0xA2, 0x07, 0xC9, 0x50, 0xBE, 0x9C, 0x6D},
}

// IID_IAudioMeterInformation {C02216F6-63C5-4046-9C75-9933DED73C84}
var iidAudioMeterInformation = guid{
	Data1: 0xC02216F6, Data2: 0x63C5, Data3: 0x4046,
	Data4: [8]byte{0x9C, 0x75, 0x99, 0x33, 0xDE, 0xD7, 0x3C, 0x84},
}

// vt returns the vtable of a COM object; slot(n) its n-th method pointer.
func vt(obj uintptr) func(int) uintptr {
	methods := *(*uintptr)(unsafe.Pointer(obj))
	return func(slot int) uintptr {
		return *(*uintptr)(unsafe.Pointer(methods + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	}
}

func comCall(fn uintptr, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(fn, args...)
	return r
}

// IUnknown: QueryInterface=0 AddRef=1 Release=2.
func comRelease(obj uintptr) {
	comCall(vt(obj)(2), obj)
}

func comQueryInterface(obj uintptr, iid *guid) (uintptr, bool) {
	var out uintptr
	hr := comCall(vt(obj)(0), obj, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if hr != 0 {
		return 0, false
	}
	return out, true
}

// AudioActivity reports whether sound is currently rendering and, when it
// can be attributed, which process owns it.
type AudioActivity struct {
	Active      bool
	SourcePID   uint32
	SourceExe   string
	PeakPercent float32
}

// audioSession summarizes one WASAPI session relevant to the query.
type audioSession struct {
	PID  uint32
	Peak float32
}

// readAudioActivity enumerates render sessions on the default multimedia
// endpoint and reports the loudest active one. The poll loop calls this
// from one goroutine, so a per-thread MTA apartment is initialized once
// and reused.
func readAudioActivity() AudioActivity {
	hr, _, _ := procCoInitializeEx.Call(0, uintptr(coinitApartmentThreaded))
	owned := hr == 0 || hr == 1 // S_OK or S_FALSE: balanced with CoUninitialize
	if owned {
		defer procCoUninitialize.Call()
	}

	session, err := queryActiveRenderSession()
	if err != nil || session == nil {
		return AudioActivity{}
	}

	exe := processImagePath(session.PID)
	return AudioActivity{
		Active:      true,
		SourcePID:   session.PID,
		SourceExe:   exe,
		PeakPercent: session.Peak * 100,
	}
}

// ReadAudioActivity is the exported audio probe. Safe from any thread: COM
// apartment is initialized per call on the calling goroutine's thread.
func ReadAudioActivity() AudioActivity {
	return readAudioActivity()
}

// queryActiveRenderSession walks the session enumerator and returns the
// loudest active session. Any COM error means "no audio": the caller sees
// an empty AudioActivity and detection degrades to input-only evidence.
func queryActiveRenderSession() (*audioSession, error) {
	enumerator, err := coCreateInstance(&clsidDeviceEnumerator, &iidMMDeviceEnumerator)
	if err != nil {
		return nil, err
	}
	defer comRelease(enumerator)

	device, err := enumGetDefaultAudioEndpoint(enumerator)
	if err != nil {
		return nil, err
	}
	defer comRelease(device)

	manager, err := deviceActivate(device)
	if err != nil {
		return nil, err
	}
	defer comRelease(manager)

	sessionEnum, err := mgrGetSessionEnumerator(manager)
	if err != nil {
		return nil, err
	}
	defer comRelease(sessionEnum)

	count, err := sessEnumGetCount(sessionEnum)
	if err != nil {
		return nil, err
	}

	var best *audioSession
	for i := 0; i < count; i++ {
		control, err := sessEnumGetSession(sessionEnum, i)
		if err != nil {
			continue
		}

		// Expired and inactive sessions linger in the enumerator long after
		// the sound stopped, so state is checked as well as ownership.
		control2, ok := comQueryInterface(control, &iidAudioSessionControl2)
		if !ok {
			comRelease(control)
			continue
		}
		state, stateErr := control2GetState(control2)
		pid, pidErr := control2GetPID(control2)
		comRelease(control2)

		if stateErr != nil || state != audioSessionStateActive || pidErr != nil || pid == 0 {
			comRelease(control)
			continue
		}

		s := &audioSession{PID: pid}

		// Peak meter is optional; a session without one still counts as
		// active at full credit.
		if meter, ok := comQueryInterface(control, &iidAudioMeterInformation); ok {
			if peak, merr := meterGetPeak(meter); merr == nil {
				s.Peak = peak
			}
			comRelease(meter)
		}

		if best == nil || s.Peak > best.Peak {
			best = s
		}
		comRelease(control)
	}
	return best, nil
}

// --- Interface wrappers ---
// Slot numbers follow each interface's documented method order, offset by
// the three IUnknown methods.

// coCreateInstance creates a COM object; slot-independent (ole32 export).
func coCreateInstance(clsid, iid *guid) (uintptr, error) {
	var out uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(clsid)),
		0,
		uintptr(clsctxAll),
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&out)),
	)
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return out, nil
}

// IMMDeviceEnumerator: GetDefaultAudioEndpoint = slot 4
// (QueryInterface, AddRef, Release, EnumAudioEndpoints, GetDefaultAudioEndpoint, GetDevice, Register..., Unregister...)
func enumGetDefaultAudioEndpoint(enumerator uintptr) (uintptr, error) {
	var device uintptr
	hr := comCall(vt(enumerator)(4), enumerator, uintptr(eRender), uintptr(eMultimedia), uintptr(unsafe.Pointer(&device)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return device, nil
}

// IMMDevice: Activate = slot 3
func deviceActivate(device uintptr) (uintptr, error) {
	var manager uintptr
	hr := comCall(vt(device)(3), device, uintptr(unsafe.Pointer(&iidAudioSessionManager2)), uintptr(clsctxAll), 0, uintptr(unsafe.Pointer(&manager)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return manager, nil
}

// IAudioSessionManager2: GetSessionEnumerator = slot 5
// (QI, AddRef, Release, GetAudioSessionControl, GetSimpleAudioVolume, GetSessionEnumerator)
func mgrGetSessionEnumerator(manager uintptr) (uintptr, error) {
	var se uintptr
	hr := comCall(vt(manager)(5), manager, uintptr(unsafe.Pointer(&se)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return se, nil
}

// IAudioSessionEnumerator: GetCount = slot 3, GetSession = slot 4
func sessEnumGetCount(se uintptr) (int, error) {
	var count int32
	hr := comCall(vt(se)(3), se, uintptr(unsafe.Pointer(&count)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return int(count), nil
}

func sessEnumGetSession(se uintptr, i int) (uintptr, error) {
	var control uintptr
	hr := comCall(vt(se)(4), se, uintptr(i), uintptr(unsafe.Pointer(&control)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return control, nil
}

// IAudioSessionControl2: GetState = slot 4, GetProcessID = slot 7
// (QI, AddRef, Release, GetDisplayName, GetState, SetDisplayName, GetIconPath, GetProcessID, ...)
func control2GetState(control2 uintptr) (uint32, error) {
	var state uint32
	hr := comCall(vt(control2)(4), control2, uintptr(unsafe.Pointer(&state)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return state, nil
}

func control2GetPID(control2 uintptr) (uint32, error) {
	var pid uint32
	hr := comCall(vt(control2)(7), control2, uintptr(unsafe.Pointer(&pid)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return pid, nil
}

// IAudioMeterInformation: GetPeakValue = slot 3
// (QI, AddRef, Release, GetPeakValue, GetMeteringChannelCount, ...)
func meterGetPeak(meter uintptr) (float32, error) {
	var peak float32
	hr := comCall(vt(meter)(3), meter, uintptr(unsafe.Pointer(&peak)))
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return peak, nil
}
