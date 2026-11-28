package desktop

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeLoudPCM16(frames int, amplitude int16) []byte {
	samples := frames * botVoiceFrameSamples
	buf := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		val := amplitude
		if i%2 == 1 {
			val = -amplitude
		}
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(val))
	}
	return buf
}

func TestBotAudioWAVRoundTripAndResample(t *testing.T) {
	// 48kHz stereo WAV (0.1s = 4800 frames) -> should downsample cleanly to ~1600 samples 16kHz mono
	const rate = 48000
	const ch = 2
	const frames = 4800
	dataLen := frames * ch * 2
	wav := make([]byte, 44+dataLen)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+dataLen))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], ch)
	binary.LittleEndian.PutUint32(wav[24:28], rate)
	binary.LittleEndian.PutUint32(wav[28:32], rate*ch*2)
	binary.LittleEndian.PutUint16(wav[32:34], ch*2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(dataLen))

	for i := 0; i < frames; i++ {
		s := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/rate))
		off := 44 + i*4
		binary.LittleEndian.PutUint16(wav[off:off+2], uint16(s))
		binary.LittleEndian.PutUint16(wav[off+2:off+4], uint16(s))
	}

	pcm16k, err := decodeWAVToPCM16Mono16k(wav)
	if err != nil {
		t.Fatalf("decodeWAVToPCM16Mono16k failed: %v", err)
	}
	gotSamples := len(pcm16k) / 2
	if gotSamples < 1580 || gotSamples > 1620 {
		t.Fatalf("got %d resampled samples, want ~1600", gotSamples)
	}
	if rms := computePCM16RMS(pcm16k); rms < 0.2 {
		t.Fatalf("unexpectedly low resampled RMS: %f", rms)
	}

	repacked := encodePCM16ToWAV(pcm16k, botVoiceSampleRate)
	if len(repacked) != 44+len(pcm16k) {
		t.Fatalf("unexpected wav length %d", len(repacked))
	}
}

func TestBotAudioVADSilenceMaxDurationAndBoundedStore(t *testing.T) {
	var emitted []botUtteranceMeta
	p := newBotAudioPipeline(botAudioOptions{
		VADSilenceTimeout: 500 * time.Millisecond,
		VADMaxBytes:       botVoiceFrameBytes * 10, // small test hard-cut threshold (10 frames = 200ms)
		VADMinBytes:       botVoiceFrameBytes * 2,
		MaxUtterances:     3,
		MaxTotalBytes:     50000,
		OnUtteranceFn: func(meta botUtteranceMeta) {
			emitted = append(emitted, meta)
		},
		LookupPlayerNameFn: func(id uint32) string { return "Tester" },
	})

	loud := makeLoudPCM16(1, 10000)
	silence := make([]byte, botVoiceFrameBytes)

	t0 := time.Now()
	// 1. Continuous 10 loud frames -> triggers hard max_duration cut immediately without waiting for silence
	for i := 0; i < 10; i++ {
		p.ingestVADAt(2, loud, computePCM16RMS(loud), t0.Add(time.Duration(i*20)*time.Millisecond))
	}
	if len(emitted) != 1 || emitted[0].Reason != "max_duration" {
		t.Fatalf("expected 1 max_duration utterance, got %+v", emitted)
	}

	// 2. 4 loud frames + FlushExpired after 600ms silence -> triggers silence cut
	for i := 0; i < 4; i++ {
		p.ingestVADAt(2, loud, computePCM16RMS(loud), t0.Add(time.Duration(i*20)*time.Millisecond))
	}
	p.ingestVADAt(2, silence, 0, t0.Add(600*time.Millisecond))
	if len(emitted) != 2 || emitted[1].Reason != "silence" {
		t.Fatalf("expected 2nd silence utterance, got %+v", emitted)
	}

	// 3. Push 3 more utterances to exceed MaxUtterances=3 -> verifies oldest eviction
	for u := 0; u < 3; u++ {
		for i := 0; i < 4; i++ {
			p.ingestVADAt(3, loud, computePCM16RMS(loud), t0.Add(time.Duration(i*20)*time.Millisecond))
		}
		p.FlushExpired(t0.Add(2 * time.Second))
	}
	list := p.ListUtterances()
	if len(list) != 3 {
		t.Fatalf("bounded store len = %d, want 3", len(list))
	}
	// Oldest utterance (emitted[0]) must have been evicted
	if _, ok := p.GetUtteranceWAV(emitted[0].ID); ok {
		t.Fatalf("expected oldest utterance %s to be evicted", emitted[0].ID)
	}
	if wav, ok := p.GetUtteranceWAV(list[2].ID + ".wav"); !ok || len(wav) <= 44 {
		t.Fatalf("expected newest utterance WAV downloadable with .wav suffix")
	}
}

func TestBotAudioVADNoiseAndShortSpikeFiltering(t *testing.T) {
	var emitted []botUtteranceMeta
	p := newBotAudioPipeline(botAudioOptions{
		VADThreshold:      0.035,
		VADMinSpeech:      300 * time.Millisecond,
		VADSilenceTimeout: 500 * time.Millisecond,
		OnUtteranceFn: func(meta botUtteranceMeta) {
			emitted = append(emitted, meta)
		},
	})

	quietNoise := makeLoudPCM16(1, 655) // RMS ~ 0.02 < 0.035
	loudVoice := makeLoudPCM16(1, 8000) // RMS ~ 0.24 >= 0.035
	silence := make([]byte, botVoiceFrameBytes)

	t0 := time.Now()
	// 1. Low-volume noise should never activate VAD
	for i := 0; i < 20; i++ {
		p.ingestVADAt(7, quietNoise, computePCM16RMS(quietNoise), t0.Add(time.Duration(i*20)*time.Millisecond))
	}
	p.FlushExpired(t0.Add(2 * time.Second))
	if len(emitted) != 0 {
		t.Fatalf("expected quiet noise to be ignored, got %+v", emitted)
	}

	// 2. Short 40ms spike + 400ms trailing silence + expiry should be discarded (voiced=40ms < 300ms)
	t1 := t0.Add(3 * time.Second)
	for i := 0; i < 2; i++ {
		p.ingestVADAt(7, loudVoice, computePCM16RMS(loudVoice), t1.Add(time.Duration(i*20)*time.Millisecond))
	}
	for i := 2; i < 22; i++ {
		p.ingestVADAt(7, silence, 0, t1.Add(time.Duration(i*20)*time.Millisecond))
	}
	p.FlushExpired(t1.Add(1500 * time.Millisecond))
	if len(emitted) != 0 {
		t.Fatalf("expected short 40ms spike to be discarded, got %+v", emitted)
	}

	// 3. >= 300ms voiced speech (16 frames = 320ms) + long trailing frames (450ms < 500ms) -> emitted & trimmed
	t2 := t0.Add(6 * time.Second)
	for i := 0; i < 16; i++ {
		p.ingestVADAt(7, loudVoice, computePCM16RMS(loudVoice), t2.Add(time.Duration(i*20)*time.Millisecond))
	}
	for i := 0; i < 22; i++ {
		p.ingestVADAt(7, silence, 0, t2.Add(time.Duration((16+i)*20)*time.Millisecond))
	}
	p.FlushExpired(t2.Add(2 * time.Second))
	if len(emitted) != 1 {
		t.Fatalf("expected 1 valid utterance, got %+v", emitted)
	}
	// 320ms voiced + max 120ms kept trailing silence = 440ms
	if emitted[0].DurationMs > 460 || emitted[0].DurationMs < 320 {
		t.Fatalf("expected trimmed utterance duration in [320, 460]ms, got %dms", emitted[0].DurationMs)
	}
}

func TestBotAudioTTSPlaybackInterruptAndHTTPEndpoints(t *testing.T) {
	var (
		mu       sync.Mutex
		sentPkts int
		rmsVals  []float64
	)

	p := newBotAudioPipeline(botAudioOptions{
		FrameInterval: 2 * time.Millisecond,
		SendVoiceFn: func(flags uint16, payload []byte) error {
			mu.Lock()
			sentPkts++
			mu.Unlock()
			return nil
		},
		OnLocalRMSFn: func(rms float64, speaking bool) {
			mu.Lock()
			rmsVals = append(rmsVals, rms)
			mu.Unlock()
		},
	})
	p.Start()
	defer p.Stop()

	// Enqueue 50 frames (1s speech @2ms test interval = 100ms) then immediately interrupt with 2 frames
	longPCM := makeLoudPCM16(50, 9000)
	p.EnqueuePCM16(longPCM, false)
	time.Sleep(10 * time.Millisecond)

	shortPCM := makeLoudPCM16(2, 12000)
	durMs, frames, _ := p.EnqueuePCM16(shortPCM, true)
	if durMs != 40 || frames != 2 {
		t.Fatalf("unexpected short clip metrics: durMs=%d frames=%d", durMs, frames)
	}
	time.Sleep(40 * time.Millisecond)

	mu.Lock()
	totalSent := sentPkts
	hasNonZeroRMS := false
	lastRMS := -1.0
	for _, v := range rmsVals {
		if v > 0.1 {
			hasNonZeroRMS = true
		}
		lastRMS = v
	}
	mu.Unlock()

	if totalSent >= 45 {
		t.Fatalf("interrupt failed to abort long clip early (sent=%d frames)", totalSent)
	}
	if !hasNonZeroRMS || lastRMS != 0 {
		t.Fatalf("expected non-zero RMS during speech and 0 at end (hasNonZero=%v last=%f)", hasNonZeroRMS, lastRMS)
	}

	// Test HTTP voice endpoints
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:      filepath.Join(tmp, "client_config.json"),
		BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer b.Stop()

	wavBytes := encodePCM16ToWAV(makeLoudPCM16(3, 8000), botVoiceSampleRate)
	b.botAudio.storeUtterance(&storedBotUtterance{
		Meta: botUtteranceMeta{ID: "utt-test-1", PlayerID: 2, DurationMs: 60, Bytes: len(wavBytes)},
		WAV:  wavBytes,
	})

	handler := b.botGateway.Handler()
	tok := b.botAuthToken()

	recList := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/bot/voice/utterances", nil)
	reqList.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), "utt-test-1") {
		t.Fatalf("GET utterances failed: %d %s", recList.Code, recList.Body.String())
	}

	recDL := httptest.NewRecorder()
	reqDL := httptest.NewRequest(http.MethodGet, "/api/v1/bot/voice/utterances/utt-test-1.wav", nil)
	reqDL.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusOK || recDL.Header().Get("Content-Type") != "audio/wav" || len(recDL.Body.Bytes()) != len(wavBytes) {
		t.Fatalf("GET utterance wav failed: %d len=%d", recDL.Code, len(recDL.Body.Bytes()))
	}

	// Speak when disconnected -> 409 conflict guidance
	speakBody, _ := json.Marshal(map[string]any{
		"wavBase64": base64.StdEncoding.EncodeToString(wavBytes),
	})
	recSpeak := httptest.NewRecorder()
	reqSpeak := httptest.NewRequest(http.MethodPost, "/api/v1/bot/voice/speak", strings.NewReader(string(speakBody)))
	reqSpeak.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recSpeak, reqSpeak)
	if recSpeak.Code != http.StatusConflict {
		t.Fatalf("POST speak while disconnected = %d, want 409", recSpeak.Code)
	}

	recStop := httptest.NewRecorder()
	reqStop := httptest.NewRequest(http.MethodPost, "/api/v1/bot/voice/stop", nil)
	reqStop.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(recStop, reqStop)
	if recStop.Code != http.StatusOK {
		t.Fatalf("POST voice/stop = %d, want 200", recStop.Code)
	}
}
