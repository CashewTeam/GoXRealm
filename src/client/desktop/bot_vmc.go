package desktop

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"sync"
)

const flagBridgeExternalVMC uint16 = 0x0010

var (
	oscBundlePrefix = []byte("#bundle\x00")
	oscVmcPrefix    = []byte("/VMC/")
)

// isValidVMCPacket verifies lightweight OSC/VMC framing (#bundle\0 or /VMC/) without duplicating
// full TypeScript OSC decoding in Go.
func isValidVMCPacket(pkt []byte) bool {
	if len(pkt) < 8 || len(pkt) > 65535 {
		return false
	}
	return bytes.HasPrefix(pkt, oscBundlePrefix) || bytes.HasPrefix(pkt, oscVmcPrefix)
}

// botVMCReceiver listens on a loopback UDP socket (default 127.0.0.1:39539) and forwards
// validated raw VMC/OSC packets straight through the bridge WebSocket to the frontend decoder.
type botVMCReceiver struct {
	onPacket func(rawOSC []byte)

	mu         sync.Mutex
	conn       net.PacketConn
	listenAddr string
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

func newBotVMCReceiver(onPacket func(rawOSC []byte)) *botVMCReceiver {
	return &botVMCReceiver{onPacket: onPacket}
}

func (r *botVMCReceiver) Start(addr string) (string, error) {
	normAddr, err := validateLoopbackListenAddr(addr)
	if err != nil {
		return "", err
	}

	r.mu.Lock()
	if r.conn != nil {
		cur := r.listenAddr
		r.mu.Unlock()
		return cur, nil
	}
	conn, err := net.ListenPacket("udp", normAddr)
	if err != nil {
		r.mu.Unlock()
		return "", fmt.Errorf("监听 UDP VMC %s 失败: %w", normAddr, err)
	}
	stopCh := make(chan struct{})
	boundAddr := conn.LocalAddr().String()
	r.conn = conn
	r.listenAddr = boundAddr
	r.stopCh = stopCh
	r.wg.Add(1)
	r.mu.Unlock()

	go r.readLoop(conn, stopCh)
	return boundAddr, nil
}

func (r *botVMCReceiver) Stop() error {
	r.mu.Lock()
	conn := r.conn
	stopCh := r.stopCh
	r.conn = nil
	r.listenAddr = ""
	r.stopCh = nil
	r.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if conn != nil {
		_ = conn.Close()
	}
	r.wg.Wait()
	return nil
}

func (r *botVMCReceiver) IsRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conn != nil
}

func (r *botVMCReceiver) Addr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listenAddr
}

func (r *botVMCReceiver) readLoop(conn net.PacketConn, stopCh <-chan struct{}) {
	defer r.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			select {
			case <-stopCh:
				return
			default:
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
		}
		if !isValidVMCPacket(buf[:n]) {
			continue
		}
		if r.onPacket != nil {
			pkt := append([]byte(nil), buf[:n]...)
			r.onPacket(pkt)
		}
	}
}
