package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"strings"
)

// HumanBoneID identifies a canonical VRM 1.0 humanoid bone across Go, OSC/VMC, and JNI compact frames.
type HumanBoneID uint8

const (
	BoneHips HumanBoneID = iota
	BoneSpine
	BoneChest
	BoneUpperChest
	BoneNeck
	BoneHead
	BoneLeftEye
	BoneRightEye
	BoneJaw
	BoneLeftUpperLeg
	BoneLeftLowerLeg
	BoneLeftFoot
	BoneLeftToes
	BoneRightUpperLeg
	BoneRightLowerLeg
	BoneRightFoot
	BoneRightToes
	BoneLeftShoulder
	BoneLeftUpperArm
	BoneLeftLowerArm
	BoneLeftHand
	BoneRightShoulder
	BoneRightUpperArm
	BoneRightLowerArm
	BoneRightHand
	BoneLeftThumbMetacarpal
	BoneLeftThumbProximal
	BoneLeftThumbDistal
	BoneLeftIndexProximal
	BoneLeftIndexIntermediate
	BoneLeftIndexDistal
	BoneLeftMiddleProximal
	BoneLeftMiddleIntermediate
	BoneLeftMiddleDistal
	BoneLeftRingProximal
	BoneLeftRingIntermediate
	BoneLeftRingDistal
	BoneLeftLittleProximal
	BoneLeftLittleIntermediate
	BoneLeftLittleDistal
	BoneRightThumbMetacarpal
	BoneRightThumbProximal
	BoneRightThumbDistal
	BoneRightIndexProximal
	BoneRightIndexIntermediate
	BoneRightIndexDistal
	BoneRightMiddleProximal
	BoneRightMiddleIntermediate
	BoneRightMiddleDistal
	BoneRightRingProximal
	BoneRightRingIntermediate
	BoneRightRingDistal
	BoneRightLittleProximal
	BoneRightLittleIntermediate
	BoneRightLittleDistal

	HumanBoneCount     = 55
	BoneInvalid    HumanBoneID = 255
)

// BlendPresetID identifies canonical VRM 1.0 expression presets synced over VMC/OSC.
type BlendPresetID uint8

const (
	BlendBlink BlendPresetID = iota
	BlendBlinkLeft
	BlendBlinkRight
	BlendHappy
	BlendAngry
	BlendSad
	BlendRelaxed
	BlendSurprised
	BlendAa
	BlendIh
	BlendOu
	BlendEe
	BlendOh
	BlendNeutral
	BlendLookUp
	BlendLookDown
	BlendLookLeft
	BlendLookRight

	BlendPresetCount     = 18
	BlendInvalid     BlendPresetID = 255
)

const (
	CompactPoseHeaderSize  = 16
	CompactBoneRecordSize  = 32
	CompactBlendRecordSize = 8
	RemoteStatesHeaderSize = 12
	RemotePlayerHeaderSize = 56
)

const (
	CompactPoseFlagApplyBlend uint32 = 1 << 0
)

var (
	ErrInvalidOSCPacket     = errors.New("invalid VMC/OSC packet")
	ErrInvalidCompactFrame  = errors.New("invalid compact pose frame")
	ErrInvalidRemoteStates  = errors.New("invalid compact remote states payload")
)

type boneSpec struct {
	vrmName  string
	vmcName  string
	pascal   string
	isCore   bool
}

var boneSpecs = [HumanBoneCount]boneSpec{
	BoneHips:                    {vrmName: "hips", vmcName: "Hips", pascal: "Hips", isCore: true},
	BoneSpine:                   {vrmName: "spine", vmcName: "Spine", pascal: "Spine", isCore: true},
	BoneChest:                   {vrmName: "chest", vmcName: "Chest", pascal: "Chest", isCore: true},
	BoneUpperChest:              {vrmName: "upperChest", vmcName: "UpperChest", pascal: "UpperChest", isCore: true},
	BoneNeck:                    {vrmName: "neck", vmcName: "Neck", pascal: "Neck", isCore: true},
	BoneHead:                    {vrmName: "head", vmcName: "Head", pascal: "Head", isCore: true},
	BoneLeftEye:                 {vrmName: "leftEye", vmcName: "LeftEye", pascal: "LeftEye"},
	BoneRightEye:                {vrmName: "rightEye", vmcName: "RightEye", pascal: "RightEye"},
	BoneJaw:                     {vrmName: "jaw", vmcName: "Jaw", pascal: "Jaw"},
	BoneLeftUpperLeg:            {vrmName: "leftUpperLeg", vmcName: "LeftUpperLeg", pascal: "LeftUpperLeg", isCore: true},
	BoneLeftLowerLeg:            {vrmName: "leftLowerLeg", vmcName: "LeftLowerLeg", pascal: "LeftLowerLeg", isCore: true},
	BoneLeftFoot:                {vrmName: "leftFoot", vmcName: "LeftFoot", pascal: "LeftFoot", isCore: true},
	BoneLeftToes:                {vrmName: "leftToes", vmcName: "LeftToes", pascal: "LeftToes", isCore: true},
	BoneRightUpperLeg:           {vrmName: "rightUpperLeg", vmcName: "RightUpperLeg", pascal: "RightUpperLeg", isCore: true},
	BoneRightLowerLeg:           {vrmName: "rightLowerLeg", vmcName: "RightLowerLeg", pascal: "RightLowerLeg", isCore: true},
	BoneRightFoot:               {vrmName: "rightFoot", vmcName: "RightFoot", pascal: "RightFoot", isCore: true},
	BoneRightToes:               {vrmName: "rightToes", vmcName: "RightToes", pascal: "RightToes", isCore: true},
	BoneLeftShoulder:            {vrmName: "leftShoulder", vmcName: "LeftShoulder", pascal: "LeftShoulder", isCore: true},
	BoneLeftUpperArm:            {vrmName: "leftUpperArm", vmcName: "LeftUpperArm", pascal: "LeftUpperArm", isCore: true},
	BoneLeftLowerArm:            {vrmName: "leftLowerArm", vmcName: "LeftLowerArm", pascal: "LeftLowerArm", isCore: true},
	BoneLeftHand:                {vrmName: "leftHand", vmcName: "LeftHand", pascal: "LeftHand", isCore: true},
	BoneRightShoulder:           {vrmName: "rightShoulder", vmcName: "RightShoulder", pascal: "RightShoulder", isCore: true},
	BoneRightUpperArm:           {vrmName: "rightUpperArm", vmcName: "RightUpperArm", pascal: "RightUpperArm", isCore: true},
	BoneRightLowerArm:           {vrmName: "rightLowerArm", vmcName: "RightLowerArm", pascal: "RightLowerArm", isCore: true},
	BoneRightHand:               {vrmName: "rightHand", vmcName: "RightHand", pascal: "RightHand", isCore: true},
	BoneLeftThumbMetacarpal:     {vrmName: "leftThumbMetacarpal", vmcName: "LeftThumbProximal", pascal: "LeftThumbMetacarpal"},
	BoneLeftThumbProximal:       {vrmName: "leftThumbProximal", vmcName: "LeftThumbIntermediate", pascal: "LeftThumbProximal"},
	BoneLeftThumbDistal:         {vrmName: "leftThumbDistal", vmcName: "LeftThumbDistal", pascal: "LeftThumbDistal"},
	BoneLeftIndexProximal:       {vrmName: "leftIndexProximal", vmcName: "LeftIndexProximal", pascal: "LeftIndexProximal"},
	BoneLeftIndexIntermediate:   {vrmName: "leftIndexIntermediate", vmcName: "LeftIndexIntermediate", pascal: "LeftIndexIntermediate"},
	BoneLeftIndexDistal:         {vrmName: "leftIndexDistal", vmcName: "LeftIndexDistal", pascal: "LeftIndexDistal"},
	BoneLeftMiddleProximal:      {vrmName: "leftMiddleProximal", vmcName: "LeftMiddleProximal", pascal: "LeftMiddleProximal"},
	BoneLeftMiddleIntermediate:  {vrmName: "leftMiddleIntermediate", vmcName: "LeftMiddleIntermediate", pascal: "LeftMiddleIntermediate"},
	BoneLeftMiddleDistal:        {vrmName: "leftMiddleDistal", vmcName: "LeftMiddleDistal", pascal: "LeftMiddleDistal"},
	BoneLeftRingProximal:        {vrmName: "leftRingProximal", vmcName: "LeftRingProximal", pascal: "LeftRingProximal"},
	BoneLeftRingIntermediate:    {vrmName: "leftRingIntermediate", vmcName: "LeftRingIntermediate", pascal: "LeftRingIntermediate"},
	BoneLeftRingDistal:          {vrmName: "leftRingDistal", vmcName: "LeftRingDistal", pascal: "LeftRingDistal"},
	BoneLeftLittleProximal:      {vrmName: "leftLittleProximal", vmcName: "LeftLittleProximal", pascal: "LeftLittleProximal"},
	BoneLeftLittleIntermediate:  {vrmName: "leftLittleIntermediate", vmcName: "LeftLittleIntermediate", pascal: "LeftLittleIntermediate"},
	BoneLeftLittleDistal:        {vrmName: "leftLittleDistal", vmcName: "LeftLittleDistal", pascal: "LeftLittleDistal"},
	BoneRightThumbMetacarpal:    {vrmName: "rightThumbMetacarpal", vmcName: "RightThumbProximal", pascal: "RightThumbMetacarpal"},
	BoneRightThumbProximal:      {vrmName: "rightThumbProximal", vmcName: "RightThumbIntermediate", pascal: "RightThumbProximal"},
	BoneRightThumbDistal:        {vrmName: "rightThumbDistal", vmcName: "RightThumbDistal", pascal: "RightThumbDistal"},
	BoneRightIndexProximal:      {vrmName: "rightIndexProximal", vmcName: "RightIndexProximal", pascal: "RightIndexProximal"},
	BoneRightIndexIntermediate:  {vrmName: "rightIndexIntermediate", vmcName: "RightIndexIntermediate", pascal: "RightIndexIntermediate"},
	BoneRightIndexDistal:        {vrmName: "rightIndexDistal", vmcName: "RightIndexDistal", pascal: "RightIndexDistal"},
	BoneRightMiddleProximal:     {vrmName: "rightMiddleProximal", vmcName: "RightMiddleProximal", pascal: "RightMiddleProximal"},
	BoneRightMiddleIntermediate: {vrmName: "rightMiddleIntermediate", vmcName: "RightMiddleIntermediate", pascal: "RightMiddleIntermediate"},
	BoneRightMiddleDistal:       {vrmName: "rightMiddleDistal", vmcName: "RightMiddleDistal", pascal: "RightMiddleDistal"},
	BoneRightRingProximal:       {vrmName: "rightRingProximal", vmcName: "RightRingProximal", pascal: "RightRingProximal"},
	BoneRightRingIntermediate:   {vrmName: "rightRingIntermediate", vmcName: "RightRingIntermediate", pascal: "RightRingIntermediate"},
	BoneRightRingDistal:         {vrmName: "rightRingDistal", vmcName: "RightRingDistal", pascal: "RightRingDistal"},
	BoneRightLittleProximal:     {vrmName: "rightLittleProximal", vmcName: "RightLittleProximal", pascal: "RightLittleProximal"},
	BoneRightLittleIntermediate: {vrmName: "rightLittleIntermediate", vmcName: "RightLittleIntermediate", pascal: "RightLittleIntermediate"},
	BoneRightLittleDistal:       {vrmName: "rightLittleDistal", vmcName: "RightLittleDistal", pascal: "RightLittleDistal"},
}

type blendSpec struct {
	vrmName string
	vmcName string
}

var blendSpecs = [BlendPresetCount]blendSpec{
	BlendBlink:      {vrmName: "blink", vmcName: "Blink"},
	BlendBlinkLeft:  {vrmName: "blinkLeft", vmcName: "Blink_L"},
	BlendBlinkRight: {vrmName: "blinkRight", vmcName: "Blink_R"},
	BlendHappy:      {vrmName: "happy", vmcName: "Joy"},
	BlendAngry:      {vrmName: "angry", vmcName: "Angry"},
	BlendSad:        {vrmName: "sad", vmcName: "Sorrow"},
	BlendRelaxed:    {vrmName: "relaxed", vmcName: "Fun"},
	BlendSurprised:  {vrmName: "surprised", vmcName: "Surprised"},
	BlendAa:         {vrmName: "aa", vmcName: "A"},
	BlendIh:         {vrmName: "ih", vmcName: "I"},
	BlendOu:         {vrmName: "ou", vmcName: "U"},
	BlendEe:         {vrmName: "ee", vmcName: "E"},
	BlendOh:         {vrmName: "oh", vmcName: "O"},
	BlendNeutral:    {vrmName: "neutral", vmcName: "Neutral"},
	BlendLookUp:     {vrmName: "lookUp", vmcName: "LookUp"},
	BlendLookDown:   {vrmName: "lookDown", vmcName: "LookDown"},
	BlendLookLeft:   {vrmName: "lookLeft", vmcName: "LookLeft"},
	BlendLookRight:  {vrmName: "lookRight", vmcName: "LookRight"},
}

var (
	nameToBoneID       map[string]HumanBoneID
	lowerNameToBlendID map[string]BlendPresetID
)

func init() {
	nameToBoneID = make(map[string]HumanBoneID, HumanBoneCount*3)
	for i := 0; i < HumanBoneCount; i++ {
		id := HumanBoneID(i)
		spec := boneSpecs[i]
		// Register PascalCase VRM 1.0 first, then camelCase, then Unity VMC alias so thumb overrides win.
		nameToBoneID[spec.pascal] = id
		nameToBoneID[spec.vrmName] = id
	}
	for i := 0; i < HumanBoneCount; i++ {
		id := HumanBoneID(i)
		nameToBoneID[boneSpecs[i].vmcName] = id
	}

	lowerNameToBlendID = make(map[string]BlendPresetID, BlendPresetCount*3)
	for i := 0; i < BlendPresetCount; i++ {
		id := BlendPresetID(i)
		spec := blendSpecs[i]
		lowerNameToBlendID[strings.ToLower(spec.vrmName)] = id
		lowerNameToBlendID[strings.ToLower(spec.vmcName)] = id
	}
	lowerNameToBlendID["happy"] = BlendHappy
	lowerNameToBlendID["sad"] = BlendSad
	lowerNameToBlendID["relaxed"] = BlendRelaxed
}

func (id HumanBoneID) Valid() bool {
	return id < HumanBoneCount
}

func (id HumanBoneID) IsCoreBone() bool {
	return id < HumanBoneCount && boneSpecs[id].isCore
}

func (id HumanBoneID) VRMName() string {
	if !id.Valid() {
		return ""
	}
	return boneSpecs[id].vrmName
}

func (id HumanBoneID) VMCName() string {
	if !id.Valid() {
		return ""
	}
	return boneSpecs[id].vmcName
}

// ParseHumanBoneID resolves Unity VMC PascalCase (including thumb aliases) or VRM 1.0 bone names.
func ParseHumanBoneID(name string) (HumanBoneID, bool) {
	id, ok := nameToBoneID[name]
	return id, ok
}

func (id BlendPresetID) Valid() bool {
	return id < BlendPresetCount
}

func (id BlendPresetID) VRMName() string {
	if !id.Valid() {
		return ""
	}
	return blendSpecs[id].vrmName
}

func (id BlendPresetID) VMCName() string {
	if !id.Valid() {
		return ""
	}
	return blendSpecs[id].vmcName
}

// ParseBlendPresetID resolves VMC or VRM expression names case-insensitively.
func ParseBlendPresetID(name string) (BlendPresetID, bool) {
	id, ok := lowerNameToBlendID[strings.ToLower(name)]
	return id, ok
}

// ReflectXPosition mirrors a 3D position across the X axis (Unity Left-Handed <-> Right-Handed VRM 1.0).
func ReflectXPosition(pos [3]float32) [3]float32 {
	return [3]float32{-pos[0], pos[1], pos[2]}
}

// ReflectXQuaternion mirrors a quaternion across the X axis (Unity Left-Handed <-> Right-Handed VRM 1.0).
func ReflectXQuaternion(rot [4]float32) [4]float32 {
	return [4]float32{rot[0], -rot[1], -rot[2], rot[3]}
}

// HumanoidBonePose stores a right-handed normalized bone pose matching Miraru's HumanoidPoseFrame.
type HumanoidBonePose struct {
	Bone   HumanBoneID
	HasPos bool
	Pos    [3]float32
	Rot    [4]float32
}

// HumanoidBlendValue stores a canonical expression preset weight.
type HumanoidBlendValue struct {
	Preset BlendPresetID
	Value  float32
}

// HumanoidPoseFrame is the isomorphic right-handed skeletal + blendshape pose frame.
type HumanoidPoseFrame struct {
	TimestampMs  int64
	Bones        []HumanoidBonePose
	Blends       []HumanoidBlendValue
	CustomBlends map[string]float32
	ApplyBlend   bool
}

// Clone returns a deep copy safe for cross-goroutine delivery.
func (f HumanoidPoseFrame) Clone() HumanoidPoseFrame {
	out := HumanoidPoseFrame{
		TimestampMs: f.TimestampMs,
		ApplyBlend:  f.ApplyBlend,
	}
	if len(f.Bones) > 0 {
		out.Bones = make([]HumanoidBonePose, len(f.Bones))
		copy(out.Bones, f.Bones)
	}
	if len(f.Blends) > 0 {
		out.Blends = make([]HumanoidBlendValue, len(f.Blends))
		copy(out.Blends, f.Blends)
	}
	if len(f.CustomBlends) > 0 {
		out.CustomBlends = make(map[string]float32, len(f.CustomBlends))
		for k, v := range f.CustomBlends {
			out.CustomBlends[k] = v
		}
	}
	return out
}

// RemotePlayerSnapshot captures the latest right-handed Transform and HumanoidPoseFrame for a peer.
type RemotePlayerSnapshot struct {
	PlayerID     uint32
	TransformSeq uint32
	PoseSeq      uint32
	TimestampMs  int64
	HasTransform bool
	HasPose      bool
	Transform    Transform
	Pose         HumanoidPoseFrame
}

func (s RemotePlayerSnapshot) Clone() RemotePlayerSnapshot {
	out := s
	out.Pose = s.Pose.Clone()
	return out
}

var (
	oscBundleHeader = encodeOSCString("#bundle")
	oscBlendApply   = func() []byte {
		addr := encodeOSCString("/VMC/Ext/Blend/Apply")
		tags := encodeOSCString(",")
		out := make([]byte, len(addr)+len(tags))
		copy(out, addr)
		copy(out[len(addr):], tags)
		return out
	}()
)

func pad4(n int) int {
	return (n + 3) &^ 3
}

func encodeOSCString(s string) []byte {
	total := pad4(len(s) + 1)
	out := make([]byte, total)
	copy(out, s)
	return out
}

func readOSCString(b []byte, offset int) (string, int, bool) {
	if offset < 0 || offset >= len(b) {
		return "", 0, false
	}
	end := bytes.IndexByte(b[offset:], 0)
	if end < 0 {
		return "", 0, false
	}
	absEnd := offset + end
	next := pad4(absEnd + 1)
	if next > len(b) {
		return "", 0, false
	}
	return string(b[offset:absEnd]), next, true
}

func encodeOSCBonePos(bone HumanBoneID, pos [3]float32, rot [4]float32) []byte {
	addr := encodeOSCString("/VMC/Ext/Bone/Pos")
	tags := encodeOSCString(",sfffffff")
	name := encodeOSCString(bone.VMCName())

	out := make([]byte, len(addr)+len(tags)+len(name)+28)
	off := 0
	copy(out[off:], addr)
	off += len(addr)
	copy(out[off:], tags)
	off += len(tags)
	copy(out[off:], name)
	off += len(name)

	binary.BigEndian.PutUint32(out[off+0:off+4], math.Float32bits(pos[0]))
	binary.BigEndian.PutUint32(out[off+4:off+8], math.Float32bits(pos[1]))
	binary.BigEndian.PutUint32(out[off+8:off+12], math.Float32bits(pos[2]))
	binary.BigEndian.PutUint32(out[off+12:off+16], math.Float32bits(rot[0]))
	binary.BigEndian.PutUint32(out[off+16:off+20], math.Float32bits(rot[1]))
	binary.BigEndian.PutUint32(out[off+20:off+24], math.Float32bits(rot[2]))
	binary.BigEndian.PutUint32(out[off+24:off+28], math.Float32bits(rot[3]))
	return out
}

func encodeOSCBlendVal(name string, val float32) []byte {
	addr := encodeOSCString("/VMC/Ext/Blend/Val")
	tags := encodeOSCString(",sf")
	blend := encodeOSCString(name)

	out := make([]byte, len(addr)+len(tags)+len(blend)+4)
	off := 0
	copy(out[off:], addr)
	off += len(addr)
	copy(out[off:], tags)
	off += len(tags)
	copy(out[off:], blend)
	off += len(blend)

	binary.BigEndian.PutUint32(out[off:off+4], math.Float32bits(val))
	return out
}

// EncodePoseToVMCBundle converts a right-handed HumanoidPoseFrame into a standard
// Unity Left-Handed OSC 1.0 #bundle payload for MsgVMCOSC (0x02) transmission.
func EncodePoseToVMCBundle(frame HumanoidPoseFrame) []byte {
	msgs := make([][]byte, 0, len(frame.Bones)+len(frame.Blends)+len(frame.CustomBlends)+1)
	for _, b := range frame.Bones {
		if !b.Bone.Valid() {
			continue
		}
		var wirePos [3]float32
		if b.HasPos || b.Bone == BoneHips {
			wirePos = ReflectXPosition(b.Pos)
		}
		wireRot := ReflectXQuaternion(b.Rot)
		msgs = append(msgs, encodeOSCBonePos(b.Bone, wirePos, wireRot))
	}

	emittedBlend := false
	for _, bl := range frame.Blends {
		if !bl.Preset.Valid() {
			continue
		}
		msgs = append(msgs, encodeOSCBlendVal(bl.Preset.VMCName(), bl.Value))
		emittedBlend = true
	}
	if len(frame.CustomBlends) > 0 {
		keys := make([]string, 0, len(frame.CustomBlends))
		for k := range frame.CustomBlends {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			msgs = append(msgs, encodeOSCBlendVal(k, frame.CustomBlends[k]))
			emittedBlend = true
		}
	}
	if emittedBlend || frame.ApplyBlend {
		msgs = append(msgs, oscBlendApply)
	}

	totalSize := len(oscBundleHeader) + 8
	for _, m := range msgs {
		totalSize += 4 + len(m)
	}

	out := make([]byte, totalSize)
	copy(out[0:8], oscBundleHeader)
	binary.BigEndian.PutUint32(out[8:12], 0)
	binary.BigEndian.PutUint32(out[12:16], 1)

	off := 16
	for _, m := range msgs {
		binary.BigEndian.PutUint32(out[off:off+4], uint32(len(m)))
		off += 4
		copy(out[off:], m)
		off += len(m)
	}
	return out
}

// DecodeVMCBundleToPose parses an incoming Unity Left-Handed OSC 1.0 packet or #bundle
// (MsgVMCOSC) and converts all bone poses to right-handed HumanoidPoseFrame via reflectX.
func DecodeVMCBundleToPose(oscBytes []byte, timestampMs int64) (HumanoidPoseFrame, error) {
	if len(oscBytes) < 4 {
		return HumanoidPoseFrame{}, ErrInvalidOSCPacket
	}

	frame := HumanoidPoseFrame{TimestampMs: timestampMs}
	boneIdx := make(map[HumanBoneID]int, 32)
	blendIdx := make(map[BlendPresetID]int, 8)

	if err := decodeOSCPacketInto(oscBytes, &frame, boneIdx, blendIdx); err != nil {
		return HumanoidPoseFrame{}, err
	}
	return frame, nil
}

func decodeOSCPacketInto(pkt []byte, frame *HumanoidPoseFrame, boneIdx map[HumanBoneID]int, blendIdx map[BlendPresetID]int) error {
	if len(pkt) < 4 {
		return ErrInvalidOSCPacket
	}
	if bytes.HasPrefix(pkt, oscBundleHeader) {
		if len(pkt) < 16 {
			return ErrInvalidOSCPacket
		}
		off := 16
		for off+4 <= len(pkt) {
			elemLen := int(int32(binary.BigEndian.Uint32(pkt[off : off+4])))
			off += 4
			if elemLen <= 0 || off+elemLen > len(pkt) {
				break
			}
			elem := pkt[off : off+elemLen]
			if bytes.HasPrefix(elem, oscBundleHeader) {
				_ = decodeOSCPacketInto(elem, frame, boneIdx, blendIdx)
			} else {
				decodeOSCMessageInto(elem, frame, boneIdx, blendIdx)
			}
			off += elemLen
		}
		return nil
	}

	decodeOSCMessageInto(pkt, frame, boneIdx, blendIdx)
	return nil
}

func decodeOSCMessageInto(msg []byte, frame *HumanoidPoseFrame, boneIdx map[HumanBoneID]int, blendIdx map[BlendPresetID]int) {
	addr, off, ok := readOSCString(msg, 0)
	if !ok {
		return
	}
	tags, argStart, ok := readOSCString(msg, off)
	if !ok || !strings.HasPrefix(tags, ",") {
		return
	}

	switch addr {
	case "/VMC/Ext/Bone/Pos":
		if tags != ",sfffffff" {
			return
		}
		rawName, valOff, ok := readOSCString(msg, argStart)
		if !ok || valOff+28 > len(msg) {
			return
		}
		bone, ok := ParseHumanBoneID(rawName)
		if !ok {
			return
		}
		wirePos := [3]float32{
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+0 : valOff+4])),
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+4 : valOff+8])),
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+8 : valOff+12])),
		}
		wireRot := [4]float32{
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+12 : valOff+16])),
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+16 : valOff+20])),
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+20 : valOff+24])),
			math.Float32frombits(binary.BigEndian.Uint32(msg[valOff+24 : valOff+28])),
		}
		pose := HumanoidBonePose{
			Bone:   bone,
			HasPos: bone == BoneHips || wirePos != [3]float32{},
			Pos:    ReflectXPosition(wirePos),
			Rot:    ReflectXQuaternion(wireRot),
		}
		if idx, exists := boneIdx[bone]; exists {
			frame.Bones[idx] = pose
		} else {
			boneIdx[bone] = len(frame.Bones)
			frame.Bones = append(frame.Bones, pose)
		}

	case "/VMC/Ext/Blend/Val":
		if tags != ",sf" {
			return
		}
		rawName, valOff, ok := readOSCString(msg, argStart)
		if !ok || valOff+4 > len(msg) {
			return
		}
		val := math.Float32frombits(binary.BigEndian.Uint32(msg[valOff : valOff+4]))
		if preset, ok := ParseBlendPresetID(rawName); ok {
			bv := HumanoidBlendValue{Preset: preset, Value: val}
			if idx, exists := blendIdx[preset]; exists {
				frame.Blends[idx] = bv
			} else {
				blendIdx[preset] = len(frame.Blends)
				frame.Blends = append(frame.Blends, bv)
			}
		} else if rawName != "" {
			if frame.CustomBlends == nil {
				frame.CustomBlends = make(map[string]float32)
			}
			frame.CustomBlends[rawName] = val
		}

	case "/VMC/Ext/Blend/Apply":
		frame.ApplyBlend = true
	}
}

func appendCompactBonesAndBlends(dst []byte, pose HumanoidPoseFrame) []byte {
	for _, b := range pose.Bones {
		if !b.Bone.Valid() {
			continue
		}
		var rec [CompactBoneRecordSize]byte
		rec[0] = uint8(b.Bone)
		if b.HasPos {
			rec[1] = 1
		}
		binary.LittleEndian.PutUint32(rec[4:8], math.Float32bits(b.Pos[0]))
		binary.LittleEndian.PutUint32(rec[8:12], math.Float32bits(b.Pos[1]))
		binary.LittleEndian.PutUint32(rec[12:16], math.Float32bits(b.Pos[2]))
		binary.LittleEndian.PutUint32(rec[16:20], math.Float32bits(b.Rot[0]))
		binary.LittleEndian.PutUint32(rec[20:24], math.Float32bits(b.Rot[1]))
		binary.LittleEndian.PutUint32(rec[24:28], math.Float32bits(b.Rot[2]))
		binary.LittleEndian.PutUint32(rec[28:32], math.Float32bits(b.Rot[3]))
		dst = append(dst, rec[:]...)
	}
	for _, bl := range pose.Blends {
		if !bl.Preset.Valid() {
			continue
		}
		var rec [CompactBlendRecordSize]byte
		rec[0] = uint8(bl.Preset)
		binary.LittleEndian.PutUint32(rec[4:8], math.Float32bits(bl.Value))
		dst = append(dst, rec[:]...)
	}
	return dst
}

func countValidBones(bones []HumanoidBonePose) int {
	n := 0
	for _, b := range bones {
		if b.Bone.Valid() {
			n++
		}
	}
	return n
}

func countValidBlends(blends []HumanoidBlendValue) int {
	n := 0
	for _, bl := range blends {
		if bl.Preset.Valid() {
			n++
		}
	}
	return n
}

func decodeCompactBonesAndBlends(data []byte, boneCount, blendCount int) ([]HumanoidBonePose, []HumanoidBlendValue, int, error) {
	need := boneCount*CompactBoneRecordSize + blendCount*CompactBlendRecordSize
	if need > len(data) {
		return nil, nil, 0, ErrInvalidCompactFrame
	}

	var bones []HumanoidBonePose
	if boneCount > 0 {
		bones = make([]HumanoidBonePose, 0, boneCount)
	}
	off := 0
	for i := 0; i < boneCount; i++ {
		id := HumanBoneID(data[off])
		if !id.Valid() {
			return nil, nil, 0, ErrInvalidCompactFrame
		}
		bones = append(bones, HumanoidBonePose{
			Bone:   id,
			HasPos: data[off+1] != 0,
			Pos: [3]float32{
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+4 : off+8])),
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+8 : off+12])),
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+12 : off+16])),
			},
			Rot: [4]float32{
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+16 : off+20])),
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+20 : off+24])),
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+24 : off+28])),
				math.Float32frombits(binary.LittleEndian.Uint32(data[off+28 : off+32])),
			},
		})
		off += CompactBoneRecordSize
	}

	var blends []HumanoidBlendValue
	if blendCount > 0 {
		blends = make([]HumanoidBlendValue, 0, blendCount)
	}
	for i := 0; i < blendCount; i++ {
		pid := BlendPresetID(data[off])
		if !pid.Valid() {
			return nil, nil, 0, ErrInvalidCompactFrame
		}
		blends = append(blends, HumanoidBlendValue{
			Preset: pid,
			Value:  math.Float32frombits(binary.LittleEndian.Uint32(data[off+4 : off+8])),
		})
		off += CompactBlendRecordSize
	}
	return bones, blends, off, nil
}

// EncodeCompactPoseFrame encodes a right-handed HumanoidPoseFrame into the Little-Endian
// JNI compact binary layout:
// [timestampMs(int64), boneCount(uint16), blendCount(uint16), flags(uint32)] + bones(32B*N) + blends(8B*M).
func EncodeCompactPoseFrame(frame HumanoidPoseFrame) []byte {
	boneCount := countValidBones(frame.Bones)
	blendCount := countValidBlends(frame.Blends)
	if boneCount > math.MaxUint16 {
		boneCount = math.MaxUint16
	}
	if blendCount > math.MaxUint16 {
		blendCount = math.MaxUint16
	}

	total := CompactPoseHeaderSize + boneCount*CompactBoneRecordSize + blendCount*CompactBlendRecordSize
	out := make([]byte, CompactPoseHeaderSize, total)
	binary.LittleEndian.PutUint64(out[0:8], uint64(frame.TimestampMs))
	binary.LittleEndian.PutUint16(out[8:10], uint16(boneCount))
	binary.LittleEndian.PutUint16(out[10:12], uint16(blendCount))
	var flags uint32
	if frame.ApplyBlend || blendCount > 0 {
		flags |= CompactPoseFlagApplyBlend
	}
	binary.LittleEndian.PutUint32(out[12:16], flags)
	return appendCompactBonesAndBlends(out, frame)
}

// DecodeCompactPoseFrame decodes a Little-Endian JNI compact pose buffer into HumanoidPoseFrame.
func DecodeCompactPoseFrame(data []byte) (HumanoidPoseFrame, error) {
	if len(data) < CompactPoseHeaderSize {
		return HumanoidPoseFrame{}, ErrInvalidCompactFrame
	}
	ts := int64(binary.LittleEndian.Uint64(data[0:8]))
	boneCount := int(binary.LittleEndian.Uint16(data[8:10]))
	blendCount := int(binary.LittleEndian.Uint16(data[10:12]))
	flags := binary.LittleEndian.Uint32(data[12:16])

	expected := CompactPoseHeaderSize + boneCount*CompactBoneRecordSize + blendCount*CompactBlendRecordSize
	if len(data) != expected {
		return HumanoidPoseFrame{}, ErrInvalidCompactFrame
	}
	bones, blends, _, err := decodeCompactBonesAndBlends(data[CompactPoseHeaderSize:], boneCount, blendCount)
	if err != nil {
		return HumanoidPoseFrame{}, err
	}
	return HumanoidPoseFrame{
		TimestampMs: ts,
		Bones:       bones,
		Blends:      blends,
		ApplyBlend:  flags&CompactPoseFlagApplyBlend != 0,
	}, nil
}

// EncodeRemoteStatesSnapshot serializes updated remote player transforms and right-handed
// HumanoidPoseFrames into a single Little-Endian JNI buffer for PollRemoteStates.
// Returns nil when states is empty.
func EncodeRemoteStatesSnapshot(latestSeq uint64, states []RemotePlayerSnapshot) []byte {
	if len(states) == 0 {
		return nil
	}

	total := RemoteStatesHeaderSize
	for _, st := range states {
		total += RemotePlayerHeaderSize
		if st.HasPose {
			total += countValidBones(st.Pose.Bones)*CompactBoneRecordSize + countValidBlends(st.Pose.Blends)*CompactBlendRecordSize
		}
	}

	out := make([]byte, RemoteStatesHeaderSize, total)
	binary.LittleEndian.PutUint64(out[0:8], latestSeq)
	binary.LittleEndian.PutUint16(out[8:10], uint16(len(states)))
	binary.LittleEndian.PutUint16(out[10:12], 0)

	for _, st := range states {
		var hdr [RemotePlayerHeaderSize]byte
		binary.LittleEndian.PutUint32(hdr[0:4], st.PlayerID)
		binary.LittleEndian.PutUint32(hdr[4:8], st.TransformSeq)
		binary.LittleEndian.PutUint32(hdr[8:12], st.PoseSeq)
		binary.LittleEndian.PutUint64(hdr[12:20], uint64(st.TimestampMs))
		if st.HasTransform {
			hdr[20] = 1
		}
		var boneCount, blendCount int
		if st.HasPose {
			hdr[21] = 1
			boneCount = countValidBones(st.Pose.Bones)
			blendCount = countValidBlends(st.Pose.Blends)
			if st.Pose.ApplyBlend || blendCount > 0 {
				binary.LittleEndian.PutUint16(hdr[26:28], uint16(CompactPoseFlagApplyBlend))
			}
		}
		binary.LittleEndian.PutUint16(hdr[22:24], uint16(boneCount))
		binary.LittleEndian.PutUint16(hdr[24:26], uint16(blendCount))

		binary.LittleEndian.PutUint32(hdr[28:32], math.Float32bits(st.Transform.Pos[0]))
		binary.LittleEndian.PutUint32(hdr[32:36], math.Float32bits(st.Transform.Pos[1]))
		binary.LittleEndian.PutUint32(hdr[36:40], math.Float32bits(st.Transform.Pos[2]))
		binary.LittleEndian.PutUint32(hdr[40:44], math.Float32bits(st.Transform.Rot[0]))
		binary.LittleEndian.PutUint32(hdr[44:48], math.Float32bits(st.Transform.Rot[1]))
		binary.LittleEndian.PutUint32(hdr[48:52], math.Float32bits(st.Transform.Rot[2]))
		binary.LittleEndian.PutUint32(hdr[52:56], math.Float32bits(st.Transform.Rot[3]))

		out = append(out, hdr[:]...)
		if st.HasPose {
			out = appendCompactBonesAndBlends(out, st.Pose)
		}
	}
	return out
}

// DecodeRemoteStatesSnapshot parses a Little-Endian PollRemoteStates buffer.
func DecodeRemoteStatesSnapshot(data []byte) (uint64, []RemotePlayerSnapshot, error) {
	if len(data) == 0 {
		return 0, nil, nil
	}
	if len(data) < RemoteStatesHeaderSize {
		return 0, nil, ErrInvalidRemoteStates
	}

	latestSeq := binary.LittleEndian.Uint64(data[0:8])
	count := int(binary.LittleEndian.Uint16(data[8:10]))
	off := RemoteStatesHeaderSize

	states := make([]RemotePlayerSnapshot, 0, count)
	for i := 0; i < count; i++ {
		if off+RemotePlayerHeaderSize > len(data) {
			return 0, nil, ErrInvalidRemoteStates
		}
		hdr := data[off : off+RemotePlayerHeaderSize]
		off += RemotePlayerHeaderSize

		st := RemotePlayerSnapshot{
			PlayerID:     binary.LittleEndian.Uint32(hdr[0:4]),
			TransformSeq: binary.LittleEndian.Uint32(hdr[4:8]),
			PoseSeq:      binary.LittleEndian.Uint32(hdr[8:12]),
			TimestampMs:  int64(binary.LittleEndian.Uint64(hdr[12:20])),
			HasTransform: hdr[20] != 0,
			HasPose:      hdr[21] != 0,
			Transform: Transform{
				Pos: [3]float32{
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[28:32])),
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[32:36])),
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[36:40])),
				},
				Rot: [4]float32{
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[40:44])),
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[44:48])),
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[48:52])),
					math.Float32frombits(binary.LittleEndian.Uint32(hdr[52:56])),
				},
			},
		}

		boneCount := int(binary.LittleEndian.Uint16(hdr[22:24]))
		blendCount := int(binary.LittleEndian.Uint16(hdr[24:26]))
		flags := uint32(binary.LittleEndian.Uint16(hdr[26:28]))
		bones, blends, consumed, err := decodeCompactBonesAndBlends(data[off:], boneCount, blendCount)
		if err != nil {
			return 0, nil, ErrInvalidRemoteStates
		}
		off += consumed

		if st.HasPose {
			st.Pose = HumanoidPoseFrame{
				TimestampMs: st.TimestampMs,
				Bones:       bones,
				Blends:      blends,
				ApplyBlend:  flags&CompactPoseFlagApplyBlend != 0,
			}
		}
		states = append(states, st)
	}
	if off != len(data) {
		return 0, nil, ErrInvalidRemoteStates
	}
	return latestSeq, states, nil
}
