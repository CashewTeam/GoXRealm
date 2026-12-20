package protocol

import (
	"bytes"
	"encoding/binary"
	"math"
)

// One independent bundle per pose. Keep the OSC timetag, positions, expressions
// and unknown extension messages. Only canonical bone rotations are quantized.
const (
	packedPosition = 0x80
	packedIdentity = 0x40
	packedRaw      = 0xff
	maxPoseBytes   = 64 << 10
)

var bonePrefix = append(encodeOSCString("/VMC/Ext/Bone/Pos"), encodeOSCString(",sfffffff")...)

// The name, OSC signature and message size for each canonical bone never change.
var boneMessages = func() [HumanBoneCount][]byte {
	var templates [HumanBoneCount][]byte
	for i := range templates {
		templates[i] = encodeOSCBonePos(HumanBoneID(i), [3]float32{}, [4]float32{0, 0, 0, 1})
	}
	return templates
}()

func PackVMC(osc []byte) ([]byte, bool) {
	if len(osc) < 16 || len(osc) > maxPoseBytes || !bytes.HasPrefix(osc, oscBundleHeader) {
		return nil, false
	}
	packed := make([]byte, 0, 512)
	packed = append(packed, osc[8:16]...)
	for rest := osc[16:]; len(rest) > 0; {
		if len(rest) < 4 {
			return nil, false
		}
		size := int(binary.BigEndian.Uint32(rest))
		if size <= 0 || size > len(rest)-4 {
			return nil, false
		}
		msg := rest[4 : 4+size]
		rest = rest[4+size:]
		if bytes.HasPrefix(msg, bonePrefix) {
			name, start, ok := readOSCString(msg, len(bonePrefix))
			bone, known := ParseHumanBoneID(name)
			if ok && known && name == bone.VMCName() && start+28 == size {
				fields := msg[start:]
				tag := byte(bone)
				if [12]byte(fields[:12]) != [12]byte{} {
					tag |= packedPosition
				}
				var rotation [4]int16
				for i := range rotation {
					component := math.Float32frombits(binary.BigEndian.Uint32(fields[12+i*4:]))
					if math.IsNaN(float64(component)) || component < -1.001 || component > 1.001 {
						return nil, false
					}
					rotation[i] = int16(max(-32768, min(32767, math.Round(float64(component)*32768))))
				}
				if rotation == [4]int16{0, 0, 0, 32767} {
					tag |= packedIdentity
				}
				packed = append(packed, tag)
				if tag&packedPosition != 0 {
					packed = append(packed, fields[:12]...)
				}
				if tag&packedIdentity == 0 {
					for _, q := range rotation {
						packed = binary.BigEndian.AppendUint16(packed, uint16(q))
					}
				}
				continue
			}
		}
		packed = append(packed, packedRaw)
		packed = binary.BigEndian.AppendUint16(packed, uint16(size))
		packed = append(packed, msg...)
	}
	return packed, len(packed) > 8 && len(packed) < len(osc)
}

func UnpackVMC(data []byte) ([]byte, bool) {
	if len(data) <= 8 || len(data) > maxPoseBytes {
		return nil, false
	}
	out := make([]byte, 0, 4096)
	out = append(out, oscBundleHeader...)
	out = append(out, data[:8]...)
	data = data[8:]
	for len(data) > 0 {
		tag := data[0]
		data = data[1:]
		if tag == packedRaw {
			if len(data) < 2 {
				return nil, false
			}
			n := int(binary.BigEndian.Uint16(data))
			if n == 0 || n > len(data)-2 || len(out)+4+n > maxPoseBytes {
				return nil, false
			}
			out = binary.BigEndian.AppendUint32(out, uint32(n))
			out = append(out, data[2:2+n]...)
			data = data[2+n:]
			continue
		}
		id := HumanBoneID(tag & 0x3f)
		if !id.Valid() {
			return nil, false
		}
		msg := boneMessages[id]
		if len(out)+4+len(msg) > maxPoseBytes {
			return nil, false
		}
		out = binary.BigEndian.AppendUint32(out, uint32(len(msg)))
		out = append(out, msg...)
		fields := out[len(out)-28:]
		if tag&packedPosition != 0 {
			if len(data) < 12 {
				return nil, false
			}
			copy(fields[:12], data[:12])
			data = data[12:]
		}
		if tag&packedIdentity == 0 {
			if len(data) < 8 {
				return nil, false
			}
			for i := range 4 {
				q := float32(int16(binary.BigEndian.Uint16(data[i*2:]))) / 32768
				binary.BigEndian.PutUint32(fields[12+i*4:], math.Float32bits(q))
			}
			data = data[8:]
		}
	}
	return out, true
}
