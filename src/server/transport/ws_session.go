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
	wsWriteTimeout     = 5 * time.Second
	wsHandshakeTimeout = 10 * time.Second
)

type rtFrameKey struct {
	playerID uint32
	msgType  uint8
}

// wsSession wraps a single WebSocket connection and implements core.Sender
// with separate queues for reliable signaling text, FIFO voice/misc binary frames,
// and latest-wins conflated realtime Transform/VMC frames per remote player.
type wsSession struct {
	conn *websocket.Conn

	textCh chan []byte
	binCh  chan []byte

	latestMu sync.Mutex
	latestRT map[rtFrameKey][]byte
	rtNotify chan struct{}

	closeOnce sync.Once
	done      chan struct{}
}

func newWSSession(conn *websocket.Conn) *wsSession {
	if conn != nil {
		conn.SetReadLimit(wsReadLimitBytes)
	}
	return &wsSession{
		conn:     conn,
		textCh:   make(chan []byte, wsTextQueueSize),
		binCh:    make(chan []byte, wsBinaryQueueSize),
		latestRT: make(map[rtFrameKey][]byte),
		rtNotify: make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
}

func (s *wsSession) SendText(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case <-s.done:
		return errors.New("session closed")
	case s.textCh <- cp:
		return nil
	default:
		// Reliable queue full -> slow/dead client.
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

	if hdr, _, err := protocol.DecodeBinaryFrame(data); err == nil &&
		(hdr.MsgType == protocol.MsgTransform || hdr.MsgType == protocol.MsgVMCOSC) {
		key := rtFrameKey{playerID: hdr.PlayerID, msgType: hdr.MsgType}
		s.latestMu.Lock()
		s.latestRT[key] = data
		s.latestMu.Unlock()
		select {
		case s.rtNotify <- struct{}{}:
		default:
		}
		return true
	}

	select {
	case <-s.done:
		return false
	case s.binCh <- data:
		return true
	default:
		// Slow client protection: drop realtime voice/misc frame instead of stalling room broadcast.
		return false
	}
}

func (s *wsSession) takeLatestRT() [][]byte {
	s.latestMu.Lock()
	if len(s.latestRT) == 0 {
		s.latestMu.Unlock()
		return nil
	}
	batch := make([][]byte, 0, len(s.latestRT))
	for k, frame := range s.latestRT {
		batch = append(batch, frame)
		delete(s.latestRT, k)
	}
	s.latestMu.Unlock()
	return batch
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
	flushLatestRT := func() bool {
		for {
			batch := s.takeLatestRT()
			if len(batch) == 0 {
				return true
			}
			for _, frame := range batch {
				// Keep reliable text signaling prioritized between batch writes.
				select {
				case data := <-s.textCh:
					if err := s.writeFrame(ctx, websocket.MessageText, data); err != nil {
						return false
					}
				default:
				}
				if err := s.writeFrame(ctx, websocket.MessageBinary, frame); err != nil {
					return false
				}
			}
		}
	}

	for {
		// 1. Prioritize reliable text signaling frames.
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case data := <-s.textCh:
			if err := s.writeFrame(ctx, websocket.MessageText, data); err != nil {
				return
			}
			continue
		default:
		}

		// 2. Drain FIFO audio/custom binary frames.
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case data := <-s.binCh:
			if err := s.writeFrame(ctx, websocket.MessageBinary, data); err != nil {
				return
			}
			continue
		default:
		}

		// 3. Flush latest conflated Transform/VMC frames per peer.
		if !flushLatestRT() {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case data := <-s.textCh:
			if err := s.writeFrame(ctx, websocket.MessageText, data); err != nil {
				return
			}
		case data := <-s.binCh:
			if err := s.writeFrame(ctx, websocket.MessageBinary, data); err != nil {
				return
			}
		case <-s.rtNotify:
			if !flushLatestRT() {
				return
			}
		}
	}
}

func (s *wsSession) writeFrame(parent context.Context, typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(parent, wsWriteTimeout)
	defer cancel()
	return s.conn.Write(ctx, typ, data)
}
