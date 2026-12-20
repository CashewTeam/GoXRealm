package core

import (
	"testing"
	"time"

	"vrmlanserver/src/shared/protocol"
)

func TestTransformPacerWakesWithoutWaitingForHeartbeat(t *testing.T) {
	now := time.Now()
	interval := time.Second / 25
	tf := protocol.DefaultTransform()
	frame := func(x float32) []byte {
		tf.Pos[0] = x
		return protocol.EncodeTransformFrame(1, 1, tf)
	}
	var p transformPacer
	p.sent(frame(0), now)
	if wait := p.wait(frame(0), now.Add(interval), interval); wait != 560*time.Millisecond {
		t.Fatalf("idle wait %v", wait)
	}
	if wait := p.wait(frame(0.002), now.Add(2*interval), interval); wait > 0 {
		t.Fatal("movement delayed by heartbeat")
	}
	p.sent(frame(0.002), now)
	if wait := p.wait(frame(0.004), now.Add(interval), interval); wait != time.Second/15-interval {
		t.Fatalf("slow movement wait %v", wait)
	}
	if wait := p.wait(frame(0.05), now.Add(interval), interval); wait > 0 {
		t.Fatal("normal movement too slow")
	}
	if wait := p.wait(frame(2), now.Add(time.Millisecond), interval); wait > 0 {
		t.Fatal("teleport delayed")
	}
	tf.Rot = [4]float32{0, 0, 0, -1}
	if wait := p.wait(frame(0.002), now.Add(interval), interval); wait <= interval {
		t.Fatal("equivalent quaternion registered as movement")
	}
	tf.Rot = [4]float32{0, 0.02, 0, 0.9998}
	if wait := p.wait(frame(0.002), now.Add(interval), interval); wait > 0 {
		t.Fatal("rotation delayed by heartbeat")
	}
}
