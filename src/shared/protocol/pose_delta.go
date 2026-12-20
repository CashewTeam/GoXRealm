package protocol

import (
	"bytes"
	"encoding/binary"
	"time"
)

// PoseEncoder belongs to a single WebSocket writer. Encode only after the
// latest-frame queue, so the baseline is always a frame sent on this link.
type PoseEncoder struct {
	base     []byte
	sequence uint32
	sent     time.Time
}

func (e *PoseEncoder) Encode(frame []byte, now time.Time) []byte {
	h, payload, err := DecodeBinaryFrame(frame)
	if err != nil || h.MsgType != MsgVMCOSC || h.Flags != FlagPackedVMC {
		// An uncompressed OSC packet may supersede an unsent keyframe in
		// the relay queue. Resume compact transmission with a fresh key.
		*e = PoseEncoder{}
		return frame
	}
	if e.base != nil && now.Sub(e.sent) < time.Second {
		if delta := poseDelta(e.base, payload, e.sequence); delta != nil {
			h.Flags |= FlagPoseDelta
			return EncodeBinaryFrame(h, delta)
		}
	}
	e.base = payload
	e.sequence = h.SeqNum
	e.sent = now
	return frame
}

// Each record either replaces the corresponding keyframe record or copies
// a run from that keyframe. A changed record count starts a new keyframe.
func poseDelta(base, current []byte, sequence uint32) []byte {
	if len(base) <= 8 || len(current) <= 8 {
		return nil
	}
	fullSize := len(current)
	out := make([]byte, 0, fullSize)
	out = binary.BigEndian.AppendUint32(out, sequence)
	out = append(out, current[:8]...)
	base, current = base[8:], current[8:]
	var run byte
	for len(current) > 0 {
		n, m := recordSize(base), recordSize(current)
		if n == 0 || m == 0 {
			return nil
		}
		if bytes.Equal(base[:n], current[:m]) {
			if run == 0 {
				out = append(out, packedRepeat, 0)
			}
			run++
			out[len(out)-1] = run
			if run == 255 {
				run = 0
			}
		} else {
			run = 0
			out = append(out, current[:m]...)
		}
		base, current = base[n:], current[m:]
	}
	if len(base) != 0 || len(out) >= fullSize {
		return nil
	}
	return out
}

type PoseDecoder struct {
	base     []byte
	sequence uint32
}

// Decode is independent of any intermediate deltas dropped by the server.
func (d *PoseDecoder) Decode(h BinaryHeader, payload []byte) ([]byte, bool) {
	switch h.Flags {
	case FlagPackedVMC:
		osc, ok := UnpackVMC(payload)
		if ok {
			d.base = payload
			d.sequence = h.SeqNum
		}
		return osc, ok
	case FlagPackedVMC | FlagPoseDelta:
		if len(payload) <= 12 || len(payload) > maxPoseBytes || d.base == nil || binary.BigEndian.Uint32(payload) != d.sequence {
			return nil, false
		}
		base := d.base[8:]
		out := make([]byte, 0, len(d.base))
		out = append(out, payload[4:12]...)
		for data := payload[12:]; len(data) > 0; {
			if data[0] == packedRepeat {
				if len(data) < 2 || data[1] == 0 {
					return nil, false
				}
				start := base
				for range data[1] {
					n := recordSize(base)
					if n == 0 {
						return nil, false
					}
					base = base[n:]
				}
				out = append(out, start[:len(start)-len(base)]...)
				data = data[2:]
			} else {
				n, m := recordSize(base), recordSize(data)
				if n == 0 || m == 0 {
					return nil, false
				}
				base = base[n:]
				out = append(out, data[:m]...)
				data = data[m:]
			}
			if len(out) > maxPoseBytes {
				return nil, false
			}
		}
		if len(base) != 0 {
			return nil, false
		}
		return UnpackVMC(out)
	}
	return nil, false
}
