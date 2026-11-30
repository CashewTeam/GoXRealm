package desktop

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"vrmlanserver/src/shared/protocol"
)

const (
	botVoiceSampleRate       = 16000
	botVoiceFrameSamples     = 320
	botVoiceFrameBytes       = botVoiceFrameSamples * 2 // 640 bytes = 20ms mono 16kHz PCM16LE
	botVADThreshold          = 0.020
	botVADMinSpeechMs        = 200
	botVADSilenceTimeout     = 500 * time.Millisecond
	botVADTrailingKeepBytes  = 6 * botVoiceFrameBytes      // keep 120ms trailing silence after last voiced frame
	botVADMaxUtteranceBytes  = 25 * botVoiceSampleRate * 2 // 25s max single utterance = 800,000 bytes
	botVADMinUtteranceBytes  = 3 * botVoiceFrameBytes      // >= 60ms hard byte floor
	botMaxUtterances         = 20
	botMaxUtteranceTotalSize = 10 * 1024 * 1024 // 10 MB cap across all stored WAVs
)

type botUtteranceMeta struct {
	ID          string                 `json:"id"`
	PlayerID    uint32                 `json:"playerId"`
	Name        string                 `json:"name"`
	Reason      string                 `json:"reason"`
	DurationMs  int                    `json:"durationMs"`
	Bytes       int                    `json:"bytes"`
	SampleRate  int                    `json:"sampleRate"`
	Channels    int                    `json:"channels"`
	DownloadURL string                 `json:"downloadUrl"`
	StartedAt   int64                  `json:"startedAt"`
	EndedAt     int64                  `json:"endedAt"`
	NearbyWorld *botNearbyWorldContext `json:"nearbyWorld,omitempty"`
}

type storedBotUtterance struct {
	Meta botUtteranceMeta
	WAV  []byte
}

type vadPlayerBuffer struct {
	playerID      uint32
	active        bool
	pcm           []byte
	voicedBytes   int
	lastVoicedEnd int
	startedAt     time.Time
	lastVoiceAt   time.Time
}

type ttsClip struct {
	pcm    []byte
	cancel chan struct{}
	once   sync.Once
}

func (c *ttsClip) stop() {
	c.once.Do(func() {
		close(c.cancel)
	})
}

type botAudioOptions struct {
	FrameInterval      time.Duration
	VADThreshold       float64
	VADMinSpeech       time.Duration
	VADSilenceTimeout  time.Duration
	VADMaxBytes        int
	VADMinBytes        int
	MaxUtterances      int
	MaxTotalBytes      int
	SendVoiceFn        func(flags uint16, payload []byte) error
	OnLocalRMSFn       func(rms float64, speaking bool)
	OnVoicePCMFn       func(playerID uint32, seq uint32, pcm []byte, rms float64)
	OnUtteranceFn      func(meta botUtteranceMeta)
	LookupPlayerNameFn func(playerID uint32) string
}

// botAudioPipeline handles soundcard-free incoming remote voice PCM/VAD segmentation
// and paced 20ms outgoing TTS PCM16 frames with bounded memory and instant interrupt.
type botAudioPipeline struct {
	frameInterval     time.Duration
	vadThreshold      float64
	vadMinVoicedBytes int
	vadSilenceTimeout time.Duration
	vadMaxBytes       int
	vadMinBytes       int
	maxUtterances     int
	maxTotalBytes     int

	sendVoiceFn        func(flags uint16, payload []byte) error
	onLocalRMSFn       func(rms float64, speaking bool)
	onVoicePCMFn       func(playerID uint32, seq uint32, pcm []byte, rms float64)
	onUtteranceFn      func(meta botUtteranceMeta)
	lookupPlayerNameFn func(playerID uint32) string

	lifeMu  sync.Mutex
	running bool
	stopCh  chan struct{}
	wg      sync.WaitGroup

	vadMu         sync.Mutex
	playerBuffers map[uint32]*vadPlayerBuffer

	storeMu    sync.RWMutex
	utterances []*storedBotUtterance
	uttByID    map[string]*storedBotUtterance
	totalBytes int

	ttsMu      sync.Mutex
	ttsQueue   []*ttsClip
	ttsCurrent *ttsClip
	ttsSignal  chan struct{}
}

func newBotAudioPipeline(opts botAudioOptions) *botAudioPipeline {
	p := &botAudioPipeline{
		frameInterval:      opts.FrameInterval,
		vadThreshold:       opts.VADThreshold,
		vadSilenceTimeout:  opts.VADSilenceTimeout,
		vadMaxBytes:        opts.VADMaxBytes,
		vadMinBytes:        opts.VADMinBytes,
		maxUtterances:      opts.MaxUtterances,
		maxTotalBytes:      opts.MaxTotalBytes,
		sendVoiceFn:        opts.SendVoiceFn,
		onLocalRMSFn:       opts.OnLocalRMSFn,
		onVoicePCMFn:       opts.OnVoicePCMFn,
		onUtteranceFn:      opts.OnUtteranceFn,
		lookupPlayerNameFn: opts.LookupPlayerNameFn,
		playerBuffers:      make(map[uint32]*vadPlayerBuffer),
		uttByID:            make(map[string]*storedBotUtterance),
		ttsSignal:          make(chan struct{}, 1),
	}
	if p.frameInterval <= 0 {
		p.frameInterval = 20 * time.Millisecond
	}
	if p.vadThreshold <= 0 {
		p.vadThreshold = botVADThreshold
	}
	if p.vadSilenceTimeout <= 0 {
		p.vadSilenceTimeout = botVADSilenceTimeout
	}
	if p.vadMaxBytes <= 0 {
		p.vadMaxBytes = botVADMaxUtteranceBytes
	}
	if p.vadMinBytes <= 0 {
		p.vadMinBytes = botVADMinUtteranceBytes
	}
	if opts.VADMinSpeech > 0 {
		p.vadMinVoicedBytes = int(opts.VADMinSpeech.Milliseconds()) * botVoiceSampleRate * 2 / 1000
		if p.vadMinVoicedBytes < botVoiceFrameBytes {
			p.vadMinVoicedBytes = botVoiceFrameBytes
		}
	} else if opts.VADMinBytes > 0 {
		p.vadMinVoicedBytes = opts.VADMinBytes
	} else {
		p.vadMinVoicedBytes = botVADMinSpeechMs * botVoiceSampleRate * 2 / 1000
	}
	if p.maxUtterances <= 0 {
		p.maxUtterances = botMaxUtterances
	}
	if p.maxTotalBytes <= 0 {
		p.maxTotalBytes = botMaxUtteranceTotalSize
	}
	return p
}

func (p *botAudioPipeline) Start() {
	p.lifeMu.Lock()
	if p.running {
		p.lifeMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	p.stopCh = stopCh
	p.running = true
	p.wg.Add(2)
	p.lifeMu.Unlock()

	go p.vadSweeperLoop(stopCh)
	go p.ttsWorkerLoop(stopCh)
}

func (p *botAudioPipeline) Stop() {
	p.lifeMu.Lock()
	if !p.running {
		p.lifeMu.Unlock()
		return
	}
	stopCh := p.stopCh
	p.stopCh = nil
	p.running = false
	p.lifeMu.Unlock()

	p.StopSpeaking()
	close(stopCh)
	p.wg.Wait()
}

func (p *botAudioPipeline) vadSweeperLoop(stopCh <-chan struct{}) {
	defer p.wg.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case now := <-ticker.C:
			p.FlushExpired(now)
		}
	}
}

// IngestRemoteVoice processes a decrypted incoming MsgVoice payload.
func (p *botAudioPipeline) IngestRemoteVoice(playerID uint32, seq uint32, flags uint16, payload []byte) {
	if playerID == 0 || (flags&0x000f) != protocol.FlagVoicePCM16 || len(payload) < 2 {
		return
	}
	// Drop odd trailing byte if malformed
	evenLen := len(payload) &^ 1
	if evenLen == 0 {
		return
	}
	pcm := payload[:evenLen]
	rms := computePCM16RMS(pcm)

	if p.onVoicePCMFn != nil {
		p.onVoicePCMFn(playerID, seq, pcm, rms)
	}

	p.ingestVADAt(playerID, pcm, rms, time.Now())
}

func (p *botAudioPipeline) ingestVADAt(playerID uint32, pcm []byte, rms float64, now time.Time) {
	var finalized *storedBotUtterance

	p.vadMu.Lock()
	buf, ok := p.playerBuffers[playerID]
	if !ok {
		buf = &vadPlayerBuffer{playerID: playerID}
		p.playerBuffers[playerID] = buf
	}

	if rms >= p.vadThreshold {
		if !buf.active {
			buf.active = true
			buf.pcm = buf.pcm[:0]
			buf.voicedBytes = 0
			buf.lastVoicedEnd = 0
			buf.startedAt = now
		}
		buf.lastVoiceAt = now
		buf.voicedBytes += len(pcm)
		buf.pcm = append(buf.pcm, pcm...)
		buf.lastVoicedEnd = len(buf.pcm)
		if len(buf.pcm) >= p.vadMaxBytes {
			finalized = p.finalizeBufferLocked(buf, "max_duration", now)
		}
	} else if buf.active {
		if now.Sub(buf.lastVoiceAt) >= p.vadSilenceTimeout {
			finalized = p.finalizeBufferLocked(buf, "silence", now)
		} else {
			buf.pcm = append(buf.pcm, pcm...)
			if len(buf.pcm) >= p.vadMaxBytes {
				finalized = p.finalizeBufferLocked(buf, "max_duration", now)
			}
		}
	}
	p.vadMu.Unlock()

	if finalized != nil {
		p.storeUtterance(finalized)
	}
}

// SetVADSilenceTimeout updates the trailing silence cut threshold dynamically.
func (p *botAudioPipeline) SetVADSilenceTimeout(d time.Duration) {
	if d < 250*time.Millisecond {
		d = 250 * time.Millisecond
	} else if d > 3000*time.Millisecond {
		d = 3000 * time.Millisecond
	}
	p.vadMu.Lock()
	p.vadSilenceTimeout = d
	p.vadMu.Unlock()
}

// SetVADParams updates RMS gate, minimum voiced duration, and trailing silence timeout.
func (p *botAudioPipeline) SetVADParams(threshold float64, minSpeech, silenceTimeout time.Duration) {
	if threshold <= 0 {
		threshold = botVADThreshold
	} else if threshold < 0.005 {
		threshold = 0.005
	} else if threshold > 0.5 {
		threshold = 0.5
	}
	if minSpeech <= 0 {
		minSpeech = botVADMinSpeechMs * time.Millisecond
	} else if minSpeech < 100*time.Millisecond {
		minSpeech = 100 * time.Millisecond
	} else if minSpeech > 2000*time.Millisecond {
		minSpeech = 2000 * time.Millisecond
	}
	if silenceTimeout <= 0 {
		silenceTimeout = botVADSilenceTimeout
	} else if silenceTimeout < 250*time.Millisecond {
		silenceTimeout = 250 * time.Millisecond
	} else if silenceTimeout > 3000*time.Millisecond {
		silenceTimeout = 3000 * time.Millisecond
	}
	minVoicedBytes := int(minSpeech.Milliseconds()) * botVoiceSampleRate * 2 / 1000
	if minVoicedBytes < botVoiceFrameBytes {
		minVoicedBytes = botVoiceFrameBytes
	}
	p.vadMu.Lock()
	p.vadThreshold = threshold
	p.vadMinVoicedBytes = minVoicedBytes
	p.vadSilenceTimeout = silenceTimeout
	p.vadMu.Unlock()
}

// FlushExpired finalizes any active VAD buffers whose trailing silence exceeded vadSilenceTimeout.
func (p *botAudioPipeline) FlushExpired(now time.Time) int {
	var flushed []*storedBotUtterance

	p.vadMu.Lock()
	for _, buf := range p.playerBuffers {
		if buf.active && now.Sub(buf.lastVoiceAt) >= p.vadSilenceTimeout {
			if item := p.finalizeBufferLocked(buf, "silence", now); item != nil {
				flushed = append(flushed, item)
			}
		}
	}
	p.vadMu.Unlock()

	for _, item := range flushed {
		p.storeUtterance(item)
	}
	return len(flushed)
}

func (p *botAudioPipeline) finalizeBufferLocked(buf *vadPlayerBuffer, reason string, endedAt time.Time) *storedBotUtterance {
	if !buf.active {
		return nil
	}
	buf.active = false
	voicedBytes := buf.voicedBytes
	lastVoicedEnd := buf.lastVoicedEnd
	buf.voicedBytes = 0
	buf.lastVoicedEnd = 0
	if voicedBytes < p.vadMinVoicedBytes || len(buf.pcm) < p.vadMinBytes {
		buf.pcm = nil
		return nil
	}
	pcmCopy := append([]byte(nil), buf.pcm...)
	startedAt := buf.startedAt
	buf.pcm = nil

	if lastVoicedEnd > 0 && lastVoicedEnd+botVADTrailingKeepBytes < len(pcmCopy) {
		pcmCopy = pcmCopy[:lastVoicedEnd+botVADTrailingKeepBytes]
	}
	if len(pcmCopy) > p.vadMaxBytes {
		pcmCopy = pcmCopy[:p.vadMaxBytes]
	}
	wav := encodePCM16ToWAV(pcmCopy, botVoiceSampleRate)
	durationMs := (len(pcmCopy) * 1000) / (botVoiceSampleRate * 2)
	id := generateUtteranceID(buf.playerID)

	name := fmt.Sprintf("Player #%d", buf.playerID)
	if p.lookupPlayerNameFn != nil {
		if resolved := p.lookupPlayerNameFn(buf.playerID); resolved != "" {
			name = resolved
		}
	}

	return &storedBotUtterance{
		Meta: botUtteranceMeta{
			ID:          id,
			PlayerID:    buf.playerID,
			Name:        name,
			Reason:      reason,
			DurationMs:  durationMs,
			Bytes:       len(wav),
			SampleRate:  botVoiceSampleRate,
			Channels:    1,
			DownloadURL: fmt.Sprintf("/api/v1/bot/voice/utterances/%s.wav", id),
			StartedAt:   startedAt.UnixMilli(),
			EndedAt:     endedAt.UnixMilli(),
		},
		WAV: wav,
	}
}

func (p *botAudioPipeline) storeUtterance(item *storedBotUtterance) {
	if item == nil {
		return
	}
	p.storeMu.Lock()
	p.utterances = append(p.utterances, item)
	p.uttByID[item.Meta.ID] = item
	p.totalBytes += len(item.WAV)

	for len(p.utterances) > p.maxUtterances || (len(p.utterances) > 1 && p.totalBytes > p.maxTotalBytes) {
		oldest := p.utterances[0]
		p.utterances = p.utterances[1:]
		delete(p.uttByID, oldest.Meta.ID)
		p.totalBytes -= len(oldest.WAV)
	}
	if len(p.utterances) == 1 && p.totalBytes > p.maxTotalBytes {
		// Even a single item should respect hard cap if maxTotalBytes was set tiny
		only := p.utterances[0]
		p.utterances = nil
		delete(p.uttByID, only.Meta.ID)
		p.totalBytes = 0
		p.storeMu.Unlock()
		return
	}
	p.storeMu.Unlock()

	if p.onUtteranceFn != nil {
		p.onUtteranceFn(item.Meta)
	}
}

func (p *botAudioPipeline) ListUtterances() []botUtteranceMeta {
	p.storeMu.RLock()
	defer p.storeMu.RUnlock()
	out := make([]botUtteranceMeta, 0, len(p.utterances))
	for _, u := range p.utterances {
		out = append(out, u.Meta)
	}
	return out
}

func (p *botAudioPipeline) GetUtteranceWAV(id string) ([]byte, bool) {
	norm := stringsTrimWavSuffix(id)
	p.storeMu.RLock()
	defer p.storeMu.RUnlock()
	u, ok := p.uttByID[norm]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), u.WAV...), true
}

// EnqueuePCM16 queues 16kHz mono PCM16LE audio for 20ms paced transmission.
func (p *botAudioPipeline) EnqueuePCM16(pcm16LE []byte, interrupt bool) (durationMs int, frames int, queueLen int) {
	evenLen := len(pcm16LE) &^ 1
	if evenLen == 0 {
		return 0, 0, 0
	}
	cp := append([]byte(nil), pcm16LE[:evenLen]...)
	clip := &ttsClip{
		pcm:    cp,
		cancel: make(chan struct{}),
	}
	frames = (evenLen + botVoiceFrameBytes - 1) / botVoiceFrameBytes
	durationMs = frames * 20

	p.ttsMu.Lock()
	if interrupt {
		if p.ttsCurrent != nil {
			p.ttsCurrent.stop()
		}
		for _, q := range p.ttsQueue {
			q.stop()
		}
		p.ttsQueue = nil
	}
	p.ttsQueue = append(p.ttsQueue, clip)
	queueLen = len(p.ttsQueue)
	p.ttsMu.Unlock()

	select {
	case p.ttsSignal <- struct{}{}:
	default:
	}
	return durationMs, frames, queueLen
}

// StopSpeaking immediately interrupts active TTS playback and clears pending clips.
func (p *botAudioPipeline) StopSpeaking() {
	p.ttsMu.Lock()
	if p.ttsCurrent != nil {
		p.ttsCurrent.stop()
	}
	for _, q := range p.ttsQueue {
		q.stop()
	}
	p.ttsQueue = nil
	p.ttsMu.Unlock()

	if p.onLocalRMSFn != nil {
		p.onLocalRMSFn(0, false)
	}
}

func (p *botAudioPipeline) ttsWorkerLoop(stopCh <-chan struct{}) {
	defer p.wg.Done()
	for {
		var clip *ttsClip
		p.ttsMu.Lock()
		if len(p.ttsQueue) > 0 {
			clip = p.ttsQueue[0]
			p.ttsQueue = p.ttsQueue[1:]
			p.ttsCurrent = clip
		} else {
			p.ttsCurrent = nil
		}
		p.ttsMu.Unlock()

		if clip == nil {
			select {
			case <-stopCh:
				return
			case <-p.ttsSignal:
				continue
			}
		}

		p.playClip(stopCh, clip)

		p.ttsMu.Lock()
		if p.ttsCurrent == clip {
			p.ttsCurrent = nil
		}
		empty := len(p.ttsQueue) == 0
		p.ttsMu.Unlock()

		if empty && p.onLocalRMSFn != nil {
			p.onLocalRMSFn(0, false)
		}
	}
}

func (p *botAudioPipeline) playClip(stopCh <-chan struct{}, clip *ttsClip) {
	total := len(clip.pcm)
	numFrames := (total + botVoiceFrameBytes - 1) / botVoiceFrameBytes
	start := time.Now()
	frameBuf := make([]byte, botVoiceFrameBytes)

	for i := 0; i < numFrames; i++ {
		select {
		case <-stopCh:
			return
		case <-clip.cancel:
			return
		default:
		}

		if i > 0 {
			wait := time.Until(start.Add(time.Duration(i) * p.frameInterval))
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-stopCh:
					timer.Stop()
					return
				case <-clip.cancel:
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}

		off := i * botVoiceFrameBytes
		end := off + botVoiceFrameBytes
		var frame []byte
		if end <= total {
			frame = clip.pcm[off:end]
		} else {
			clear(frameBuf)
			copy(frameBuf, clip.pcm[off:total])
			frame = frameBuf
		}

		if p.sendVoiceFn != nil {
			_ = p.sendVoiceFn(protocol.FlagVoicePCM16, frame)
		}
		if p.onLocalRMSFn != nil {
			rms := computePCM16RMS(frame)
			p.onLocalRMSFn(rms, true)
		}
	}
}

func stringsTrimWavSuffix(id string) string {
	if len(id) > 4 && (id[len(id)-4:] == ".wav" || id[len(id)-4:] == ".WAV") {
		return id[:len(id)-4]
	}
	return id
}

func generateUtteranceID(playerID uint32) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("u%d-%d-%s", playerID, time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

func computePCM16RMS(pcm16LE []byte) float64 {
	n := len(pcm16LE) / 2
	if n == 0 {
		return 0
	}
	var sumSq float64
	for i := 0; i < n; i++ {
		raw := int16(binary.LittleEndian.Uint16(pcm16LE[i*2 : i*2+2]))
		f := float64(raw) / 32768.0
		sumSq += f * f
	}
	return math.Sqrt(sumSq / float64(n))
}

func encodePCM16ToWAV(pcm16LE []byte, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = botVoiceSampleRate
	}
	dataLen := len(pcm16LE)
	out := make([]byte, 44+dataLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+dataLen))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16) // PCM chunk size
	binary.LittleEndian.PutUint16(out[20:22], 1)  // PCM format
	binary.LittleEndian.PutUint16(out[22:24], 1)  // Mono
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(sampleRate*2)) // ByteRate
	binary.LittleEndian.PutUint16(out[32:34], 2)                    // BlockAlign
	binary.LittleEndian.PutUint16(out[34:36], 16)                   // BitsPerSample
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(dataLen))
	copy(out[44:], pcm16LE)
	return out
}

// decodeWAVToPCM16Mono16k validates a WAV file and normalizes PCM 8/16-bit or IEEE float32
// audio (mono or multi-channel, 4kHz..192kHz) into 16kHz mono PCM16LE bytes.
func decodeWAVToPCM16Mono16k(wav []byte) ([]byte, error) {
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, errors.New("无效 WAV 文件头（需要 RIFF/WAVE 格式）")
	}

	var (
		hasFmt        bool
		audioFormat   uint16
		channels      uint16
		sampleRate    uint32
		bitsPerSample uint16
		dataSlice     []byte
	)

	off := 12
	for off+8 <= len(wav) {
		chunkID := string(wav[off : off+4])
		chunkSize := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		off += 8
		if chunkSize < 0 || off+chunkSize > len(wav) {
			break
		}
		chunk := wav[off : off+chunkSize]
		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, errors.New("WAV fmt chunk 太短")
			}
			audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
			channels = binary.LittleEndian.Uint16(chunk[2:4])
			sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			hasFmt = true
		case "data":
			dataSlice = chunk
		}
		off += chunkSize
		if chunkSize%2 == 1 && off < len(wav) {
			off++
		}
	}

	if !hasFmt || len(dataSlice) == 0 {
		return nil, errors.New("WAV 缺少 fmt 或 data 块")
	}
	if channels == 0 || channels > 8 {
		return nil, fmt.Errorf("不支持的声道数: %d", channels)
	}
	if sampleRate < 4000 || sampleRate > 192000 {
		return nil, fmt.Errorf("不支持的采样率: %d Hz", sampleRate)
	}

	bytesPerSample := int(bitsPerSample) / 8
	if (audioFormat != 1 && audioFormat != 3) ||
		(audioFormat == 1 && bitsPerSample != 8 && bitsPerSample != 16) ||
		(audioFormat == 3 && bitsPerSample != 32) {
		return nil, fmt.Errorf("仅支持 PCM 8/16-bit 或 IEEE Float32 WAV (got format=%d bits=%d)", audioFormat, bitsPerSample)
	}

	frameBytes := int(channels) * bytesPerSample
	numFrames := len(dataSlice) / frameBytes
	if numFrames == 0 {
		return nil, errors.New("WAV 音频帧为空")
	}

	// Fast path: already 16kHz mono PCM16LE
	if sampleRate == botVoiceSampleRate && channels == 1 && audioFormat == 1 && bitsPerSample == 16 {
		return append([]byte(nil), dataSlice[:numFrames*2]...), nil
	}

	mono := make([]float64, numFrames)
	chFloat := float64(channels)
	for i := 0; i < numFrames; i++ {
		var sum float64
		frameOff := i * frameBytes
		for ch := 0; ch < int(channels); ch++ {
			sOff := frameOff + ch*bytesPerSample
			var v float64
			switch {
			case audioFormat == 1 && bitsPerSample == 16:
				v = float64(int16(binary.LittleEndian.Uint16(dataSlice[sOff:sOff+2]))) / 32768.0
			case audioFormat == 1 && bitsPerSample == 8:
				v = (float64(dataSlice[sOff]) - 128.0) / 128.0
			case audioFormat == 3 && bitsPerSample == 32:
				v = float64(math.Float32frombits(binary.LittleEndian.Uint32(dataSlice[sOff : sOff+4])))
			}
			sum += v
		}
		mono[i] = sum / chFloat
	}

	// Linear resampling to 16kHz mono
	outFrames := numFrames
	if sampleRate != botVoiceSampleRate {
		outFrames = int(math.Round(float64(numFrames) * float64(botVoiceSampleRate) / float64(sampleRate)))
		if outFrames < 1 {
			outFrames = 1
		}
	}

	out := make([]byte, outFrames*2)
	ratio := float64(sampleRate) / float64(botVoiceSampleRate)
	for i := 0; i < outFrames; i++ {
		srcPos := float64(i) * ratio
		idx := int(srcPos)
		frac := srcPos - float64(idx)
		var sample float64
		if idx+1 < len(mono) {
			sample = mono[idx] + (mono[idx+1]-mono[idx])*frac
		} else if idx < len(mono) {
			sample = mono[idx]
		}
		if sample > 1 {
			sample = 1
		} else if sample < -1 {
			sample = -1
		}
		var i16 int16
		if sample < 0 {
			i16 = int16(math.Round(sample * 32768.0))
		} else {
			i16 = int16(math.Round(sample * 32767.0))
		}
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(i16))
	}
	return out, nil
}
