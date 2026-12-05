package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/shared/apppath"
)

const (
	asrPreRollMaxFrames    = 8 // ~160ms pre-roll before voiced onset
	asrSendQueueCapacity   = 128
	asrIdleCloseTimeout    = 4 * time.Second
	asrSyntheticTick       = 100 * time.Millisecond
	asrPartialThrottle     = 150 * time.Millisecond
	asrMinSyntheticSilence = 2600 // ms floor to satisfy sherpa-onnx endpoint rules
	asrVoicedHangoverCount = 10   // 200ms inter-syllable hangover for RMS gate
)

type botASRStatus struct {
	Enabled    bool   `json:"enabled"`
	Running    bool   `json:"running"`
	Managed    bool   `json:"managed"`
	Endpoint   string `json:"endpoint,omitempty"`
	ModelFile  string `json:"modelFile,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	TotalCount uint64 `json:"totalCount"`
}

type botVoiceTranscript struct {
	UtteranceID string                 `json:"utteranceId"`
	PlayerID    uint32                 `json:"playerId"`
	Name        string                 `json:"name"`
	Text        string                 `json:"text"`
	DurationMs  int                    `json:"durationMs"`
	RoomID      uint32                 `json:"roomId"`
	SeatIndex   int                    `json:"seatIndex,omitempty"`
	IsSelf      bool                   `json:"isSelf"`
	StartedAt   int64                  `json:"startedAt"`
	EndedAt     int64                  `json:"endedAt"`
	NearbyWorld *botNearbyWorldContext `json:"nearbyWorld,omitempty"`
}

type botVoicePartial struct {
	PlayerID  uint32 `json:"playerId"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	Segment   int    `json:"segment"`
	RoomID    uint32 `json:"roomId"`
	SeatIndex int    `json:"seatIndex,omitempty"`
	IsSelf    bool   `json:"isSelf"`
	Timestamp int64  `json:"timestamp"`
}

// resolveRelativeAssetPath resolves an asset path using apppath (CWD, macOS bundle Resources,
// exe dir, AppSupport) and also walks up to 4 executable ancestor directories (for Sidecar layouts).
func resolveRelativeAssetPath(rawPath string, wantDir bool) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", errors.New("路径不能为空")
	}
	normalized := trimmed
	if runtime.GOOS != "windows" {
		normalized = strings.ReplaceAll(normalized, "\\", "/")
	}
	cleaned := filepath.Clean(normalized)
	if cleaned == "" || cleaned == "." {
		return "", errors.New("路径不能为空")
	}
	check := func(p string) bool {
		info, err := os.Stat(p)
		if err != nil {
			return false
		}
		if wantDir {
			return info.IsDir()
		}
		return info.Mode().IsRegular()
	}

	resolved, apErr := apppath.ResolveAssetPath(trimmed)
	if apErr == nil && check(resolved) {
		return resolved, nil
	}

	if !filepath.IsAbs(cleaned) {
		if exePath, eErr := os.Executable(); eErr == nil && exePath != "" {
			dir := filepath.Dir(exePath)
			for i := 0; i < 4; i++ {
				cand := filepath.Join(dir, cleaned)
				if check(cand) {
					return cand, nil
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
	}

	if apErr == nil && resolved != "" {
		return resolved, nil
	}
	return filepath.Abs(cleaned)
}

// resolveStreamingZipformerModelFiles locates encoder/decoder/joiner ONNX files and tokens.txt.
func resolveStreamingZipformerModelFiles(modelDir string) (encoderPath, decoderPath, joinerPath, tokensPath string, err error) {
	trimmed := strings.TrimSpace(modelDir)
	if trimmed == "" {
		return "", "", "", "", errors.New("ASR 模型目录不能为空")
	}
	absDir, err := resolveRelativeAssetPath(trimmed, true)
	if err != nil {
		return "", "", "", "", fmt.Errorf("无效 ASR 模型目录 %q: %w", modelDir, err)
	}
	dirInfo, err := os.Stat(absDir)
	if err != nil || !dirInfo.IsDir() {
		return "", "", "", "", fmt.Errorf("ASR 模型目录不存在: %s（请将 Zipformer 流式模型放入此目录）", absDir)
	}

	tokensPath = filepath.Join(absDir, "tokens.txt")
	if tInfo, tErr := os.Stat(tokensPath); tErr != nil || !tInfo.Mode().IsRegular() {
		return "", "", "", "", fmt.Errorf("模型目录缺少 tokens.txt: %s", absDir)
	}

	findComponent := func(prefix string) (string, error) {
		for _, pattern := range []string{prefix + "*.int8.onnx", prefix + "*.onnx"} {
			matches, gErr := filepath.Glob(filepath.Join(absDir, pattern))
			if gErr != nil || len(matches) == 0 {
				continue
			}
			sort.Strings(matches)
			for _, m := range matches {
				if info, sErr := os.Stat(m); sErr == nil && info.Mode().IsRegular() {
					return m, nil
				}
			}
		}
		return "", fmt.Errorf("模型目录缺少 %s*.onnx: %s", prefix, absDir)
	}

	if encoderPath, err = findComponent("encoder"); err != nil {
		return "", "", "", "", err
	}
	if decoderPath, err = findComponent("decoder"); err != nil {
		return "", "", "", "", err
	}
	if joinerPath, err = findComponent("joiner"); err != nil {
		return "", "", "", "", err
	}
	if encoderPath == decoderPath || encoderPath == joinerPath || decoderPath == joinerPath {
		return "", "", "", "", fmt.Errorf("模型目录 ONNX 组件重复: %s", absDir)
	}
	return encoderPath, decoderPath, joinerPath, tokensPath, nil
}

// encodePCM16ToFloat32LE converts 16-bit LE PCM samples into raw little-endian float32 [-1, 1]
// expected by sherpa-onnx-online-websocket-server (no 8-byte offline header).
func encodePCM16ToFloat32LE(pcm16LE []byte) []byte {
	evenLen := len(pcm16LE) &^ 1
	numSamples := evenLen / 2
	if numSamples == 0 {
		return nil
	}
	out := make([]byte, numSamples*4)
	for i := 0; i < numSamples; i++ {
		s := int16(binary.LittleEndian.Uint16(pcm16LE[i*2 : i*2+2]))
		f := float32(s) / 32768.0
		binary.LittleEndian.PutUint32(out[i*4:i*4+4], math.Float32bits(f))
	}
	return out
}

// meaningfulRuneCount counts Unicode letters and numbers in text.
func meaningfulRuneCount(text string) int {
	n := 0
	for _, r := range strings.TrimSpace(text) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			n++
		}
	}
	return n
}

// isMeaningfulTranscript rejects empty strings and pure punctuation/whitespace hallucinations.
func isMeaningfulTranscript(text string) bool {
	return meaningfulRuneCount(text) > 0
}

type onlineASRPlayerSession struct {
	mgr            *botASRManager
	playerID       uint32
	stopCh         <-chan struct{}
	endpoint       string
	minSpeechMs    int
	silenceTimeout time.Duration

	mu                 sync.Mutex
	name               string
	roomID             uint32
	seatIndex          int
	connecting         bool
	connected          bool
	closing            bool
	preRoll            [][]byte
	voicedHangover     int
	segActive          bool
	segVoicedMs        int
	segTotalMs         int
	segStartedAt       int64
	lastVoiceAt        time.Time
	lastFrameAt        time.Time
	lastPartialText    string
	lastPartialAt      time.Time
	syntheticSilenceMs int
	sendCh             chan []byte
	doneCh             chan struct{}
	conn               *websocket.Conn
}

type botASRManager struct {
	onTranscript func(botVoiceTranscript)
	onPartial    func(botVoicePartial)

	lifeMu sync.Mutex

	statusMu       sync.RWMutex
	onStatusChange func()
	enabled        bool
	running        bool
	managed        bool
	endpoint       string
	modelFile      string
	lastError      string
	vadThreshold   float64
	minSpeechMs    int
	vadSilenceMs   int
	totalCnt       atomic.Uint64

	stopCh chan struct{}
	cmd    *exec.Cmd
	wg     sync.WaitGroup

	sessionsMu sync.Mutex
	closing    bool
	sessions   map[uint32]*onlineASRPlayerSession
}

func newBotASRManager(onTranscript func(botVoiceTranscript), onPartial func(botVoicePartial)) *botASRManager {
	return &botASRManager{
		onTranscript: onTranscript,
		onPartial:    onPartial,
		vadThreshold: 0.020,
		minSpeechMs:  200,
		vadSilenceMs: 1000,
		sessions:     make(map[uint32]*onlineASRPlayerSession),
	}
}

func (m *botASRManager) Threshold() float64 {
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()
	return m.vadThreshold
}

func (m *botASRManager) SetOnStatusChange(fn func()) {
	m.statusMu.Lock()
	m.onStatusChange = fn
	m.statusMu.Unlock()
}

func (m *botASRManager) setErrorState(enabled bool, msg string) {
	m.statusMu.Lock()
	m.enabled = enabled
	m.running = false
	m.managed = false
	m.endpoint = ""
	m.lastError = msg
	m.statusMu.Unlock()
}

func (m *botASRManager) setRuntimeError(msg string) {
	m.statusMu.Lock()
	changed := m.lastError != msg
	if changed {
		m.lastError = msg
	}
	cb := m.onStatusChange
	m.statusMu.Unlock()
	if changed && cb != nil {
		cb()
	}
}

func (m *botASRManager) Status() botASRStatus {
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()
	return botASRStatus{
		Enabled:    m.enabled,
		Running:    m.running,
		Managed:    m.managed,
		Endpoint:   m.endpoint,
		ModelFile:  m.modelFile,
		LastError:  m.lastError,
		TotalCount: m.totalCnt.Load(),
	}
}

func (m *botASRManager) IsRunning() bool {
	m.statusMu.RLock()
	defer m.statusMu.RUnlock()
	return m.running
}

func (m *botASRManager) UpdateVADSettings(cfg clientcore.BotConfig) {
	cfg.Normalize()
	m.statusMu.Lock()
	m.vadThreshold = cfg.AsrVadThreshold
	m.minSpeechMs = cfg.AsrMinSpeechMs
	m.vadSilenceMs = cfg.AsrVadSilenceMs
	m.statusMu.Unlock()

	m.sessionsMu.Lock()
	for _, s := range m.sessions {
		s.mu.Lock()
		s.minSpeechMs = cfg.AsrMinSpeechMs
		s.silenceTimeout = time.Duration(cfg.AsrVadSilenceMs) * time.Millisecond
		s.mu.Unlock()
	}
	m.sessionsMu.Unlock()
}

func (m *botASRManager) Start(cfg clientcore.BotConfig) error {
	cfg.Normalize()
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	return m.startLocked(cfg)
}

func (m *botASRManager) Stop() {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.stopLocked()
	m.statusMu.Lock()
	m.enabled = false
	m.running = false
	m.managed = false
	m.endpoint = ""
	m.modelFile = ""
	m.lastError = ""
	m.statusMu.Unlock()
}

func (m *botASRManager) Reconfigure(cfg clientcore.BotConfig) error {
	cfg.Normalize()
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.stopLocked()
	if !cfg.AsrEnabled {
		m.statusMu.Lock()
		m.enabled = false
		m.running = false
		m.managed = false
		m.endpoint = ""
		m.modelFile = ""
		m.lastError = ""
		m.statusMu.Unlock()
		return nil
	}
	return m.startLocked(cfg)
}

func (m *botASRManager) startLocked(cfg clientcore.BotConfig) error {
	if m.running {
		return nil
	}
	if !cfg.AsrEnabled {
		m.statusMu.Lock()
		m.enabled = false
		m.running = false
		m.managed = false
		m.endpoint = ""
		m.modelFile = ""
		m.lastError = ""
		m.statusMu.Unlock()
		return nil
	}

	m.sessionsMu.Lock()
	m.closing = false
	m.sessions = make(map[uint32]*onlineASRPlayerSession)
	m.sessionsMu.Unlock()

	m.statusMu.Lock()
	m.vadThreshold = cfg.AsrVadThreshold
	m.minSpeechMs = cfg.AsrMinSpeechMs
	m.vadSilenceMs = cfg.AsrVadSilenceMs
	m.statusMu.Unlock()

	if cfg.AsrWsUrl != "" {
		u, err := url.Parse(cfg.AsrWsUrl)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || strings.TrimSpace(u.Host) == "" {
			errMsg := fmt.Sprintf("无效外部流式 ASR WebSocket 地址 %q（需 ws:// 或 wss://）", cfg.AsrWsUrl)
			m.setErrorState(true, errMsg)
			return errors.New(errMsg)
		}
		stopCh := make(chan struct{})
		m.stopCh = stopCh
		m.cmd = nil
		m.statusMu.Lock()
		m.enabled = true
		m.running = true
		m.managed = false
		m.endpoint = cfg.AsrWsUrl
		m.modelFile = "external-stream"
		m.lastError = ""
		m.statusMu.Unlock()
		return nil
	}

	binAbs, err := resolveRelativeAssetPath(cfg.AsrBinPath, false)
	if err != nil {
		errMsg := fmt.Sprintf("无效 sherpa-onnx 流式服务端路径 %q: %v", cfg.AsrBinPath, err)
		m.setErrorState(true, errMsg)
		return errors.New(errMsg)
	}
	binInfo, err := os.Stat(binAbs)
	if err != nil || !binInfo.Mode().IsRegular() {
		errMsg := fmt.Sprintf("未找到 sherpa-onnx-online-websocket-server: %s", binAbs)
		m.setErrorState(true, errMsg)
		return errors.New(errMsg)
	}

	encoderPath, decoderPath, joinerPath, tokensPath, err := resolveStreamingZipformerModelFiles(cfg.AsrModelDir)
	if err != nil {
		m.setErrorState(true, err.Error())
		return err
	}

	port, err := allocateLoopbackPort()
	if err != nil {
		m.setErrorState(true, err.Error())
		return err
	}

	rule2Sec := float64(cfg.AsrVadSilenceMs) / 1000.0
	rule1Sec := math.Max(1.6, rule2Sec*1.8)
	args := []string{
		fmt.Sprintf("--port=%d", port),
		fmt.Sprintf("--num-work-threads=%d", cfg.AsrNumThreads),
		"--num-io-threads=2",
		"--max-batch-size=8",
		"--input-sample-rate=16000",
		fmt.Sprintf("--tokens=%s", tokensPath),
		fmt.Sprintf("--encoder=%s", encoderPath),
		fmt.Sprintf("--decoder=%s", decoderPath),
		fmt.Sprintf("--joiner=%s", joinerPath),
		"--enable-endpoint=true",
		fmt.Sprintf("--rule1-min-trailing-silence=%.2f", rule1Sec),
		fmt.Sprintf("--rule2-min-trailing-silence=%.2f", rule2Sec),
	}

	cmd := exec.Command(binAbs, args...)
	cmd.Dir = filepath.Dir(binAbs)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	configureHiddenProcess(cmd)

	if err := cmd.Start(); err != nil {
		errMsg := fmt.Sprintf("启动 sherpa-onnx 流式 Sidecar 失败: %v", err)
		m.setErrorState(true, errMsg)
		return errors.New(errMsg)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if err := waitForSidecarReady(addr, waitDone, 15*time.Second); err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		stderrTail := strings.TrimSpace(stderrBuf.String())
		if len(stderrTail) > 260 {
			stderrTail = stderrTail[len(stderrTail)-260:]
		}
		errMsg := err.Error()
		if stderrTail != "" {
			errMsg = fmt.Sprintf("%s (%s)", errMsg, stderrTail)
		}
		m.setErrorState(true, errMsg)
		return errors.New(errMsg)
	}

	endpoint := fmt.Sprintf("ws://%s", addr)
	stopCh := make(chan struct{})
	m.stopCh = stopCh
	m.cmd = cmd
	m.statusMu.Lock()
	m.enabled = true
	m.running = true
	m.managed = true
	m.endpoint = endpoint
	m.modelFile = filepath.Base(encoderPath)
	m.lastError = ""
	m.statusMu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		waitErr := <-waitDone
		select {
		case <-stopCh:
			return
		default:
		}
		m.statusMu.Lock()
		changed := false
		var cb func()
		if m.running && m.managed && m.endpoint == endpoint {
			m.running = false
			if waitErr != nil {
				m.lastError = fmt.Sprintf("sherpa-onnx 流式 Sidecar 异常退出: %v", waitErr)
			} else {
				m.lastError = "sherpa-onnx 流式 Sidecar 已退出"
			}
			changed = true
			cb = m.onStatusChange
		}
		m.statusMu.Unlock()
		if changed && cb != nil {
			cb()
		}
	}()
	return nil
}

func (m *botASRManager) stopLocked() {
	m.sessionsMu.Lock()
	m.closing = true
	for _, s := range m.sessions {
		s.signalClose()
	}
	m.sessions = make(map[uint32]*onlineASRPlayerSession)
	m.sessionsMu.Unlock()

	stopCh := m.stopCh
	cmd := m.cmd
	m.stopCh = nil
	m.cmd = nil

	if stopCh != nil {
		close(stopCh)
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	m.wg.Wait()
}

// IngestVoiceFrame feeds a remote player's 16kHz mono PCM16LE frame into their persistent streaming session.
func (m *botASRManager) IngestVoiceFrame(playerID uint32, name string, roomID uint32, seatIndex int, pcm16LE []byte, rms float64) {
	if playerID == 0 || len(pcm16LE) < 2 {
		return
	}

	m.statusMu.RLock()
	running := m.running
	endpoint := m.endpoint
	vadThreshold := m.vadThreshold
	minSpeechMs := m.minSpeechMs
	vadSilenceMs := m.vadSilenceMs
	m.statusMu.RUnlock()
	if !running || endpoint == "" {
		return
	}

	f32 := encodePCM16ToFloat32LE(pcm16LE)
	if len(f32) == 0 {
		return
	}
	frameMs := (len(pcm16LE) &^ 1) / 2 * 1000 / botVoiceSampleRate
	if frameMs <= 0 {
		frameMs = 20
	}

	now := time.Now()
	frameAboveThreshold := rms >= vadThreshold

	m.sessionsMu.Lock()
	if m.closing || m.stopCh == nil {
		m.sessionsMu.Unlock()
		return
	}
	sess := m.sessions[playerID]
	if sess == nil {
		sess = &onlineASRPlayerSession{
			mgr:            m,
			playerID:       playerID,
			stopCh:         m.stopCh,
			endpoint:       endpoint,
			minSpeechMs:    minSpeechMs,
			silenceTimeout: time.Duration(vadSilenceMs) * time.Millisecond,
		}
		m.sessions[playerID] = sess
	}

	var (
		preRollCopy [][]byte
		sendCh      chan []byte
		doneCh      chan struct{}
		shouldDial  bool
	)

	sess.mu.Lock()
	if name != "" {
		sess.name = name
	}
	sess.roomID = roomID
	sess.seatIndex = seatIndex
	sess.closing = false

	if !sess.connected && !sess.connecting {
		sess.preRoll = append(sess.preRoll, f32)
		if len(sess.preRoll) > asrPreRollMaxFrames {
			sess.preRoll = append([][]byte(nil), sess.preRoll[len(sess.preRoll)-asrPreRollMaxFrames:]...)
		}
		if frameAboveThreshold {
			sess.voicedHangover = asrVoicedHangoverCount
			sess.connecting = true
			sess.segActive = true
			sess.segVoicedMs = frameMs
			sess.segTotalMs = len(sess.preRoll) * frameMs
			startOffset := time.Duration(len(sess.preRoll)-1) * time.Duration(frameMs) * time.Millisecond
			sess.segStartedAt = now.Add(-startOffset).UnixMilli()
			sess.lastVoiceAt = now
			sess.lastFrameAt = now
			sess.syntheticSilenceMs = 0
			sess.lastPartialText = ""
			preRollCopy = append([][]byte(nil), sess.preRoll...)
			sess.preRoll = nil
			sendCh = make(chan []byte, asrSendQueueCapacity)
			doneCh = make(chan struct{})
			sess.sendCh = sendCh
			sess.doneCh = doneCh
			shouldDial = true
			m.wg.Add(1)
		} else {
			sess.voicedHangover = 0
		}
	} else {
		sess.lastFrameAt = now
		sess.syntheticSilenceMs = 0
		voiced := frameAboveThreshold
		if frameAboveThreshold {
			sess.voicedHangover = asrVoicedHangoverCount
		} else if sess.voicedHangover > 0 {
			sess.voicedHangover--
			if rms >= vadThreshold*0.45 {
				voiced = true
			}
		}
		if voiced {
			if !sess.segActive {
				sess.segActive = true
				sess.segVoicedMs = 0
				sess.segTotalMs = 0
				sess.segStartedAt = now.UnixMilli()
				sess.lastPartialText = ""
			}
			sess.segVoicedMs += frameMs
			sess.lastVoiceAt = now
		}
		if sess.segActive {
			sess.segTotalMs += frameMs
		}
		ch := sess.sendCh
		if ch != nil {
			select {
			case ch <- f32:
			default:
			}
		}
	}
	sess.mu.Unlock()
	m.sessionsMu.Unlock()

	if shouldDial {
		go sess.runConnection(preRollCopy, sendCh, doneCh)
	}
}

func (s *onlineASRPlayerSession) signalClose() {
	s.mu.Lock()
	if !s.closing {
		s.closing = true
		if s.doneCh != nil {
			select {
			case <-s.doneCh:
			default:
				close(s.doneCh)
			}
		}
		if s.conn != nil {
			_ = s.conn.Close(websocket.StatusNormalClosure, "Done")
		}
	}
	s.mu.Unlock()
}

func (s *onlineASRPlayerSession) runConnection(preRoll [][]byte, sendCh chan []byte, doneCh chan struct{}) {
	defer s.mgr.wg.Done()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	go func() {
		select {
		case <-s.stopCh:
			dialCancel()
		case <-doneCh:
			dialCancel()
		case <-dialCtx.Done():
		}
	}()
	conn, _, err := websocket.Dial(dialCtx, s.endpoint, nil)
	dialCancel()
	if err != nil {
		if !stopChClosed(s.stopCh) {
			s.mgr.setRuntimeError(fmt.Sprintf("流式 ASR 建连失败: %v", err))
		}
		s.mu.Lock()
		s.connecting = false
		s.connected = false
		s.segActive = false
		s.segVoicedMs = 0
		s.segTotalMs = 0
		s.sendCh = nil
		s.doneCh = nil
		s.mu.Unlock()
		return
	}

	conn.SetReadLimit(1 << 20)
	s.mu.Lock()
	if s.closing || stopChClosed(s.stopCh) {
		s.connecting = false
		s.connected = false
		s.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "Done")
		return
	}
	s.connecting = false
	s.connected = true
	s.conn = conn
	s.mu.Unlock()

	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "Done")
		s.mu.Lock()
		s.connecting = false
		s.connected = false
		s.conn = nil
		s.sendCh = nil
		s.doneCh = nil
		s.segActive = false
		s.segVoicedMs = 0
		s.segTotalMs = 0
		s.mu.Unlock()
	}()

	for _, chunk := range preRoll {
		wctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		wErr := conn.Write(wctx, websocket.MessageBinary, chunk)
		cancel()
		if wErr != nil {
			if !stopChClosed(s.stopCh) {
				s.mgr.setRuntimeError(fmt.Sprintf("流式 ASR 发送预卷帧失败: %v", wErr))
			}
			return
		}
	}

	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()
	readerDone := make(chan struct{})
	go s.readLoop(readCtx, conn, readerDone)

	finishAndWaitReader := func() {
		_ = s.sendDone(conn)
		select {
		case <-readerDone:
			return
		case <-time.After(1 * time.Second):
			readCancel()
			_ = conn.Close(websocket.StatusNormalClosure, "Done")
			<-readerDone
		}
	}

	// 100ms of 16kHz float32 zero-silence injected when client-side VAD stops sending MsgVoice packets.
	silenceChunk := make([]byte, (botVoiceSampleRate/10)*4)
	ticker := time.NewTicker(asrSyntheticTick)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			finishAndWaitReader()
			return
		case <-doneCh:
			finishAndWaitReader()
			return
		case <-readerDone:
			return
		case frame := <-sendCh:
			if len(frame) == 0 {
				continue
			}
			wctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			wErr := conn.Write(wctx, websocket.MessageBinary, frame)
			cancel()
			if wErr != nil {
				if !stopChClosed(s.stopCh) {
					s.mgr.setRuntimeError(fmt.Sprintf("流式 ASR 发送音频失败: %v", wErr))
				}
				return
			}
		case now := <-ticker.C:
			var (
				needSilence bool
				needIdleEnd bool
			)
			s.mu.Lock()
			silenceCapMs := int(s.silenceTimeout.Milliseconds()) + 1500
			if silenceCapMs < asrMinSyntheticSilence {
				silenceCapMs = asrMinSyntheticSilence
			}
			if !s.segActive && now.Sub(s.lastVoiceAt) >= asrIdleCloseTimeout {
				needIdleEnd = true
			} else if s.segActive && now.Sub(s.lastFrameAt) >= 120*time.Millisecond {
				if s.syntheticSilenceMs < silenceCapMs {
					s.syntheticSilenceMs += int(asrSyntheticTick.Milliseconds())
					s.segTotalMs += int(asrSyntheticTick.Milliseconds())
					needSilence = true
				} else if now.Sub(s.lastVoiceAt) >= s.silenceTimeout+3*time.Second {
					needIdleEnd = true
				}
			}
			s.mu.Unlock()

			if needSilence {
				wctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				wErr := conn.Write(wctx, websocket.MessageBinary, silenceChunk)
				cancel()
				if wErr != nil {
					return
				}
			}
			if needIdleEnd {
				finishAndWaitReader()
				return
			}
		}
	}
}

func (s *onlineASRPlayerSession) sendDone(conn *websocket.Conn) error {
	wctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, []byte("Done"))
}

func (s *onlineASRPlayerSession) readLoop(ctx context.Context, conn *websocket.Conn, readerDone chan struct{}) {
	defer close(readerDone)
	for {
		mt, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if mt != websocket.MessageText {
			continue
		}
		rawText := strings.TrimSpace(string(data))
		if rawText == "Done!" {
			return
		}
		var payload struct {
			Text    string `json:"text"`
			Segment int    `json:"segment"`
			IsFinal bool   `json:"is_final"`
			IsEOF   bool   `json:"is_eof"`
		}
		if json.Unmarshal(data, &payload) != nil {
			continue
		}
		text := strings.TrimSpace(payload.Text)
		if !payload.IsFinal {
			if text == "" {
				continue
			}
			now := time.Now()
			s.mu.Lock()
			if !s.segActive {
				s.segActive = true
				if s.segStartedAt <= 0 {
					s.segStartedAt = now.UnixMilli()
				}
			}
			shouldEmit := text != s.lastPartialText && now.Sub(s.lastPartialAt) >= asrPartialThrottle
			name := s.name
			roomID := s.roomID
			seatIdx := s.seatIndex
			if shouldEmit {
				s.lastPartialText = text
				s.lastPartialAt = now
			}
			s.mu.Unlock()

			if shouldEmit && s.mgr.onPartial != nil {
				if name == "" {
					name = fmt.Sprintf("Player #%d", s.playerID)
				}
				s.mgr.onPartial(botVoicePartial{
					PlayerID:  s.playerID,
					Name:      name,
					Text:      text,
					Segment:   payload.Segment,
					RoomID:    roomID,
					SeatIndex: seatIdx,
					IsSelf:    false,
					Timestamp: now.UnixMilli(),
				})
			}
			if payload.IsEOF {
				return
			}
			continue
		}

		nowMs := time.Now().UnixMilli()
		s.mu.Lock()
		voicedMs := s.segVoicedMs
		totalMs := s.segTotalMs
		startedAt := s.segStartedAt
		minSpeechMs := s.minSpeechMs
		name := s.name
		roomID := s.roomID
		seatIdx := s.seatIndex

		s.segActive = false
		s.segVoicedMs = 0
		s.segTotalMs = 0
		s.segStartedAt = 0
		s.lastPartialText = ""
		s.syntheticSilenceMs = 0
		s.mu.Unlock()

		s.mgr.setRuntimeError("")
		runes := meaningfulRuneCount(text)
		accepted := runes > 0 && (voicedMs >= minSpeechMs || (voicedMs >= 80 && runes >= 2))
		if accepted {
			if name == "" {
				name = fmt.Sprintf("Player #%d", s.playerID)
			}
			if startedAt <= 0 {
				startedAt = nowMs - int64(totalMs)
			}
			durMs := totalMs
			if durMs < voicedMs {
				durMs = voicedMs
			}
			s.mgr.totalCnt.Add(1)
			if s.mgr.onTranscript != nil {
				s.mgr.onTranscript(botVoiceTranscript{
					UtteranceID: fmt.Sprintf("stream-%d-%d-%d", s.playerID, payload.Segment, nowMs),
					PlayerID:    s.playerID,
					Name:        name,
					Text:        text,
					DurationMs:  durMs,
					RoomID:      roomID,
					SeatIndex:   seatIdx,
					IsSelf:      false,
					StartedAt:   startedAt,
					EndedAt:     nowMs,
				})
			}
		}
		if payload.IsEOF {
			return
		}
	}
}

func stopChClosed(stopCh <-chan struct{}) bool {
	if stopCh == nil {
		return true
	}
	select {
	case <-stopCh:
		return true
	default:
		return false
	}
}

func allocateLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("分配本地 ASR 回环端口失败: %w", err)
	}
	defer ln.Close()
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("无法解析回环 TCP 端口")
	}
	return tcpAddr.Port, nil
}

func waitForSidecarReady(addr string, waitDone <-chan error, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case exitErr := <-waitDone:
			if exitErr != nil {
				return fmt.Errorf("sherpa-onnx 进程提前退出: %w", exitErr)
			}
			return errors.New("sherpa-onnx 进程已退出")
		default:
		}
		c, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return fmt.Errorf("等待 sherpa-onnx Sidecar 监听 %s 超时", addr)
}
