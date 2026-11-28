package desktop

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
)

func TestResolveStreamingZipformerModelFiles(t *testing.T) {
	dir := t.TempDir()
	if _, _, _, _, err := resolveStreamingZipformerModelFiles(dir); err == nil {
		t.Fatal("expected error when tokens.txt is missing")
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.txt"), []byte("<blk> 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := resolveStreamingZipformerModelFiles(dir); err == nil {
		t.Fatal("expected error when encoder/decoder/joiner are missing")
	}

	encFull := filepath.Join(dir, "encoder-epoch-99-avg-1.onnx")
	decFull := filepath.Join(dir, "decoder-epoch-99-avg-1.onnx")
	joinFull := filepath.Join(dir, "joiner-epoch-99-avg-1.onnx")
	for _, p := range []string{encFull, decFull, joinFull} {
		if err := os.WriteFile(p, []byte("onnx"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e1, d1, j1, tok1, err := resolveStreamingZipformerModelFiles(dir)
	if err != nil || e1 != encFull || d1 != decFull || j1 != joinFull || !strings.HasSuffix(tok1, "tokens.txt") {
		t.Fatalf("resolve full zipformer failed: (%q, %q, %q, %q) err=%v", e1, d1, j1, tok1, err)
	}

	encInt8 := filepath.Join(dir, "encoder-epoch-99-avg-1.int8.onnx")
	joinInt8 := filepath.Join(dir, "joiner-epoch-99-avg-1.int8.onnx")
	for _, p := range []string{encInt8, joinInt8} {
		if err := os.WriteFile(p, []byte("int8"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e2, d2, j2, _, err := resolveStreamingZipformerModelFiles(dir)
	if err != nil || e2 != encInt8 || d2 != decFull || j2 != joinInt8 {
		t.Fatalf("expected int8 encoder/joiner + fp32 decoder, got (%q, %q, %q) err=%v", e2, d2, j2, err)
	}
}

func TestEncodePCM16ToFloat32LEAndTranscriptFilter(t *testing.T) {
	pcm := make([]byte, 4)
	negSample := int16(-32768)
	binary.LittleEndian.PutUint16(pcm[0:2], uint16(16384))
	binary.LittleEndian.PutUint16(pcm[2:4], uint16(negSample))

	raw := encodePCM16ToFloat32LE(pcm)
	if len(raw) != 8 {
		t.Fatalf("len(float32le) = %d, want 8", len(raw))
	}
	s0 := math.Float32frombits(binary.LittleEndian.Uint32(raw[0:4]))
	s1 := math.Float32frombits(binary.LittleEndian.Uint32(raw[4:8]))
	if math.Abs(float64(s0-0.5)) > 1e-5 || math.Abs(float64(s1+1.0)) > 1e-5 {
		t.Fatalf("normalized float32 = (%v, %v), want (0.5, -1.0)", s0, s1)
	}

	if isMeaningfulTranscript("") || isMeaningfulTranscript("  ... 。，！？  ") {
		t.Fatal("expected empty / punctuation-only text to be rejected")
	}
	if !isMeaningfulTranscript("你好!") || !isMeaningfulTranscript("hi 123") {
		t.Fatal("expected Chinese/alphanumeric text to be accepted")
	}
}

func TestBotASRManagerOnlineMockWebSocketMultiplayerAndSyntheticSilence(t *testing.T) {
	var (
		mu       sync.Mutex
		connIdx  int
		doneSeen int
	)

	mockOnlineASR := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "bye")

		mu.Lock()
		connIdx++
		myIdx := connIdx
		mu.Unlock()

		var (
			audioBytes   int
			sentPartial  bool
			sentFinal    bool
			zeroRunBytes int
		)
		for {
			mt, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if mt == websocket.MessageText && string(data) == "Done" {
				mu.Lock()
				doneSeen++
				mu.Unlock()
				_ = conn.Close(websocket.StatusNormalClosure, "Done")
				return
			}
			if mt != websocket.MessageBinary {
				continue
			}
			audioBytes += len(data)
			allZero := true
			for _, b := range data {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				zeroRunBytes += len(data)
			} else {
				zeroRunBytes = 0
			}

			if !sentPartial && audioBytes >= 320*4*3 {
				sentPartial = true
				txt := "玩家甲正在说"
				if myIdx == 2 {
					txt = "玩家乙也在"
				}
				msg, _ := json.Marshal(map[string]any{"text": txt, "segment": 0, "is_final": false})
				_ = conn.Write(r.Context(), websocket.MessageText, msg)
			}
			// Trigger final once synthetic zero-silence arrives after voiced speech.
			if sentPartial && !sentFinal && zeroRunBytes >= 1600*4 {
				sentFinal = true
				txt := "玩家甲正在说话测试。"
				if myIdx == 2 {
					txt = "玩家乙也在测试。"
				}
				msg, _ := json.Marshal(map[string]any{"text": txt, "segment": 0, "is_final": true})
				_ = conn.Write(r.Context(), websocket.MessageText, msg)
			}
		}
	}))
	defer mockOnlineASR.Close()

	wsURL := "ws" + strings.TrimPrefix(mockOnlineASR.URL, "http")
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "bot_client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		Edition:         "bot",
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	cfg := clientcore.DefaultBotConfig()
	cfg.AsrEnabled = true
	cfg.AsrWsUrl = wsURL
	cfg.AsrVadThreshold = 0.035
	cfg.AsrMinSpeechMs = 100
	cfg.AsrVadSilenceMs = 300
	if err := b.botASR.Start(cfg); err != nil {
		t.Fatalf("botASR.Start failed: %v", err)
	}

	// 1. Quiet noise below 0.035 must NOT open any WS connection.
	quiet := makeLoudPCM16(1, 500) // ~0.015 < 0.035
	for i := 0; i < 6; i++ {
		b.botASR.IngestVoiceFrame(99, "QuietNoise", 0, 1, quiet, computePCM16RMS(quiet))
	}
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	openedAfterNoise := connIdx
	mu.Unlock()
	if openedAfterNoise != 0 {
		t.Fatalf("expected 0 WS connections for quiet noise, got %d", openedAfterNoise)
	}

	// 2. Concurrent speech from 2 players, then stop sending frames -> synthetic silence finalizes both!
	loud := makeLoudPCM16(1, 8000)
	loudRMS := computePCM16RMS(loud)
	for i := 0; i < 8; i++ { // 160ms >= 100ms
		b.botASR.IngestVoiceFrame(2, "Alice", 0, 1, loud, loudRMS)
		b.botASR.IngestVoiceFrame(3, "Bob", 0, 2, loud, loudRMS)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		events, _, _, _ := b.botGateway.pollEventsFiltered(0, 50, map[string]bool{"voice_asr": true}, false, false)
		if len(events) >= 2 {
			state := b.botGateway.buildStatePayload(context.Background(), 10, false)
			trs, ok := state["recentTranscripts"].([]botVoiceTranscript)
			if !ok || len(trs) < 2 {
				t.Fatalf("expected >=2 recentTranscripts in state payload, got %#v", state["recentTranscripts"])
			}
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("timed out waiting for concurrent multiplayer streaming transcripts via synthetic silence")
}

func TestBotASRRealOnlineSidecarLiveInference(t *testing.T) {
	binPath := filepath.Join("..", "..", "..", "assets", "asr", "sherpa-onnx-online-websocket-server.exe")
	modelDir := filepath.Join("..", "..", "..", "assets", "asr", "streaming-zipformer-zh-en")
	if _, err := os.Stat(binPath); err != nil {
		t.Skip("local sherpa-onnx-online-websocket-server.exe not present; skipping live smoke test")
	}
	if _, _, _, _, err := resolveStreamingZipformerModelFiles(modelDir); err != nil {
		t.Skip("local Zipformer model not present; skipping live smoke test")
	}

	mgr := newBotASRManager(nil, nil)
	cfg := clientcore.DefaultBotConfig()
	cfg.AsrEnabled = true
	cfg.AsrBinPath = binPath
	cfg.AsrModelDir = modelDir
	cfg.AsrNumThreads = 2
	cfg.AsrVadSilenceMs = 500

	if err := mgr.Start(cfg); err != nil {
		t.Fatalf("real online sidecar Start failed: %v", err)
	}
	defer mgr.Stop()

	st := mgr.Status()
	if !st.Running || st.Endpoint == "" {
		t.Fatalf("expected running online sidecar status, got %+v", st)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, st.Endpoint, nil)
	if err != nil {
		t.Fatalf("dial real online sidecar failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "Done")

	// Stream 1 second of 16kHz float32 audio + 0.5s silence, then send "Done".
	f32 := encodePCM16ToFloat32LE(makeLoudPCM16(50, 4000))
	if err := conn.Write(ctx, websocket.MessageBinary, f32); err != nil {
		t.Fatalf("send audio to online sidecar failed: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageBinary, make([]byte, 8000*4)); err != nil {
		t.Fatalf("send silence to online sidecar failed: %v", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte("Done")); err != nil {
		t.Fatalf("send Done to online sidecar failed: %v", err)
	}
	t.Logf("live Zipformer sidecar ready at %s (model=%s)", st.Endpoint, st.ModelFile)
}
