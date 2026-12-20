package transport

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/shared/protocol"
)

const (
	wsReadLimitBytes   = 4 << 20 // 4 MiB for burst XR mesh sync envelopes
	wsTextQueueSize    = 256
	wsBinaryQueueSize  = 64
	wsVoiceQueueSize   = 32
	wsVoiceMaxAge      = 80 * time.Millisecond
	wsVoiceBurst       = 4
	wsWriteTimeout     = 5 * time.Second
	wsHandshakeTimeout = 10 * time.Second
)

type rtFrameKey struct {
	playerID uint32
	msgType  uint8
}

type voiceFrame struct {
	data   []byte
	queued time.Time
}

// Each receiver has its own queues. Only the writer touches pressure and the socket.
type wsSession struct {
	conn      *websocket.Conn
	downloads *downloadLimiter
	onDrop    func()
	pressure  linkPressure

	textCh chan []byte
	binCh  chan []byte
	wake   chan struct{}

	mu          sync.Mutex
	latestRT    map[rtFrameKey][]byte
	pendingKeys map[rtFrameKey][]byte
	voice       [wsVoiceQueueSize]voiceFrame
	voiceHead   int
	voiceCount  int

	closeOnce sync.Once
	done      chan struct{}
}

func newWSSession(conn *websocket.Conn) *wsSession {
	if conn != nil {
		conn.SetReadLimit(wsReadLimitBytes)
	}
	return &wsSession{
		conn:        conn,
		textCh:      make(chan []byte, wsTextQueueSize),
		binCh:       make(chan []byte, wsBinaryQueueSize),
		latestRT:    make(map[rtFrameKey][]byte),
		pendingKeys: make(map[rtFrameKey][]byte),
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
}

func (s *wsSession) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *wsSession) SendText(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case <-s.done:
		return errors.New("session closed")
	case s.textCh <- cp:
		s.notify()
		return nil
	default:
		_ = s.Close("send_queue_overflow")
		return errors.New("text send queue full")
	}
}

func (s *wsSession) SendBinary(data []byte) bool {
	select {
	case <-s.done:
		return false
	default:
	}

	if hdr, _, err := protocol.DecodeBinaryFrame(data); err == nil {
		switch hdr.MsgType {
		case protocol.MsgTransform, protocol.MsgVMCOSC:
			key := rtFrameKey{playerID: hdr.PlayerID, msgType: hdr.MsgType}
			s.downloads.trackMotion(motionStream{receiver: s.done, key: key}, len(data))
			s.mu.Lock()
			first := len(s.latestRT) == 0
			// A keyframe can be replaced by a newer keyframe, but never by
			// a delta which still needs it. Both are drained under one lock.
			if hdr.MsgType == protocol.MsgVMCOSC {
				if hdr.Flags != protocol.FlagPackedVMC|protocol.FlagPoseDelta {
					delete(s.pendingKeys, key)
				} else if previous := s.latestRT[key]; previous != nil && s.pendingKeys[key] == nil {
					prev, _, _ := protocol.DecodeBinaryFrame(previous)
					if prev.Flags == protocol.FlagPackedVMC {
						s.pendingKeys[key] = previous
					}
				}
			}
			s.latestRT[key] = data
			s.mu.Unlock()
			if first {
				s.notify()
			}
			return true
		case protocol.MsgVoice:
			s.enqueueVoice(data)
			return true
		}
	}
	select {
	case s.binCh <- data:
		s.notify()
		return true
	default:
		return false
	}
}

func (s *wsSession) enqueueVoice(data []byte) {
	s.mu.Lock()
	now := time.Now()
	full := s.voiceCount == len(s.voice)
	if full {
		s.voiceHead = (s.voiceHead + 1) % len(s.voice)
		s.voiceCount--
	}
	tail := (s.voiceHead + s.voiceCount) % len(s.voice)
	s.voice[tail] = voiceFrame{data: data, queued: now}
	s.voiceCount++
	s.mu.Unlock()
	if full {
		if s.onDrop != nil {
			s.onDrop()
		}
		s.downloads.record(now, 0, wsVoiceMaxAge, false)
	}
	s.notify()
}

func (s *wsSession) takeVoice() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.voiceCount == 0 {
		return nil
	}
	now := time.Now()
	for s.voiceCount > 0 {
		frame := s.voice[s.voiceHead]
		s.voice[s.voiceHead] = voiceFrame{}
		s.voiceHead = (s.voiceHead + 1) % len(s.voice)
		s.voiceCount--
		age := now.Sub(frame.queued)
		s.pressure.observe(now, age)
		if age >= slowWrite {
			s.downloads.record(now, 0, age, false)
		}
		if age < wsVoiceMaxAge {
			return frame.data
		}
		if s.onDrop != nil {
			s.onDrop()
		}
	}
	return nil
}

// Snapshot only the keys. Frames waiting behind a slow write can still be replaced.
func (s *wsSession) motionKeys(keys []rtFrameKey) []rtFrameKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.latestRT {
		keys = append(keys, k)
	}
	return keys
}

func (s *wsSession) takeMotion(key rtFrameKey) (baseline, frame []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	frame = s.latestRT[key]
	baseline = s.pendingKeys[key]
	delete(s.pendingKeys, key)
	delete(s.latestRT, key)
	return baseline, frame
}

func (s *wsSession) Close(reason string) error {
	var err error
	s.closeOnce.Do(func() {
		close(s.done)
		if s.conn != nil {
			err = s.conn.Close(websocket.StatusNormalClosure, reason)
		}
	})
	return err
}

func (s *wsSession) writeLoop(ctx context.Context) {
	defer s.Close("write_loop_exit")
	var batch []rtFrameKey
	var lastBatch time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		default:
		}

		// Bound each turn so neither a voice burst nor a mesh upload can
		// starve signaling, miscellaneous binary frames or the next pose.
		wrote := false
		for range wsVoiceBurst {
			frame := s.takeVoice()
			if frame == nil {
				break
			}
			if s.writeFrame(ctx, websocket.MessageBinary, frame) != nil {
				return
			}
			wrote = true
		}
		select {
		case data := <-s.textCh:
			if s.writeFrame(ctx, websocket.MessageText, data) != nil {
				return
			}
			wrote = true
		default:
		}
		select {
		case data := <-s.binCh:
			if s.writeFrame(ctx, websocket.MessageBinary, data) != nil {
				return
			}
			wrote = true
		default:
		}

		now := time.Now()
		interval := max(s.pressure.motionInterval(now), s.downloads.motionInterval(now))
		wait := interval - now.Sub(lastBatch)
		if len(batch) == 0 && wait <= 0 {
			batch = s.motionKeys(batch)
			if len(batch) > 0 {
				lastBatch = now
			}
		}
		if len(batch) > 0 {
			last := len(batch) - 1
			baseline, frame := s.takeMotion(batch[last])
			batch = batch[:last]
			if baseline != nil && s.writeFrame(ctx, websocket.MessageBinary, baseline) != nil {
				return
			}
			if s.writeFrame(ctx, websocket.MessageBinary, frame) != nil {
				return
			}
			continue
		}
		if wrote {
			continue
		}

		// A final coalesced pose must be delivered even if the sender stops.
		var due <-chan time.Time
		if wait > 0 {
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				timer.Reset(wait)
			}
			due = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case <-s.wake:
		case <-due:
		}
	}
}

func (s *wsSession) writeFrame(parent context.Context, typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(parent, wsWriteTimeout)
	defer cancel()
	start := time.Now()
	err := s.conn.Write(ctx, typ, data)
	now := time.Now()
	delay := now.Sub(start)
	s.pressure.observe(now, delay)
	motion := false
	if typ == websocket.MessageBinary {
		hdr, _, decodeErr := protocol.DecodeBinaryFrame(data)
		motion = decodeErr == nil && (hdr.MsgType == protocol.MsgVMCOSC || hdr.MsgType == protocol.MsgTransform)
	}
	s.downloads.record(now, len(data)+8, delay, motion)
	return err
}
