package voice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// MaxDuration caps every recording and input file.
	MaxDuration = 30 * time.Second

	sampleRate  = 16000
	bytesPerSec = sampleRate * 2
	maxPCM      = int(MaxDuration/time.Second) * bytesPerSec
	maxWAV      = maxPCM + 64<<10 // room for metadata chunks
)

// Audio is at most MaxDuration of 16 kHz mono signed 16-bit PCM.
type Audio struct{ pcm []byte }

// Duration is the length of the audio.
func (a Audio) Duration() time.Duration {
	return time.Duration(len(a.pcm)) * time.Second / bytesPerSec
}

func (a Audio) silent() bool {
	for _, b := range a.pcm {
		if b != 0 {
			return false
		}
	}
	return true
}

// WAV encodes the audio with a plain 44-byte header.
func (a Audio) WAV() []byte {
	le := binary.LittleEndian
	out := make([]byte, 0, 44+len(a.pcm))
	out = append(out, "RIFF"...)
	out = le.AppendUint32(out, uint32(36+len(a.pcm)))
	out = append(out, "WAVEfmt "...)
	out = le.AppendUint32(out, 16)
	out = le.AppendUint16(out, 1) // PCM
	out = le.AppendUint16(out, 1) // mono
	out = le.AppendUint32(out, sampleRate)
	out = le.AppendUint32(out, bytesPerSec)
	out = le.AppendUint16(out, 2)
	out = le.AppendUint16(out, 16)
	out = append(out, "data"...)
	out = le.AppendUint32(out, uint32(len(a.pcm)))
	return append(out, a.pcm...)
}

// ReadWAV accepts only the format Pilot records. Metadata is dropped, so a
// transcriber sees nothing from the file except its samples.
func ReadWAV(r io.Reader) (Audio, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(maxWAV)+1))
	if err != nil {
		return Audio{}, errors.New("could not read the WAV file")
	}
	tooLong := fmt.Errorf("the WAV file is over the %d-second limit", int(MaxDuration/time.Second))
	if len(data) > maxWAV {
		return Audio{}, tooLong
	}
	bad := errors.New("not a complete WAV file")
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return Audio{}, bad
	}
	le := binary.LittleEndian
	format := false
	for data = data[12:]; len(data) >= 8; {
		id, size := string(data[:4]), uint64(le.Uint32(data[4:]))
		data = data[8:]
		if size > uint64(len(data)) {
			return Audio{}, bad
		}
		body := data[:size]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return Audio{}, bad
			}
			if le.Uint16(body) != 1 || le.Uint16(body[2:]) != 1 || le.Uint32(body[4:]) != sampleRate || le.Uint16(body[14:]) != 16 {
				return Audio{}, errors.New("the WAV file must be 16 kHz mono 16-bit PCM")
			}
			format = true
		case "data":
			if !format || size == 0 || size%2 != 0 {
				return Audio{}, bad
			}
			if size > uint64(maxPCM) {
				return Audio{}, tooLong
			}
			return Audio{pcm: body}, nil
		}
		// Chunks are padded to an even length.
		data = data[min(size+size%2, uint64(len(data))):]
	}
	return Audio{}, bad
}
