package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/netutil"
	"vrmlanserver/src/shared/protocol"
)

// Server exposes the unified single-port HTTP + WebSocket gateway for core.Server.
type Server struct {
	core      *core.Server
	downloads *downloadLimiter

	mu        sync.Mutex
	httpSrv   *http.Server
	listener  net.Listener
	discovery *discoveryResponder
	addr      string
}

func NewServer(coreSrv *core.Server) *Server {
	return &Server{core: coreSrv, downloads: newDownloadLimiter(coreSrv.Config().UplinkMbps)}
}

// SetUplinkMbps updates the shared download budget, including transfers in progress.
func (s *Server) SetUplinkMbps(mbps int) {
	s.downloads.setUplink(mbps)
}

// DownloadBudgetMbps is the current aggregate limit for HTTP asset bodies. Zero means paused or disabled according to UplinkMbps.
func (s *Server) DownloadBudgetMbps() float64 {
	return float64(max(0, s.downloads.rate(time.Now()))) * 8 / 1_000_000
}

// Start binds ListenAddr and begins serving HTTP API + WebSocket on a single TCP port
// (optionally with TLS and same-port UDP LAN discovery).
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.httpSrv != nil {
		return nil
	}

	cfg := s.core.Config()
	lc := net.ListenConfig{
		KeepAlive: 15 * time.Second,
		Control:   netutil.LowLatencyControl,
	}
	ln, err := lc.Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/presence", s.handlePresence)
	mux.HandleFunc("GET /api/v1/rooms", s.handleRooms)
	mux.HandleFunc("GET /api/v1/rooms/{id}", s.handleRoomGet)
	mux.HandleFunc("POST /api/v1/rooms", s.handleRoomCreate)
	mux.HandleFunc("GET /api/v1/worlds", s.handleWorlds)
	mux.HandleFunc("POST /api/v1/admin/world-assets", s.handleAdminWorldAssetUpload)
	mux.HandleFunc("POST /api/v1/admin/covers", s.handleAdminCoverUpload)
	mux.HandleFunc("GET /api/v1/worlds/{hash}/info", s.handleWorldInfo)
	mux.HandleFunc("HEAD /api/v1/worlds/{hash}", s.handleWorldHead)
	mux.HandleFunc("GET /api/v1/worlds/{hash}", s.handleWorldGet)
	mux.HandleFunc("HEAD /api/v1/covers/{hash}", s.handleCoverHead)
	mux.HandleFunc("GET /api/v1/covers/{hash}", s.handleCoverGet)
	mux.HandleFunc("HEAD /api/v1/avatars/{hash}", s.handleAvatarHead)
	mux.HandleFunc("PUT /api/v1/avatars/{hash}", s.handleAvatarPut)
	mux.HandleFunc("GET /api/v1/avatars/{hash}", s.handleAvatarGet)
	mux.HandleFunc("/ws", s.handleWS)

	srv := &http.Server{
		Handler:           withCORS(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.listener = ln
	s.addr = ln.Addr().String()
	s.httpSrv = srv

	if err := s.core.Start(ctx); err != nil {
		_ = ln.Close()
		s.listener = nil
		s.httpSrv = nil
		return err
	}

	tlsEnabled := cfg.TLSCertFile != "" && cfg.TLSKeyFile != ""
	if cfg.EnableLANDiscovery {
		if disc, err := startDiscoveryResponder(s.core, s.addr, tlsEnabled); err == nil {
			s.discovery = disc
		}
	}

	go func() {
		var serveErr error
		if tlsEnabled {
			serveErr = srv.ServeTLS(ln, cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// Listener closed unexpectedly.
		}
	}()

	return nil
}

// Addr returns the actual bound address (useful when ListenAddr is ":0").
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Stop gracefully shuts down HTTP/WS listeners, LAN discovery, and core.Server.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpSrv
	disc := s.discovery
	s.httpSrv = nil
	s.listener = nil
	s.discovery = nil
	s.mu.Unlock()

	if disc != nil {
		_ = disc.Close()
	}
	var stopErr error
	if srv != nil {
		stopErr = srv.Shutdown(ctx)
	}
	if err := s.core.Stop(); err != nil && stopErr == nil {
		stopErr = err
	}
	return stopErr
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.core.GetHealth())
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var uuids []string
	if raw := strings.TrimSpace(q.Get("uuids")); raw != "" {
		uuids = append(uuids, strings.Split(raw, ",")...)
	}
	for _, single := range q["uuid"] {
		if trimmed := strings.TrimSpace(single); trimmed != "" {
			uuids = append(uuids, trimmed)
		}
	}
	users := s.core.QueryUsersPresence(uuids)
	writeJSON(w, http.StatusOK, protocol.PresenceResultData{Users: users})
}

func (s *Server) handleRooms(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.core.GetRoomsResponse())
}

func (s *Server) handleWorlds(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.core.GetWorldsResponse())
}

func (s *Server) handleRoomCreate(w http.ResponseWriter, r *http.Request) {
	var req protocol.RoomCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	creator, _ := s.core.ValidateSessionToken(extractAdminSessionToken(r))
	var (
		info protocol.RoomInfo
		err  error
	)
	if strings.TrimSpace(req.WorldID) != "" || req.Visibility.IsPrivate() || creator != nil {
		info, err = s.core.CreateRoomFromRequest(creator, req)
	} else {
		info, err = s.core.CreateRoomWithOptions(req.Name, req.MaxPlayers, req.LayoutType, req.WorldType, req.RoundRadius)
	}
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrUSDWorldDisabled) || errors.Is(err, core.ErrUSDWorldLocked) {
			status = http.StatusForbidden
		} else if errors.Is(err, core.ErrWorldNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}

	sess := newWSSession(conn)
	sess.downloads = s.downloads
	sess.onDrop = s.core.RecordDroppedFrame
	defer sess.Close("handler_exit")

	// Phase 1 handshake: client must send "hello" text frame within timeout.
	hsCtx, hsCancel := context.WithTimeout(r.Context(), wsHandshakeTimeout)
	msgType, raw, err := conn.Read(hsCtx)
	hsCancel()
	if err != nil || msgType != websocket.MessageText {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected hello json")
		return
	}

	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Type != protocol.TypeHello {
		_ = conn.Close(websocket.StatusPolicyViolation, "expected hello message")
		return
	}
	var hello protocol.HelloData
	if err := json.Unmarshal(env.Data, &hello); err != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid hello payload")
		return
	}

	player, welcome, err := s.core.RegisterPlayer(hello, sess)
	if err != nil {
		if errPayload, mErr := protocol.MarshalEnvelope(protocol.TypeError, env.Seq, protocol.ErrorData{
			Code:    "JOIN_FAILED",
			Message: err.Error(),
		}); mErr == nil {
			_ = sess.writeFrame(r.Context(), websocket.MessageText, errPayload)
		}
		_ = conn.Close(websocket.StatusPolicyViolation, err.Error())
		return
	}
	defer s.core.UnregisterPlayer(player.ID, "disconnect")

	welcomeBytes, err := protocol.MarshalEnvelope(protocol.TypeWelcome, env.Seq, welcome)
	if err != nil {
		return
	}
	// Send the welcome before any voice or movement queued during registration.
	if err := sess.writeFrame(r.Context(), websocket.MessageText, welcomeBytes); err != nil {
		return
	}

	connCtx, connCancel := context.WithCancel(r.Context())
	defer connCancel()
	go sess.writeLoop(connCtx)

	for {
		mt, data, err := conn.Read(connCtx)
		if err != nil {
			return
		}
		switch mt {
		case websocket.MessageText:
			s.core.HandleTextMessage(player.ID, data)
		case websocket.MessageBinary:
			s.core.HandleBinaryFrame(player.ID, data)
		}
	}
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, HEAD, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Range, X-Session-Token, X-Filename")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges, X-World-Format, X-World-Plain-Size")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
