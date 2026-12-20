package protocol

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func assertCloseF32(t *testing.T, got, want, tol float32, label string) {
	t.Helper()
	if math.Abs(float64(got-want)) > float64(tol) {
		t.Fatalf("%s: got %v, want %v (tol=%v)", label, got, want, tol)
	}
}

func assertQuatClose(t *testing.T, got, want [4]float32, label string) {
	t.Helper()
	for i := 0; i < 4; i++ {
		assertCloseF32(t, got[i], want[i], 1e-5, label)
	}
}

func TestVMCBundleRoundTripAndThumbAliases(t *testing.T) {
	in := HumanoidPoseFrame{
		TimestampMs: 1764258000123,
		Bones: []HumanoidBonePose{
			{
				Bone:   BoneHips,
				HasPos: true,
				Pos:    [3]float32{0.2, 0.95, 0.3},
				Rot:    [4]float32{0.0, 0.5, 0.0, 0.8660254},
			},
			{
				Bone: BoneLeftUpperArm,
				Rot:  [4]float32{0.0, 0.0, -0.574, 0.819},
			},
			{
				Bone: BoneLeftThumbMetacarpal,
				Rot:  [4]float32{0, -0.1, 0, 0.9949874},
			},
			{
				Bone: BoneLeftThumbProximal,
				Rot:  [4]float32{0, -0.2, 0, 0.9797959},
			},
			{
				Bone: BoneRightThumbMetacarpal,
				Rot:  [4]float32{0.1, 0, 0, 0.9949874},
			},
			{
				Bone: BoneRightThumbProximal,
				Rot:  [4]float32{0.2, 0, 0, 0.9797959},
			},
		},
		Blends: []HumanoidBlendValue{
			{Preset: BlendBlink, Value: 0.75},
			{Preset: BlendHappy, Value: 0.5},
		},
		CustomBlends: map[string]float32{
			"CustomSmile": 0.65,
		},
	}

	bundle := EncodePoseToVMCBundle(in)
	if !bytes.HasPrefix(bundle, []byte("#bundle\x00")) {
		t.Fatalf("expected #bundle\\0 prefix, got %q", bundle[:8])
	}

	// Verify Unity HumanBodyBones thumb names and reflectX wire coordinates match oscVmc.ts
	for _, wantName := range []string{
		"LeftThumbProximal",
		"LeftThumbIntermediate",
		"RightThumbProximal",
		"RightThumbIntermediate",
		"Joy",
		"Blink",
	} {
		if !bytes.Contains(bundle, []byte(wantName)) {
			t.Fatalf("expected wire bundle to contain %q", wantName)
		}
	}

	out, err := DecodeVMCBundleToPose(bundle, in.TimestampMs)
	if err != nil {
		t.Fatalf("DecodeVMCBundleToPose: %v", err)
	}
	if len(out.Bones) != len(in.Bones) {
		t.Fatalf("bone count = %d, want %d", len(out.Bones), len(in.Bones))
	}
	for i := range in.Bones {
		if out.Bones[i].Bone != in.Bones[i].Bone {
			t.Fatalf("bone[%d] = %d, want %d", i, out.Bones[i].Bone, in.Bones[i].Bone)
		}
		assertQuatClose(t, out.Bones[i].Rot, in.Bones[i].Rot, "bone rot")
	}
	assertCloseF32(t, out.Bones[0].Pos[0], 0.2, 1e-5, "hips x")
	assertCloseF32(t, out.Bones[0].Pos[1], 0.95, 1e-5, "hips y")
	assertCloseF32(t, out.Bones[0].Pos[2], 0.3, 1e-5, "hips z")

	if len(out.Blends) != 2 || out.Blends[0].Preset != BlendBlink || out.Blends[1].Preset != BlendHappy {
		t.Fatalf("unexpected decoded blends: %+v", out.Blends)
	}
	assertCloseF32(t, out.CustomBlends["CustomSmile"], 0.65, 1e-5, "CustomSmile")
	if !out.ApplyBlend {
		t.Fatal("expected ApplyBlend=true")
	}
}

func TestVMCReflectXMatchesOscVmcTS(t *testing.T) {
	// Matches oscVmc.test.ts:
	// Unity LeftUpperArm arm-down: qz > 0 -> VRM 1.0 RH qz < 0
	assertQuatClose(t, ReflectXQuaternion([4]float32{0, 0, 0.574, 0.819}), [4]float32{0, 0, -0.574, 0.819}, "arm-down")
	// Unity LeftLowerArm elbow-bend: +Y -> -Y
	assertQuatClose(t, ReflectXQuaternion([4]float32{0, 0.3, 0, 0.954}), [4]float32{0, -0.3, 0, 0.954}, "elbow-bend")
	// Unity LeftUpperLeg kick-forward: qx < 0 preserved
	assertQuatClose(t, ReflectXQuaternion([4]float32{-0.25, 0, 0, 0.968}), [4]float32{-0.25, 0, 0, 0.968}, "leg-kick")
	// Hips position: RH [0.2, 0.95, 0.3] <-> Unity LH [-0.2, 0.95, 0.3]
	pos := ReflectXPosition([3]float32{0.2, 0.95, 0.3})
	if pos != [3]float32{-0.2, 0.95, 0.3} {
		t.Fatalf("ReflectXPosition = %v, want [-0.2, 0.95, 0.3]", pos)
	}
}

func TestDecodeVMCBundleNestedSingleAndCaseInsensitiveBlends(t *testing.T) {
	inner := EncodePoseToVMCBundle(HumanoidPoseFrame{
		Bones: []HumanoidBonePose{
			{Bone: BoneHead, Rot: [4]float32{0.1, -0.2, 0.3, 0.92736185}},
		},
	})

	// Wrap inner #bundle inside an outer #bundle alongside a case-insensitive blend and single message
	blendMsg := encodeOSCBlendVal("JOY", 0.8)
	blendL := encodeOSCBlendVal("BLINK_L", 0.4)
	outer := make([]byte, 16+4+len(inner)+4+len(blendMsg)+4+len(blendL))
	copy(outer[0:8], oscBundleHeader)
	binary.BigEndian.PutUint32(outer[12:16], 1)
	off := 16
	for _, elem := range [][]byte{inner, blendMsg, blendL} {
		binary.BigEndian.PutUint32(outer[off:off+4], uint32(len(elem)))
		off += 4
		copy(outer[off:], elem)
		off += len(elem)
	}

	out, err := DecodeVMCBundleToPose(outer, 42)
	if err != nil {
		t.Fatalf("nested decode: %v", err)
	}
	if len(out.Bones) != 1 || out.Bones[0].Bone != BoneHead {
		t.Fatalf("unexpected nested bones: %+v", out.Bones)
	}
	assertQuatClose(t, out.Bones[0].Rot, [4]float32{0.1, -0.2, 0.3, 0.92736185}, "nested head rot")
	if len(out.Blends) != 2 || out.Blends[0].Preset != BlendHappy || out.Blends[1].Preset != BlendBlinkLeft {
		t.Fatalf("unexpected case-insensitive blends: %+v", out.Blends)
	}

	// Single OSC message (non-bundle)
	single := encodeOSCBonePos(BoneSpine, [3]float32{0, 0, 0}, [4]float32{0, 0.1, 0, 0.9949874})
	outSingle, err := DecodeVMCBundleToPose(single, 99)
	if err != nil {
		t.Fatalf("single message decode: %v", err)
	}
	if len(outSingle.Bones) != 1 || outSingle.Bones[0].Bone != BoneSpine {
		t.Fatalf("unexpected single message bones: %+v", outSingle.Bones)
	}
	assertQuatClose(t, outSingle.Bones[0].Rot, [4]float32{0, -0.1, 0, 0.9949874}, "single spine reflectX")

	if _, err := DecodeVMCBundleToPose([]byte("bad"), 0); err == nil {
		t.Fatal("expected short OSC packet to fail")
	}
}

func TestCompactPoseAndRemoteStatesRoundTrip(t *testing.T) {
	pose := HumanoidPoseFrame{
		TimestampMs: 123456789,
		Bones: []HumanoidBonePose{
			{Bone: BoneHips, HasPos: true, Pos: [3]float32{0.1, 0.9, -0.2}, Rot: [4]float32{0, 0, 0, 1}},
			{Bone: BoneRightHand, Rot: [4]float32{0.1, 0.2, 0.3, 0.92736185}},
		},
		Blends: []HumanoidBlendValue{
			{Preset: BlendAa, Value: 0.42},
		},
		ApplyBlend: true,
	}

	compact := EncodeCompactPoseFrame(pose)
	wantLen := CompactPoseHeaderSize + 2*CompactBoneRecordSize + 1*CompactBlendRecordSize
	if len(compact) != wantLen {
		t.Fatalf("compact len = %d, want %d", len(compact), wantLen)
	}
	decodedPose, err := DecodeCompactPoseFrame(compact)
	if err != nil {
		t.Fatalf("DecodeCompactPoseFrame: %v", err)
	}
	if decodedPose.TimestampMs != pose.TimestampMs || !decodedPose.ApplyBlend {
		t.Fatalf("unexpected compact pose header: %+v", decodedPose)
	}
	if len(decodedPose.Bones) != 2 || decodedPose.Bones[1].Bone != BoneRightHand {
		t.Fatalf("unexpected compact bones: %+v", decodedPose.Bones)
	}
	assertQuatClose(t, decodedPose.Bones[1].Rot, pose.Bones[1].Rot, "compact rightHand")
	assertCloseF32(t, decodedPose.Blends[0].Value, 0.42, 1e-5, "compact blend aa")

	// Empty snapshot encodes to nil and decodes cleanly
	if empty := EncodeRemoteStatesSnapshot(10, nil); empty != nil {
		t.Fatalf("expected nil for empty snapshot, got %d bytes", len(empty))
	}
	if seq, states, err := DecodeRemoteStatesSnapshot(nil); err != nil || seq != 0 || len(states) != 0 {
		t.Fatalf("unexpected empty decode: seq=%d states=%d err=%v", seq, len(states), err)
	}

	// Non-empty multi-player snapshot
	inStates := []RemotePlayerSnapshot{
		{
			PlayerID:     7,
			TransformSeq: 12,
			PoseSeq:      34,
			TimestampMs:  123456789,
			HasTransform: true,
			HasPose:      true,
			Transform:    Transform{Pos: [3]float32{1.5, 0, -2.5}, Rot: [4]float32{0, 0.7071068, 0, 0.7071068}},
			Pose:         pose,
		},
		{
			PlayerID:     9,
			TransformSeq: 3,
			TimestampMs:  123456790,
			HasTransform: true,
			HasPose:      false,
			Transform:    DefaultTransform(),
		},
	}

	buf := EncodeRemoteStatesSnapshot(88, inStates)
	gotSeq, gotStates, err := DecodeRemoteStatesSnapshot(buf)
	if err != nil {
		t.Fatalf("DecodeRemoteStatesSnapshot: %v", err)
	}
	if gotSeq != 88 || len(gotStates) != 2 {
		t.Fatalf("got seq=%d count=%d, want seq=88 count=2", gotSeq, len(gotStates))
	}
	if gotStates[0].PlayerID != 7 || !gotStates[0].HasPose || len(gotStates[0].Pose.Bones) != 2 {
		t.Fatalf("unexpected state[0]: %+v", gotStates[0])
	}
	if gotStates[1].PlayerID != 9 || gotStates[1].HasPose || !gotStates[1].HasTransform {
		t.Fatalf("unexpected state[1]: %+v", gotStates[1])
	}

	// Truncated inputs must fail cleanly
	if _, err := DecodeCompactPoseFrame(compact[:len(compact)-1]); err == nil {
		t.Fatal("expected truncated compact pose to fail")
	}
	if _, _, err := DecodeRemoteStatesSnapshot(buf[:len(buf)-1]); err == nil {
		t.Fatal("expected truncated remote states to fail")
	}
}

func TestPackedVMCReconstructsBonesAndKeepsExtensionData(t *testing.T) {
	frame := HumanoidPoseFrame{
		Bones: []HumanoidBonePose{
			{Bone: BoneHips, HasPos: true, Pos: [3]float32{.125, .92, -.2}, Rot: [4]float32{0, 0, 0, 1}},
			{Bone: BoneLeftThumbMetacarpal, Rot: [4]float32{0, -.7071068, 0, .7071068}},
		},
		CustomBlends: map[string]float32{"GrinCustom": .25},
		ApplyBlend:   true,
	}
	original := EncodePoseToVMCBundle(frame)
	packed, ok := PackVMC(original)
	if !ok || len(packed) >= len(original) {
		t.Fatal("pose not packed")
	}
	bundle, ok := UnpackVMC(packed)
	if !ok {
		t.Fatal("pose not unpacked")
	}
	got, err := DecodeVMCBundleToPose(bundle, 0)
	if err != nil || len(got.Bones) != 2 || got.Bones[0].Pos != frame.Bones[0].Pos || !got.ApplyBlend || got.CustomBlends["GrinCustom"] != .25 {
		t.Fatalf("pose or custom blend lost: %+v %v", got, err)
	}
	for i, b := range got.Bones {
		if b.Bone != frame.Bones[i].Bone {
			t.Fatalf("bone alias changed: %v", b.Bone)
		}
		for axis, q := range b.Rot {
			assertCloseF32(t, q, frame.Bones[i].Rot[axis], 1.0/32768, "smallest three rotation")
		}
	}
	// Remove the single-byte Apply marker and part of the custom value.
	if _, ok := UnpackVMC(packed[:len(packed)-2]); ok {
		t.Fatal("truncated extension accepted")
	}
	if _, ok := PackVMC([]byte("not a VMC bundle")); ok {
		t.Fatal("unknown OSC must pass through unchanged")
	}
}

func TestPoseDeltasSurviveDroppedUpdates(t *testing.T) {
	var encoder PoseEncoder
	var decoder PoseDecoder
	now := time.Now()
	encode := func(seq uint32, weight float32, elapsed time.Duration) (BinaryHeader, []byte, []byte) {
		t.Helper()
		frame := HumanoidPoseFrame{
			Bones: []HumanoidBonePose{
				{Bone: BoneHips, HasPos: true, Pos: [3]float32{weight, 1, 0}, Rot: [4]float32{0, 0, 0, 1}},
				{Bone: BoneHead, Rot: [4]float32{0, 0, -0.5, 0.8660254}},
				{Bone: BoneLeftHand, Rot: [4]float32{-0.8, 0.6, 0, 0}},
			},
			Blends:     []HumanoidBlendValue{{Preset: BlendBlink, Value: weight}},
			ApplyBlend: true,
		}
		packed, ok := PackVMC(EncodePoseToVMCBundle(frame))
		if !ok || len(packed) != 8+13+7+7+6+1 {
			t.Fatalf("unexpected packing: %x", packed)
		}
		h := BinaryHeader{MsgType: MsgVMCOSC, Flags: FlagPackedVMC, SeqNum: seq}
		wire := encoder.Encode(EncodeBinaryFrame(h, packed), now.Add(elapsed))
		header, payload, err := DecodeBinaryFrame(wire)
		if err != nil {
			t.Fatal(err)
		}
		want, ok := UnpackVMC(packed)
		if !ok {
			t.Fatal("invalid full pose")
		}
		return header, payload, want
	}
	key, base, _ := encode(1, 0, 0)
	encode(2, 0.25, 40*time.Millisecond)
	h, delta, want := encode(3, 0.75, 80*time.Millisecond)
	if h.Flags != FlagPackedVMC|FlagPoseDelta || len(delta) >= len(base) {
		t.Fatal("expected smaller delta")
	}
	if _, ok := decoder.Decode(h, delta); ok {
		t.Fatal("missing baseline accepted")
	}
	if _, ok := decoder.Decode(key, base); !ok {
		t.Fatal("keyframe rejected")
	}
	if _, ok := decoder.Decode(h, delta[:len(delta)-1]); ok {
		t.Fatal("truncated delta accepted")
	}
	got, ok := decoder.Decode(h, delta)
	if !ok || !bytes.Equal(got, want) {
		t.Fatal("dropped intermediate delta changed pose")
	}
	pose, err := DecodeVMCBundleToPose(got, 0)
	if err != nil || len(pose.Blends) != 1 || pose.Blends[0].Value != 0.75 || !pose.ApplyBlend {
		t.Fatalf("blink lost: %+v", pose)
	}
	next, full, _ := encode(4, 0.5, time.Second)
	if next.Flags != FlagPackedVMC {
		t.Fatal("periodic keyframe missing")
	}
	if _, ok := decoder.Decode(next, full); !ok {
		t.Fatal("new baseline rejected")
	}
	if _, ok := decoder.Decode(h, delta); ok {
		t.Fatal("stale delta accepted")
	}
	raw := EncodeBinaryFrame(BinaryHeader{MsgType: MsgVMCOSC, SeqNum: 5}, []byte("external OSC"))
	encoder.Encode(raw, now.Add(time.Second+40*time.Millisecond))
	resumed, _, _ := encode(6, 0.5, time.Second+80*time.Millisecond)
	if resumed.Flags != FlagPackedVMC {
		t.Fatal("delta incorrectly spans raw OSC frame")
	}
}
