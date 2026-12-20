package protocol

import (
	"bytes"
	"encoding/binary"
	"math"
)

// Bits 0..5 hold a bone ID. Reserved IDs above the last bone encode
// expressions, keyframe references and verbatim OSC extension messages.
const (
	packedPosition = 0x80
	packedIdentity = 0x40
	packedRepeat   = 0xfc
	packedBlend    = 0xfd
	packedApply    = 0xfe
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

var blendPrefix = append(encodeOSCString("/VMC/Ext/Blend/Val"), encodeOSCString(",sf")...)
var blendMessages = func() [BlendPresetCount][]byte {
	var templates [BlendPresetCount][]byte
	for i := range templates {
		templates[i] = encodeOSCBlendVal(BlendPresetID(i).VMCName(), 0)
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
				rotation, ok := packRotation(fields[12:])
				if !ok {
					return nil, false
				}
				if rotation == identityRotation {
					tag |= packedIdentity
				}
				packed = append(packed, tag)
				if tag&packedPosition != 0 {
					packed = append(packed, fields[:12]...)
				}
				if tag&packedIdentity == 0 {
					packed = append(packed, rotation[:]...)
				}
				continue
			}
		}
		if bytes.Equal(msg, oscBlendApply) {
			packed = append(packed, packedApply)
			continue
		}
		if bytes.HasPrefix(msg, blendPrefix) {
			name, start, ok := readOSCString(msg, len(blendPrefix))
			id, known := ParseBlendPresetID(name)
			if ok && known && name == id.VMCName() && start+4 == size {
				packed = append(packed, packedBlend, byte(id))
				packed = append(packed, msg[start:]...)
				continue
			}
		}
		packed = append(packed, packedRaw)
		packed = binary.BigEndian.AppendUint16(packed, uint16(size))
		packed = append(packed, msg...)
	}
	return packed, len(packed) > 8 && len(packed) < len(osc)
}

// Smallest three: canonicalize the largest component to be positive,
// then store its index and three signed 15-bit components in six bytes.
// Largest even scale below 16383*sqrt(2). Components such as
// +/-0.5 in a 60 degree rotation remain exactly representable.
const rotationScale = 23168.0

var identityRotation = [6]byte{3 << 5}

func packRotation(fields []byte) ([6]byte, bool) {
	var q [4]float64
	var sum float64
	largest := 0
	for i := range q {
		q[i] = float64(math.Float32frombits(binary.BigEndian.Uint32(fields[i*4:])))
		sum += q[i] * q[i]
		if math.Abs(q[i]) > math.Abs(q[largest]) {
			largest = i
		}
	}
	if !(sum > 0.99 && sum < 1.01) {
		return [6]byte{}, false
	}
	scale := math.Copysign(rotationScale/math.Sqrt(sum), q[largest])
	bits := uint64(largest)
	for i, v := range q {
		if i != largest {
			bits = bits<<15 | uint64(int64(math.Round(v*scale))&0x7fff)
		}
	}
	var out [6]byte
	binary.BigEndian.PutUint16(out[:], uint16(bits>>32))
	binary.BigEndian.PutUint32(out[2:], uint32(bits))
	return out, true
}

func unpackRotation(fields, data []byte) bool {
	bits := uint64(binary.BigEndian.Uint16(data))<<32 | uint64(binary.BigEndian.Uint32(data[2:]))
	largest := int(bits >> 45)
	if largest > 3 {
		return false
	}
	var sum float64
	for i := 3; i >= 0; i-- {
		if i == largest {
			continue
		}
		v := float64(int16(bits<<1)>>1) / rotationScale
		bits >>= 15
		sum += v * v
		binary.BigEndian.PutUint32(fields[i*4:], math.Float32bits(float32(v)))
	}
	if sum > 0.751 {
		return false
	}
	binary.BigEndian.PutUint32(fields[largest*4:], math.Float32bits(float32(math.Sqrt(1-sum))))
	return true
}

// recordSize returns zero for a truncated or unknown record. Repeat markers
// are valid only while expanding a delta, never inside a full pose.
func recordSize(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	tag := data[0]
	size := 1
	switch tag {
	case packedApply:
	case packedBlend:
		if len(data) < 6 || !BlendPresetID(data[1]).Valid() {
			return 0
		}
		size = 6
	case packedRaw:
		if len(data) < 3 {
			return 0
		}
		size = 3 + int(binary.BigEndian.Uint16(data[1:]))
		if size == 3 {
			return 0
		}
	default:
		if !HumanBoneID(tag & 0x3f).Valid() {
			return 0
		}
		if tag&packedPosition != 0 {
			size += 12
		}
		if tag&packedIdentity == 0 {
			size += 6
		}
	}
	if size > len(data) {
		return 0
	}
	return size
}

func UnpackVMC(data []byte) ([]byte, bool) {
	if len(data) <= 8 || len(data) > maxPoseBytes {
		return nil, false
	}
	out := make([]byte, 0, min(len(data)*12, maxPoseBytes))
	out = append(out, oscBundleHeader...)
	out = append(out, data[:8]...)
	for data = data[8:]; len(data) > 0; {
		n := recordSize(data)
		if n == 0 {
			return nil, false
		}
		record := data[:n]
		data = data[n:]
		tag := record[0]
		var msg []byte
		switch tag {
		case packedApply:
			msg = oscBlendApply
		case packedBlend:
			msg = blendMessages[record[1]]
		case packedRaw:
			msg = record[3:]
		default:
			msg = boneMessages[tag&0x3f]
		}
		if len(out)+4+len(msg) > maxPoseBytes {
			return nil, false
		}
		out = binary.BigEndian.AppendUint32(out, uint32(len(msg)))
		out = append(out, msg...)
		switch tag {
		case packedApply, packedRaw:
		case packedBlend:
			copy(out[len(out)-4:], record[2:])
		default:
			fields := out[len(out)-28:]
			if tag&packedPosition != 0 {
				copy(fields[:12], record[1:13])
			}
			if tag&packedIdentity == 0 && !unpackRotation(fields[12:], record[n-6:]) {
				return nil, false
			}
		}
	}
	return out, true
}
