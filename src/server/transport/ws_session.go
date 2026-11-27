package transport

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	wsReadLimitBytes   = 1 << 20 // 1 MiB (VRM models go over HTTP)
	wsTextQueueSize    = 64
	wsBinaryQueueSize  = 64
	wsWriteTimeout     = 5 * time.Second
	wsHandshakeTimeout = 10 * time.Second
)

// wsSession wraps a single WebSocket connection and implements core.Sender
// with separate queues for reliable signaling text and droppable realtime binary frames.
type wsSession struct {
	conn *websocket.Conn

	textCh chan []byte
	binCh  chan []byte

	closeOnce sync.Once
	done      chan struct{}
}

func newWSSession(conn *websocket.Conn) *wsSession {
	conn.SetReadLimit(wsReadLimitBytes)
	return &wsSession{
		conn:   conn,
		textCh: make(chan []byte, wsTextQueueSize),
		binCh:  make(chan []byte, wsBinaryQueueSize),
		done:   make(chan struct{}),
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
	case s.binCh <- data:
		return true
	default:
		// Slow client protection: drop realtime frame instead of stalling room broadcast.
		return false
	}
}

func (s *wsSession) Close(reason string) error {
	var err error
	s.closeOnce.Do(func() {
		close(s.done)
		err = s.conn.Close(websocket.StatusNormalClosure, reason)
	})
	return err
}

func (s *wsSession) writeLoop(ctx context.Context) {
	defer s.Close("write_loop_exit")
	for {
		// Prioritize reliable text signaling frames over realtime binary frames.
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
		}
	}
}

func (s *wsSession) writeFrame(parent context.Context, typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(parent, wsWriteTimeout)
	defer cancel()
	return s.conn.Write(ctx, typ, data)
}
