package core

import (
	"math"
	"time"

	"vrmlanserver/src/shared/protocol"
)

// Only the root transform is paced. Head, hand and expression samples keep
// their independent VMC cadence. Compare to the last transmitted transform
// so sub-millimetre motion accumulates instead of drifting indefinitely.
type transformPacer struct {
	last protocol.Transform
	at   time.Time
	idle bool
}

func (p *transformPacer) wait(frame []byte, now time.Time, interval time.Duration) time.Duration {
	if interval <= 0 || p.at.IsZero() {
		return 0
	}
	elapsed := now.Sub(p.at)
	current, err := protocol.DecodeTransformPayload(frame[protocol.BinaryHeaderSize:])
	if err != nil {
		return interval - elapsed
	}
	var distance2, rotation2, opposite2 float64
	for i, x := range current.Pos {
		d := float64(x - p.last.Pos[i])
		distance2 += d * d
	}
	// q and -q represent the same rotation. The shorter chord is
	// approximately half the angle in radians for small movements.
	for i, x := range current.Rot {
		diff, sum := float64(x-p.last.Rot[i]), float64(x+p.last.Rot[i])
		rotation2 += diff * diff
		opposite2 += sum * sum
	}
	rotation2 = min(rotation2, opposite2)
	const stillAngle = 0.05 * math.Pi / 360
	if distance2 < 0.0005*0.0005 && rotation2 < stillAngle*stillAngle {
		p.idle = true
		return max(interval, 600*time.Millisecond) - elapsed
	}
	if p.idle || distance2 >= 0.5*0.5 || rotation2 >= 0.06 {
		return 0
	}
	seconds := elapsed.Seconds()
	const slowAngle = 15 * math.Pi / 360
	if distance2 < 0.15*0.15*seconds*seconds && rotation2 < slowAngle*slowAngle*seconds*seconds {
		interval = max(interval, time.Second/15)
	}
	return interval - elapsed
}

func (p *transformPacer) sent(frame []byte, now time.Time) {
	p.last, _ = protocol.DecodeTransformPayload(frame[protocol.BinaryHeaderSize:])
	p.at = now
	p.idle = false
}
