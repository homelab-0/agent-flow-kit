package voice

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows' sound and voices are COM objects: tables of functions, called by their
// place in mmdeviceapi.h, endpointvolume.h, audioclient.h and sapi.h.
const (
	release                                               = 2                   // of every object
	defaultEndpoint, endpoint                             = 4, 5                // IMMDeviceEnumerator
	activate, openProperties, endpointID, property        = 3, 4, 5, 5          // IMMDevice, and IPropertyStore for the last
	masterVolume, masterMuted                             = 9, 15               // IAudioEndpointVolume
	initialize, bufferSize, padding, start, stop, service = 3, 4, 6, 10, 11, 14 // IAudioClient
	clientProperties                                      = 16                  // IAudioClient2
	audioEffects                                          = 5                   // IAudioEffectsManager
	getBuffer, releaseBuffer                              = 3, 4                // IAudioCaptureClient, IAudioRenderClient
	plays, records                                        = uintptr(0), 1       // which way a device goes
	inProcess, everywhere                                 = uintptr(1), 23      // where an object may live

	answerLimit = 5 * time.Second // for a question to Windows, and for sound to go on
	hangLimit   = time.Second     // for calls to return once nobody waits for the result
	pollEvery   = 10 * time.Millisecond
)

var (
	ole32          = windows.NewLazySystemDLL("ole32.dll")
	createInstance = ole32.NewProc("CoCreateInstance")
	clearVariant   = ole32.NewProc("PropVariantClear")

	errNothing = errors.New("Windows returned nothing")
	errHung    = errors.New("Windows' sound system does not answer")
)

// object is one of COM's. Its memory is never Go's.
type object struct{ methods *[40]uintptr }

// com is what one thread does with objects. After the first error it calls nothing any
// more. Windows uses memory of Go's only until a call returns.
type com struct {
	err  error
	held []*object
}

// call reports whether all went well so far.
//
//go:uintptrescapes
func (c *com) call(o *object, method int, args ...uintptr) bool {
	if c.err == nil {
		r, _, _ := syscall.SyscallN(o.methods[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
		c.check(r)
	}
	return c.err == nil
}

func (c *com) check(r uintptr) {
	if int32(r) < 0 {
		c.err = syscall.Errno(uint32(r))
	}
}

// get is call for a method whose last argument takes another object.
//
//go:uintptrescapes
func (c *com) get(o *object, method int, args ...uintptr) *object {
	var pin runtime.Pinner // append hides from the compiler that Windows writes to out
	defer pin.Unpin()
	out := new(*object)
	pin.Pin(out)
	c.call(o, method, append(args, uintptr(unsafe.Pointer(out)))...)
	return c.keep(*out)
}

func (c *com) create(class, kind string) *object {
	out := new(*object)
	if c.err == nil {
		r, _, _ := createInstance.Call(uintptr(unsafe.Pointer(guid(class))), 0, inProcess, uintptr(unsafe.Pointer(guid(kind))), uintptr(unsafe.Pointer(out)))
		c.check(r)
	}
	return c.keep(*out)
}

func (c *com) keep(o *object) *object {
	if c.err == nil && o == nil {
		c.err = errNothing
	}
	if c.err == nil {
		c.held = append(c.held, o)
	}
	return o
}

// free releases all but the first n objects, whatever went wrong.
func (c *com) free(n int) {
	for _, o := range slices.Backward(c.held[n:]) {
		(&com{}).call(o, release)
	}
	c.held = c.held[:n]
}

func guid(s string) *windows.GUID {
	g, _ := windows.GUIDFromString("{" + s + "}") // a wrong one is unknown to Windows
	return &g
}

// onThread runs f on a new thread, the only one that touches its objects. If f hangs
// in a call to Windows when ctx ends, onThread leaves the thread and returns errHung.
func onThread(ctx context.Context, f func(*com)) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // for good, so the thread ends with this goroutine
		// 1 says that it was ready already, which has to be undone too.
		if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) {
			done <- err
			return
		}
		c := &com{}
		f(c)
		c.free(0)
		windows.CoUninitialize()
		done <- c.err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(hangLimit):
		return errHung
	}
}

// device returns the one with this ID, or if that is empty, the one that programs get
// which don't ask for another.
func (c *com) device(way uintptr, id string) *object {
	all := c.create("BCDE0395-E52F-467C-8E3D-C4579291692E", "A95664D2-9614-4F35-A746-DE8DB63617E6")
	if id == "" {
		return c.get(all, defaultEndpoint, way, 0)
	}
	text, _ := windows.UTF16FromString(id) // of no device if it has a zero in it
	return c.get(all, endpoint, uintptr(unsafe.Pointer(unsafe.SliceData(text))))
}

// describe returns the ID and the name of a device.
func (c *com) describe(device *object) (found Input) {
	var text *uint16
	c.call(device, endpointID, uintptr(unsafe.Pointer(&text)))
	found.ID, found.Name = windows.UTF16PtrToString(text), "without a name"
	windows.CoTaskMemFree(unsafe.Pointer(text))
	key := struct { // PKEY_Device_FriendlyName
		windows.GUID
		number uint32
	}{*guid("A45C254E-DF1C-4EFD-8020-67D146A850E0"), 14}
	var value struct { // PROPVARIANT
		kind uint64 // and three reserved numbers
		data [2]uintptr
	}
	if c.call(c.get(device, openProperties, 0), property, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value))) {
		if uint16(value.kind) == 31 { // text. Any program can name a device, so show no terminal controls
			if name, err := clean(windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&value.data)))); err == nil {
				found.Name = name
			}
		}
		clearVariant.Call(uintptr(unsafe.Pointer(&value)))
	}
	return found
}

// waveFormat is WAVEFORMATEX for one channel of 16-bit samples.
type waveFormat struct {
	kind, channels     uint16
	rate, bytesPerSec  uint32
	block, bits, extra uint16
}

func pcm16(rate uint32) *waveFormat { return &waveFormat{1, 1, rate, 2 * rate, 2, 16, 0} }

// open gets a device ready for pcm16, which Windows converts, with room for a second.
// It never moves to another device. samples, of this kind, brings them in or takes them.
// A category other than 0 asks for the effects that the device has for that.
func (c *com) open(device *object, rate, category uint32, kind string) (client, samples *object) {
	const convert, second = 0x80000000 | 0x08000000, 10_000_000
	client = c.get(device, activate, uintptr(unsafe.Pointer(guid("726778CD-F60A-4EDA-82DE-E47610CD78AA"))), everywhere, 0)
	if category != 0 {
		c.call(client, clientProperties, uintptr(unsafe.Pointer(&[4]uint32{16, 0, category, 0})))
	}
	c.call(client, initialize, 0, convert, second, 0, uintptr(unsafe.Pointer(pcm16(rate))), 0)
	return client, c.get(client, service, uintptr(unsafe.Pointer(guid(kind))))
}

// silent reports whether a volume is muted or 0, by its methods for both.
func (c *com) silent(volume *object, level, muted int) bool {
	var loud float32
	var mute int32
	c.call(volume, level, uintptr(unsafe.Pointer(&loud)))
	c.call(volume, muted, uintptr(unsafe.Pointer(&mute)))
	return mute != 0 || loud == 0
}

// cancelsEcho reports whether Windows says that it takes the sound of the loudspeakers
// out of what this client records. Windows 10 never says so.
func (c *com) cancelsEcho(client *object) bool {
	type effect struct {
		id         windows.GUID
		canSet, on int32
	}
	var list *[256]effect
	var count uint32
	manager := c.get(client, service, uintptr(unsafe.Pointer(guid("4460B3AE-4B44-4527-8676-7548A8ACD260"))))
	if !c.call(manager, audioEffects, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count))) || list == nil {
		return false
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(list))
	echo := *guid("6F64ADBE-8211-11E2-8C70-2C27D7F001FA")
	return slices.ContainsFunc(list[:min(int(count), len(list))], func(e effect) bool { return e.id == echo && e.on == 1 })
}
