//go:build windows

package audio

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"syscall"
	"unsafe"
)

// New returns the controller for this system.
func New() Controller { return coreAudio{} }

// coreAudio uses the Windows Core Audio API: IMMDeviceEnumerator finds the
// default output device and IAudioEndpointVolume reads and sets its master
// volume and mute, the same control as the taskbar's volume slider. The COM
// interfaces are called through their vtables with syscall.SyscallN, so no
// cgo and no third-party package is needed.
type coreAudio struct{}

var (
	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// mmdeviceapi.h and endpointvolume.h.
	clsidMMDeviceEnumerator = guid{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = guid{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioEndpointVolume = guid{0x5CDF2C82, 0x841E, 0x4546, [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}
)

const (
	coinitMultithreaded = 0x0
	clsctxAll           = 0x17
	eRender             = 0
	eMultimedia         = 1
	rpcEChangedMode     = 0x80010106
	eNotFound           = 0x80070490

	// Vtable slots: IUnknown has 0-2.
	slotRelease                    = 2
	slotGetDefaultAudioEndpoint    = 4  // IMMDeviceEnumerator
	slotActivate                   = 3  // IMMDevice
	slotSetMasterVolumeLevelScalar = 7  // IAudioEndpointVolume
	slotGetMasterVolumeLevelScalar = 9  // IAudioEndpointVolume
	slotSetMute                    = 14 // IAudioEndpointVolume
	slotGetMute                    = 15 // IAudioEndpointVolume
)

// comObject is a COM interface pointer: its first word points to the vtable.
type comObject struct {
	vtbl *[32]uintptr
}

func (o *comObject) release() {
	syscall.SyscallN(o.vtbl[slotRelease], uintptr(unsafe.Pointer(o)))
}

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func hrError(call string, hr uintptr) error {
	if uint32(hr) == eNotFound {
		return errors.New("no audio output device is active")
	}
	return fmt.Errorf("%s failed: HRESULT 0x%08X", call, uint32(hr))
}

// withVolume opens the default output device's IAudioEndpointVolume on a
// locked OS thread, runs fn and releases everything.
func withVolume(fn func(volume *comObject) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	switch {
	case !failed(hr):
		defer procCoUninitialize.Call()
	case uint32(hr) != rpcEChangedMode:
		return hrError("CoInitializeEx", hr)
	}

	var enumerator *comObject
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)))
	if failed(hr) || enumerator == nil {
		return hrError("CoCreateInstance(MMDeviceEnumerator)", hr)
	}
	defer enumerator.release()

	var device *comObject
	hr, _, _ = syscall.SyscallN(enumerator.vtbl[slotGetDefaultAudioEndpoint],
		uintptr(unsafe.Pointer(enumerator)),
		eRender,
		eMultimedia,
		uintptr(unsafe.Pointer(&device)))
	if failed(hr) || device == nil {
		return hrError("GetDefaultAudioEndpoint", hr)
	}
	defer device.release()

	var volume *comObject
	hr, _, _ = syscall.SyscallN(device.vtbl[slotActivate],
		uintptr(unsafe.Pointer(device)),
		uintptr(unsafe.Pointer(&iidIAudioEndpointVolume)),
		clsctxAll,
		0,
		uintptr(unsafe.Pointer(&volume)))
	if failed(hr) || volume == nil {
		return hrError("IMMDevice::Activate(IAudioEndpointVolume)", hr)
	}
	defer volume.release()

	return fn(volume)
}

func readState(volume *comObject) (State, error) {
	var level float32
	hr, _, _ := syscall.SyscallN(volume.vtbl[slotGetMasterVolumeLevelScalar],
		uintptr(unsafe.Pointer(volume)),
		uintptr(unsafe.Pointer(&level)))
	if failed(hr) {
		return State{}, hrError("GetMasterVolumeLevelScalar", hr)
	}
	var muted int32
	hr, _, _ = syscall.SyscallN(volume.vtbl[slotGetMute],
		uintptr(unsafe.Pointer(volume)),
		uintptr(unsafe.Pointer(&muted)))
	if failed(hr) {
		return State{}, hrError("GetMute", hr)
	}
	percent := int(math.Round(float64(level) * 100))
	return State{Available: true, Percent: max(0, min(100, percent)), Muted: muted != 0}, nil
}

func (coreAudio) Status() State {
	var state State
	err := withVolume(func(volume *comObject) error {
		var err error
		state, err = readState(volume)
		return err
	})
	if err != nil {
		return unavailable(err)
	}
	return state
}

func (coreAudio) SetVolume(percent int) error {
	if !ValidPercent(percent) {
		return errPercent(percent)
	}
	return withVolume(func(volume *comObject) error {
		// The float travels in XMM1: SyscallN copies the first four
		// arguments into both the integer and the XMM registers, as the
		// Windows x64 calling convention expects for float arguments.
		level := math.Float32bits(float32(percent) / 100)
		hr, _, _ := syscall.SyscallN(volume.vtbl[slotSetMasterVolumeLevelScalar],
			uintptr(unsafe.Pointer(volume)),
			uintptr(level),
			0)
		if failed(hr) {
			return hrError("SetMasterVolumeLevelScalar", hr)
		}
		return nil
	})
}

func (coreAudio) ToggleMute() error {
	return withVolume(func(volume *comObject) error {
		state, err := readState(volume)
		if err != nil {
			return err
		}
		mute := uintptr(1)
		if state.Muted {
			mute = 0
		}
		hr, _, _ := syscall.SyscallN(volume.vtbl[slotSetMute],
			uintptr(unsafe.Pointer(volume)),
			mute,
			0)
		if failed(hr) {
			return hrError("SetMute", hr)
		}
		return nil
	})
}

func (coreAudio) Check() (string, error) {
	err := withVolume(func(volume *comObject) error {
		_, err := readState(volume)
		return err
	})
	if err != nil {
		return "", err
	}
	return "Windows Core Audio, default output device", nil
}
