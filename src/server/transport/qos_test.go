package transport

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/shared/protocol"
)

func TestVoiceDropsOldestAndExpiresWithoutBlockingOtherTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newWSSession(nil)
		dropped := 0
		s.onDrop = func() { dropped++ }
		send := func(seq uint32) {
			frame := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
				Version: protocol.ProtocolVersion, MsgType: protocol.MsgVoice, SeqNum: seq,
			}, []byte("voice"))
			if !s.SendBinary(frame) {
				t.Fatalf("rejected fresh voice %d", seq)
			}
		}
		for i := range wsBinaryQueueSize {
			s.SendBinary([]byte{byte(i)})
		}
		for i := range wsVoiceQueueSize + 2 {
			send(uint32(i))
		}
		first, _, err := protocol.DecodeBinaryFrame(s.takeVoice())
		if err != nil || first.SeqNum != 2 || dropped != 2 {
			t.Fatalf("first queued voice = %v, drops = %d, err = %v", first, dropped, err)
		}
		time.Sleep(wsVoiceMaxAge)
		send(100)
		fresh, _, err := protocol.DecodeBinaryFrame(s.takeVoice())
		if err != nil || fresh.SeqNum != 100 || dropped != wsVoiceQueueSize+1 {
			t.Fatalf("stale voice replayed or miscounted: %v, drops = %d", fresh, dropped)
		}
		if s.pressure.motionInterval(time.Now()) != time.Second/15 {
			t.Fatal("voice backlog should lower this receiver's motion rate")
		}
	})
}

func TestQoSBudgetAndRecovery(t *testing.T) {
	l := newDownloadLimiter(10)
	now := l.start
	check := func(want int64) {
		t.Helper()
		if got := l.rate(now); got != want {
			t.Fatalf("download budget = %d B/s, want %d", got, want)
		}
	}
	check(1187500)
	l.record(now, 500, time.Millisecond, false)
	check(1048000)
	l.record(now, 100000, time.Millisecond, true)
	check(648000)
	l.record(now, 100, severeWrite, false)
	check(250000)
	l.record(now, 200000, time.Millisecond, true)
	check(0)
	now = now.Add(time.Second)
	check(500000)
	now = now.Add(2 * time.Second)
	check(1187500)
	l.setUplink(20)
	check(2375000)
	l.setUplink(0)
	check(-1)
}

func TestConcurrentRangeDownloadsShareBudgetAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newDownloadLimiter(10)
		body := bytes.Repeat([]byte("vrm"), 250000)
		var wg sync.WaitGroup
		start := time.Now()
		for range 2 {
			wg.Go(func() {
				r := httptest.NewRequest(http.MethodGet, "/asset", nil)
				r.Header.Set("Range", "bytes=50-593799")
				w := httptest.NewRecorder()
				http.ServeContent(l.wrap(w, r), r, "asset.vrm", time.Time{}, bytes.NewReader(body))
				if w.Code != http.StatusPartialContent || !bytes.Equal(w.Body.Bytes(), body[50:593800]) {
					t.Error("range response corrupted")
				}
			})
		}
		wg.Wait()
		// Together the bodies equal one second of idle bandwidth. The first
		// chunk can start immediately and the last costs at most 20 ms.
		if elapsed := time.Since(start); elapsed < 980*time.Millisecond || elapsed > time.Second {
			t.Fatalf("combined transfer time = %v", elapsed)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := l.grant(ctx, 8192); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled download got %v", err)
		}
	})
}

func TestSlowReceiverFlushesLatestPoseAfterCooldown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	ready := make(chan *wsSession, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		s := newWSSession(conn)
		s.pressure.observe(time.Now(), severeWrite)
		ready <- s
		s.writeLoop(ctx)
	}))
	defer srv.Close()
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var s *wsSession
	select {
	case s = <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	read := func(want uint32) {
		t.Helper()
		_, payload, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		frame, _, err := protocol.DecodeBinaryFrame(payload)
		if err != nil || frame.SeqNum != want {
			t.Fatalf("received %v, want seq %d, err %v", frame, want, err)
		}
	}
	send := func(seq uint32) {
		s.SendBinary(protocol.EncodeTransformFrame(1, seq, protocol.Transform{}))
	}
	start := time.Now()
	send(1)
	read(1)
	send(2)
	send(3)
	s.SendBinary(protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version: protocol.ProtocolVersion, MsgType: protocol.MsgVoice, SeqNum: 4,
	}, []byte("voice")))
	read(4)
	read(3)
	if time.Since(start) < time.Second/15 {
		t.Fatal("motion was not paced")
	}
}

func TestSaturatedUplinkPausesThenResumesDownloads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newDownloadLimiter(10)
		now := time.Now()
		for id := range uint32(42) {
			l.trackMotion(motionStream{key: rtFrameKey{playerID: id, msgType: protocol.MsgVMCOSC}}, 4300)
		}
		interval := l.motionInterval(now)
		if interval < 150*time.Millisecond {
			t.Fatalf("unbounded motion round: %v", interval)
		}
		l.record(now, 300000, 0, false)
		if l.motionInterval(now) <= interval {
			t.Fatal("voice did not reduce pose budget")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			n, err := l.grant(t.Context(), 1024)
			if err != nil || n != 1024 {
				t.Errorf("resume: n=%d err=%v", n, err)
			}
		}()
		time.Sleep(500 * time.Millisecond)
		select {
		case <-done:
			t.Fatal("saturated connection kept downloading")
		default:
		}
		time.Sleep(600 * time.Millisecond)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("download did not resume")
		}
		if l.motionInterval(time.Now()) != 0 {
			t.Fatal("inactive streams still count against the uplink")
		}
	})
}
