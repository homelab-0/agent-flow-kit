//go:build windows

package hw

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// displayClass is GUID_DEVCLASS_DISPLAY.
var displayClass = windows.GUID{Data1: 0x4d36e968, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}

// adapters lists the display adapters that are present, each with the
// memory size its driver wrote to its registry key.
func adapters() []Adapter {
	set, err := windows.SetupDiGetClassDevsEx(&displayClass, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil
	}
	defer set.Close()
	var out []Adapter
	for i := 0; i < 64; i++ {
		dev, err := set.EnumDeviceInfo(i)
		if err != nil {
			break
		}
		var a Adapter
		if v, err := set.DeviceRegistryProperty(dev, windows.SPDRP_DEVICEDESC); err == nil {
			a.Name, _ = v.(string)
		}
		if v, err := set.DeviceRegistryProperty(dev, windows.SPDRP_HARDWAREID); err == nil {
			switch ids := v.(type) {
			case []string:
				if len(ids) > 0 {
					a.HardwareID = ids[0]
				}
			case string:
				a.HardwareID = ids
			}
		}
		if h, err := set.OpenDevRegKey(dev, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DRV, windows.KEY_QUERY_VALUE); err == nil {
			k := registry.Key(h)
			a.Memory = regSize(k, "HardwareInformation.qwMemorySize")
			k.Close()
		}
		out = append(out, a)
	}
	return out
}

// regSize reads a size a driver stored as a QWORD or as 8 raw bytes.
func regSize(k registry.Key, name string) int64 {
	if n, _, err := k.GetIntegerValue(name); err == nil && n < 1<<62 {
		return int64(n)
	}
	if b, _, err := k.GetBinaryValue(name); err == nil && len(b) >= 8 {
		if n := binary.LittleEndian.Uint64(b); n < 1<<62 {
			return int64(n)
		}
	}
	return 0
}
