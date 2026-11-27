package protocol

import (
	"encoding/binary"
	"errors"
	"math"
)

var (
	ErrFrameTooShort     = errors.New("binary frame shorter than 12-byte header")
	ErrUnsupportedVer    = errors.New("unsupported binary frame version")
	ErrInvalidTransform  = errors.New("transform payload must be 28 bytes")
)

// BinaryHeader is the fixed 12-byte big-endian frame header shared across
// Transform, VMC/OSC, and Voice binary WebSocket frames.
type BinaryHeader struct {
	Version  uint8
	MsgType  uint8
	Flags    uint16
	PlayerID uint32
	SeqNum   uint32
}

// Transform represents a right-handed Y-up position and quaternion rotation.
type Transform struct {
	Pos [3]float32 `json:"pos"`
	Rot [4]float32 `json:"rot"`
}

func DefaultTransform() Transform {
	return Transform{
		Pos: [3]float32{0, 0, 0},
		Rot: [4]float32{0, 0, 0, 1},
	}
}

// EncodeBinaryFrame builds a binary frame with the 12-byte header followed by payload.
func EncodeBinaryFrame(h BinaryHeader, payload []byte) []byte {
	if h.Version == 0 {
		h.Version = ProtocolVersion
	}
	buf := make([]byte, BinaryHeaderSize+len(payload))
	buf[0] = h.Version
	buf[1] = h.MsgType
	binary.BigEndian.PutUint16(buf[2:4], h.Flags)
	binary.BigEndian.PutUint32(buf[4:8], h.PlayerID)
	binary.BigEndian.PutUint32(buf[8:12], h.SeqNum)
	copy(buf[BinaryHeaderSize:], payload)
	return buf
}

// DecodeBinaryFrame parses the 12-byte header and returns a slice pointing into data for payload.
func DecodeBinaryFrame(data []byte) (BinaryHeader, []byte, error) {
	if len(data) < BinaryHeaderSize {
		return BinaryHeader{}, nil, ErrFrameTooShort
	}
	h := BinaryHeader{
		Version:  data[0],
		MsgType:  data[1],
		Flags:    binary.BigEndian.Uint16(data[2:4]),
		PlayerID: binary.BigEndian.Uint32(data[4:8]),
		SeqNum:   binary.BigEndian.Uint32(data[8:12]),
	}
	if h.Version != ProtocolVersion {
		return BinaryHeader{}, nil, ErrUnsupportedVer
	}
	return h, data[BinaryHeaderSize:], nil
}

// OverwritePlayerID rewrites the 4-byte PlayerID in-place in an encoded frame.
func OverwritePlayerID(frame []byte, playerID uint32) {
	if len(frame) >= BinaryHeaderSize {
		binary.BigEndian.PutUint32(frame[4:8], playerID)
	}
}

// EncodeTransformPayload serializes 7 float32 values (pos xyz + rot xyzw) in big-endian.
func EncodeTransformPayload(t Transform) [TransformPayloadSize]byte {
	var out [TransformPayloadSize]byte
	binary.BigEndian.PutUint32(out[0:4], math.Float32bits(t.Pos[0]))
	binary.BigEndian.PutUint32(out[4:8], math.Float32bits(t.Pos[1]))
	binary.BigEndian.PutUint32(out[8:12], math.Float32bits(t.Pos[2]))
	binary.BigEndian.PutUint32(out[12:16], math.Float32bits(t.Rot[0]))
	binary.BigEndian.PutUint32(out[16:20], math.Float32bits(t.Rot[1]))
	binary.BigEndian.PutUint32(out[20:24], math.Float32bits(t.Rot[2]))
	binary.BigEndian.PutUint32(out[24:28], math.Float32bits(t.Rot[3]))
	return out
}

// DecodeTransformPayload parses 28 big-endian bytes into a Transform.
func DecodeTransformPayload(payload []byte) (Transform, error) {
	if len(payload) != TransformPayloadSize {
		return Transform{}, ErrInvalidTransform
	}
	return Transform{
		Pos: [3]float32{
			math.Float32frombits(binary.BigEndian.Uint32(payload[0:4])),
			math.Float32frombits(binary.BigEndian.Uint32(payload[4:8])),
			math.Float32frombits(binary.BigEndian.Uint32(payload[8:12])),
		},
		Rot: [4]float32{
			math.Float32frombits(binary.BigEndian.Uint32(payload[12:16])),
			math.Float32frombits(binary.BigEndian.Uint32(payload[16:20])),
			math.Float32frombits(binary.BigEndian.Uint32(payload[20:24])),
			math.Float32frombits(binary.BigEndian.Uint32(payload[24:28])),
		},
	}, nil
}

// EncodeTransformFrame is a convenience helper combining header and Transform payload.
func EncodeTransformFrame(playerID, seq uint32, t Transform) []byte {
	p := EncodeTransformPayload(t)
	return EncodeBinaryFrame(BinaryHeader{
		Version:  ProtocolVersion,
		MsgType:  MsgTransform,
		Flags:    FlagNone,
		PlayerID: playerID,
		SeqNum:   seq,
	}, p[:])
}
