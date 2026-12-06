package desktop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const mcpProtocolVersion = "2025-03-26"

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpToolAnnotations struct {
	Title          string `json:"title,omitempty"`
	ReadOnlyHint   *bool  `json:"readOnlyHint,omitempty"`
	IdempotentHint *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint  *bool  `json:"openWorldHint,omitempty"`
}

type mcpTool struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	InputSchema map[string]any      `json:"inputSchema"`
	Annotations *mcpToolAnnotations `json:"annotations,omitempty"`
}

type mcpContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpCallToolResult struct {
	Content []mcpContentBlock `json:"content"`
	IsError bool              `json:"isError,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func mcpTextResult(v any) mcpCallToolResult {
	var text string
	switch s := v.(type) {
	case string:
		text = s
	default:
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			text = fmt.Sprintf("%v", v)
		} else {
			text = string(b)
		}
	}
	return mcpCallToolResult{
		Content: []mcpContentBlock{{Type: "text", Text: text}},
	}
}

func mcpToolError(msg string) mcpCallToolResult {
	return mcpCallToolResult{
		IsError: true,
		Content: []mcpContentBlock{{Type: "text", Text: msg}},
	}
}

func writeMCPRPC(w http.ResponseWriter, status int, resp mcpResponse) {
	if resp.JSONRPC == "" {
		resp.JSONRPC = "2.0"
	}
	if len(resp.ID) == 0 {
		resp.ID = json.RawMessage("null")
	}
	writeBridgeJSON(w, status, resp)
}

func (g *botAPIGateway) handleMCPDelete(w http.ResponseWriter, r *http.Request) {
	// Stateless HTTP MCP endpoint acknowledges session teardown cleanly.
	w.WriteHeader(http.StatusNoContent)
}

func (g *botAPIGateway) handleMCP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 28<<20))
	if err != nil {
		writeMCPRPC(w, http.StatusBadRequest, mcpResponse{
			Error: &mcpRPCError{Code: -32700, Message: "failed reading request body"},
		})
		return
	}

	var req mcpRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeMCPRPC(w, http.StatusBadRequest, mcpResponse{
			Error: &mcpRPCError{Code: -32700, Message: "invalid JSON-RPC payload"},
		})
		return
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		writeMCPRPC(w, http.StatusBadRequest, mcpResponse{
			ID:    req.ID,
			Error: &mcpRPCError{Code: -32600, Message: "jsonrpc must be '2.0'"},
		})
		return
	}

	// JSON-RPC / MCP notifications require 202 Accepted with no JSON-RPC body.
	if strings.HasPrefix(req.Method, "notifications/") || len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &initParams)
		}
		protoVer := mcpProtocolVersion
		if v := strings.TrimSpace(initParams.ProtocolVersion); v == "2024-11-05" || v == "2025-03-26" || v == "2025-06-18" {
			protoVer = v
		}
		writeMCPRPC(w, http.StatusOK, mcpResponse{
			ID: req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    "vrm-bot-mcp",
					"version": "3.0.0",
				},
				"instructions": "Control a VRM multiplayer AI Bot avatar inside VRMLanServer. Always check connection state via vrm_bot_get_state before acting, or join a server first using vrm_bot_session(action='connect'). When the room is an XR scanned space, use vrm_bot_get_world_semantics to inspect structured furniture/doors/walls/floor bounds and distances; incoming chat/voice events also auto-attach a nearbyWorld summary.",
			},
		})

	case "ping":
		writeMCPRPC(w, http.StatusOK, mcpResponse{
			ID:     req.ID,
			Result: map[string]any{},
		})

	case "tools/list":
		writeMCPRPC(w, http.StatusOK, mcpResponse{
			ID: req.ID,
			Result: map[string]any{
				"tools": mcpToolDefinitions(),
			},
		})

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			writeMCPRPC(w, http.StatusBadRequest, mcpResponse{
				ID:    req.ID,
				Error: &mcpRPCError{Code: -32602, Message: "tools/call requires non-empty 'name' parameter"},
			})
			return
		}
		if params.Arguments == nil {
			params.Arguments = map[string]any{}
		}
		result := g.callMCPTool(r.Context(), strings.TrimSpace(params.Name), params.Arguments)
		writeMCPRPC(w, http.StatusOK, mcpResponse{
			ID:     req.ID,
			Result: result,
		})

	default:
		writeMCPRPC(w, http.StatusOK, mcpResponse{
			ID: req.ID,
			Error: &mcpRPCError{
				Code:    -32601,
				Message: fmt.Sprintf("Method not found: %s", req.Method),
			},
		})
	}
}

func mcpToolDefinitions() []mcpTool {
	return []mcpTool{
		{
			Name:        "vrm_bot_get_state",
			Description: "Query the Bot's full live state: connection status, self position/yaw/posture/animation, current room (with worldType) and free seats, XR spatial world summary (chunk count, semantic counts, nearby objects), nearby players (with distance, bearingDeg, and speaking flag), recent chat, and optionally saved VRM models & available VRM expressions.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"chatLimit": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"maximum":     200,
						"description": "Number of recent chat messages to include (default 30).",
					},
					"includeAssets": map[string]any{
						"type":        "boolean",
						"description": "Set true to also list saved VRM models and active avatar expression names.",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Get Bot World State", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_get_world_semantics",
			Description: "Query structured XR spatial mesh semantics in the current room (clustered objects with semantic label, Chinese name, surfaceType, center/boundsMin/boundsMax/size/normal/areaM2, distance, bearingDeg, and Chinese direction, plus roomBounds, floorY, ceilingY, and semanticCounts). Useful for understanding room geometry and navigating around furniture, doors, or players.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"origin": map[string]any{
						"type":        "string",
						"enum":        []string{"self", "player", "room", "point"},
						"description": "Reference origin for distance/bearing calculation (default 'self'). Use 'room' to list whole-room semantics sorted by area.",
					},
					"playerId": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "Target player ID (required when origin='player').",
					},
					"point": map[string]any{
						"type":        "array",
						"minItems":    3,
						"maxItems":    3,
						"items":       map[string]any{"type": "number"},
						"description": "3D world point [x, y, z] in meters (required when origin='point').",
					},
					"radius": map[string]any{
						"type":        "number",
						"minimum":     0,
						"description": "Optional search radius in meters from origin (0 or omitted returns whole room).",
					},
					"semantics": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional semantic filter list in English or Chinese (e.g. ['TABLE', 'CHAIR', 'DOOR'] or ['桌子', '椅子', '门']).",
					},
					"includeStructural": map[string]any{
						"type":        "boolean",
						"description": "Include structural surfaces FLOOR/CEILING/WALL/VIRTUAL_WALL (default true; set false to focus on furniture, doors, windows, and appliances).",
					},
					"maxObjects": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     200,
						"description": "Maximum number of semantic objects to return (default 40, max 200).",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Get XR World Mesh Semantics", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_get_vision",
			Description: "Capture a clean HUD-free 3D JPEG screenshot from the Bot's eye view ('first_person'), a target player's full-body portrait ('look_at'), or an aerial view ('overview'), along with frustum-visible player bounding boxes and distances.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"mode": map[string]any{
						"type":        "string",
						"enum":        []string{"first_person", "look_at", "overview"},
						"description": "Camera framing mode (default 'first_person').",
					},
					"playerId": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "Required when mode='look_at': numeric ID of the target player.",
					},
					"width": map[string]any{
						"type":        "integer",
						"minimum":     160,
						"maximum":     1280,
						"description": "Output JPEG width in pixels (default 640).",
					},
					"height": map[string]any{
						"type":        "integer",
						"minimum":     120,
						"maximum":     720,
						"description": "Output JPEG height in pixels (default 360).",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Capture 3D Vision", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_get_photos",
			Description: "List and optionally inspect real-world JPEG photos captured and shared by XR players in the room (saved locally with filePath, resolution, sender info, and nearby XR semantics). Supports filtering unconsumed photos and returning inline MCP image blocks.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"unconsumedOnly": map[string]any{
						"type":        "boolean",
						"description": "When true, return only photos not yet acknowledged as consumed (default false).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     50,
						"description": "Maximum number of recent photos to return (default 10).",
					},
					"includeImage": map[string]any{
						"type":        "boolean",
						"description": "When true, includes inline MCP image blocks alongside metadata (default true).",
					},
					"markConsumed": map[string]any{
						"type":        "boolean",
						"description": "When true, marks the returned photos as consumed/acknowledged (default false).",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Get Player Shared Photos", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_poll_events",
			Description: "Poll incremental room events after sinceSeq (chat messages, player joins/leaves/seats, lifecycle changes, ASR transcripts, and finalized VAD speech utterances with download URLs and optional inline WAV base64). Chat and voice events in XR rooms automatically carry nearbyWorld spatial mesh semantics around Bot and speaker.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"sinceSeq": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"description": "Return events strictly newer than this sequence number (default 0).",
					},
					"limit": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"maximum":     200,
						"description": "Maximum events to return (default 50).",
					},
					"topics": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional topic filter list (e.g. ['chat', 'voice_utterance']). Omit for all topics.",
					},
					"excludeSelf": map[string]any{
						"type":        "boolean",
						"description": "When true, omits events originated by the Bot itself (such as its own chat broadcasts).",
					},
					"includeAudioBase64": map[string]any{
						"type":        "boolean",
						"description": "When true, embeds wavBase64 (<= 4 MB) inside voice_utterance events for direct speech transcription.",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Poll Room & Voice Events", ReadOnlyHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_session",
			Description: "Connect to a VRMLanServer (automatically using Headless/Bot clientType=0), disconnect, or switch to another room.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action": map[string]any{
						"type": "string",
						"enum": []string{"connect", "disconnect", "switch_room"},
					},
					"serverAddr": map[string]any{
						"type":        "string",
						"description": "Required for action='connect' (e.g. '127.0.0.1:25545').",
					},
					"password": map[string]any{
						"type":        "string",
						"description": "Optional room password for action='connect'.",
					},
					"roomId": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"description": "Target room ID (optional for connect, required for switch_room).",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Manage Session & Room", IdempotentHint: boolPtr(false)},
		},
		{
			Name:        "vrm_bot_seat",
			Description: "Move the Bot into an unoccupied room seat ('select') or snap back to its currently assigned seat pose ('reset').",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action": map[string]any{
						"type": "string",
						"enum": []string{"select", "reset"},
					},
					"seatIndex": map[string]any{
						"type":        "integer",
						"minimum":     1,
						"description": "Target seat number (required when action='select').",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Select or Reset Seat", IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_set_avatar",
			Description: "Equip a VRM avatar by saved library modelId or a local .vrm filePath and announce it to the connected room.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"modelId": map[string]any{
						"type":        "string",
						"description": "Saved model ID from vrm_bot_get_state(includeAssets=true).",
					},
					"filePath": map[string]any{
						"type":        "string",
						"description": "Absolute or relative path to a local .vrm file (<= 100 MB).",
					},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Set Bot VRM Avatar", IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_move",
			Description: "Navigate smoothly around scene obstacles to world coordinates ('move_to'), pathfind-follow a player with auto-teleport when too far/unreachable ('follow'), turn head/body to gaze ('look_at'), or stop ('stop').",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"mode"},
				"properties": map[string]any{
					"mode":             map[string]any{"type": "string", "enum": []string{"move_to", "follow", "look_at", "stop"}},
					"x":                map[string]any{"type": "number"},
					"z":                map[string]any{"type": "number"},
					"playerId":         map[string]any{"type": "integer", "minimum": 1},
					"distance":         map[string]any{"type": "number", "minimum": 0.5, "maximum": 10},
					"teleportDistance": map[string]any{"type": "number", "minimum": 3, "maximum": 50, "description": "Auto-teleport threshold in meters when following a player too far or blocked (default max(distance + 6, 10))."},
					"yaw":              map[string]any{"type": "number"},
					"pitch":            map[string]any{"type": "number"},
					"sprint":           map[string]any{"type": "boolean"},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Move, Follow or Gaze", IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_action",
			Description: "Switch body posture ('stand', 'crouch', 'prone') and/or trigger a jump.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"posture": map[string]any{"type": "string", "enum": []string{"stand", "crouch", "prone"}},
					"jump":    map[string]any{"type": "boolean"},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Change Posture or Jump", IdempotentHint: boolPtr(false)},
		},
		{
			Name:        "vrm_bot_expression",
			Description: "Set timed facial expression blend weights (e.g. {'happy':0.9}) with smooth fade-in/fade-out; pass empty blends {} to reset all active expressions.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"blends"},
				"properties": map[string]any{
					"blends": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
					},
					"durationMs": map[string]any{"type": "number", "minimum": 0, "description": "Hold time before fading back to neutral (0 = persistent)."},
					"fadeMs":     map[string]any{"type": "number", "minimum": 0, "maximum": 5000, "description": "Fade-in/out duration in ms (default 250)."},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Set Facial Expression", IdempotentHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_vrma",
			Description: "Play a local .vrma skeletal animation file (e.g. dance/wave) or stop VRMA playback and return to procedural animation.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":   map[string]any{"type": "string", "enum": []string{"play", "stop"}},
					"filePath": map[string]any{"type": "string", "description": "Local .vrma path (<= 30 MB, required for action='play')."},
					"loop":     map[string]any{"type": "boolean", "description": "Loop playback (default true)."},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Play or Stop VRMA Animation", IdempotentHint: boolPtr(false)},
		},
		{
			Name:        "vrm_bot_send_chat",
			Description: "Broadcast a text chat message to everyone in the Bot's current room (max 500 characters).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"text": map[string]any{"type": "string", "minLength": 1, "maxLength": 500},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Send Room Chat", OpenWorldHint: boolPtr(true)},
		},
		{
			Name:        "vrm_bot_voice",
			Description: "Speak a WAV/PCM16 audio clip in 20ms frames into the room (automatically driving 'aa' lip-sync) or immediately interrupt active speech playback.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action"},
				"properties": map[string]any{
					"action":      map[string]any{"type": "string", "enum": []string{"speak", "stop"}},
					"wavPath":     map[string]any{"type": "string", "description": "Local .wav path (<= 20 MB)."},
					"wavBase64":   map[string]any{"type": "string", "description": "Base64-encoded WAV audio (<= 20 MB)."},
					"pcm16Base64": map[string]any{"type": "string", "description": "Base64-encoded 16kHz mono PCM16LE bytes (<= 20 MB)."},
					"interrupt":   map[string]any{"type": "boolean", "description": "Interrupt current speech queue before playing this clip."},
				},
			},
			Annotations: &mcpToolAnnotations{Title: "Speak or Stop Bot Voice", OpenWorldHint: boolPtr(true)},
		},
	}
}

func argString(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func argInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return def
	}
}

func argFloat(args map[string]any, key string, def float64) float64 {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if n, ok := v.(float64); ok {
		return n
	}
	return def
}

func argBool(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func (g *botAPIGateway) callMCPTool(ctx context.Context, name string, args map[string]any) mcpCallToolResult {
	switch name {
	case "vrm_bot_get_state":
		chatLimit := argInt(args, "chatLimit", 30)
		if chatLimit < 0 {
			chatLimit = 0
		} else if chatLimit > maxBotChatHistory {
			chatLimit = maxBotChatHistory
		}
		includeAssets := argBool(args, "includeAssets", false)
		return mcpTextResult(g.buildStatePayload(ctx, chatLimit, includeAssets))

	case "vrm_bot_get_world_semantics":
		req := botWorldSemanticsRequest{
			Origin:            argString(args, "origin"),
			PlayerID:          uint32(max(0, argInt(args, "playerId", 0))),
			Radius:            max(0.0, argFloat(args, "radius", 0)),
			IncludeStructural: argBool(args, "includeStructural", true),
			MaxObjects:        argInt(args, "maxObjects", 0),
		}
		switch rawSem := args["semantics"].(type) {
		case []any:
			for _, item := range rawSem {
				if s, ok := item.(string); ok {
					req.Semantics = append(req.Semantics, s)
				}
			}
		case []string:
			req.Semantics = append(req.Semantics, rawSem...)
		case string:
			req.Semantics = strings.Split(rawSem, ",")
		}
		if rawPt, ok := args["point"]; ok && rawPt != nil {
			arr, okArr := rawPt.([]any)
			if !okArr || len(arr) != 3 {
				return mcpToolError("Invalid 'point' parameter: expected [x, y, z] array of 3 numbers.")
			}
			for i := 0; i < 3; i++ {
				f, okNum := arr[i].(float64)
				if !okNum {
					return mcpToolError("Invalid 'point' parameter: expected numeric [x, y, z] coordinates.")
				}
				req.Point[i] = float32(f)
			}
			req.HasPoint = true
		}
		res, err := g.queryWorldSemantics(ctx, req)
		if err != nil {
			hint := ""
			if !g.bridge.activeClient().IsConnected() {
				hint = " Bot is not connected yet; call vrm_bot_session(action='connect', serverAddr=...) first."
			}
			return mcpToolError(err.Error() + hint)
		}
		return mcpTextResult(res)

	case "vrm_bot_get_vision":
		mode := argString(args, "mode")
		playerID := argInt(args, "playerId", 0)
		width := argInt(args, "width", 640)
		height := argInt(args, "height", 360)
		res, _, err := g.captureVision(ctx, botVisionOptions{
			Mode:     mode,
			PlayerID: uint32(max(0, playerID)),
			Width:    width,
			Height:   height,
		})
		if err != nil {
			hint := ""
			if !g.bridge.activeClient().IsConnected() {
				hint = " Bot is not connected yet; call vrm_bot_session(action='connect', serverAddr=...) first."
			}
			return mcpToolError(err.Error() + hint)
		}
		metaBytes, _ := json.MarshalIndent(map[string]any{
			"mode":           res.Mode,
			"width":          res.Width,
			"height":         res.Height,
			"cameraPos":      res.CameraPos,
			"cameraTarget":   res.CameraTarget,
			"visiblePlayers": res.VisiblePlayers,
			"capturedAt":     res.CapturedAt,
		}, "", "  ")
		return mcpCallToolResult{
			Content: []mcpContentBlock{
				{
					Type:     "image",
					Data:     res.ImageBase64,
					MimeType: "image/jpeg",
				},
				{
					Type: "text",
					Text: string(metaBytes),
				},
			},
		}

	case "vrm_bot_get_photos":
		if g.photoStore == nil {
			return mcpTextResult(map[string]any{"photos": []any{}, "count": 0})
		}
		unconsumedOnly := argBool(args, "unconsumedOnly", false)
		limit := argInt(args, "limit", 10)
		if limit <= 0 {
			limit = 10
		} else if limit > maxBotStoredPhotos {
			limit = maxBotStoredPhotos
		}
		includeImage := argBool(args, "includeImage", true)
		markConsumed := argBool(args, "markConsumed", false)

		records := g.photoStore.List(unconsumedOnly, nil, limit)
		if markConsumed && len(records) > 0 {
			ids := make([]string, 0, len(records))
			for _, rec := range records {
				ids = append(ids, rec.ID)
			}
			g.photoStore.Ack(ids)
			for i := range records {
				records[i].Consumed = true
			}
		}

		blocks := make([]mcpContentBlock, 0, len(records)+1)
		if includeImage {
			for _, rec := range records {
				if _, data, ok := g.photoStore.Get(rec.ID); ok && len(data) > 0 {
					mime := strings.TrimSpace(rec.MimeType)
					if mime == "" {
						mime = "image/jpeg"
					}
					blocks = append(blocks, mcpContentBlock{
						Type:     "image",
						Data:     base64.StdEncoding.EncodeToString(data),
						MimeType: mime,
					})
				}
			}
		}
		metaBytes, _ := json.MarshalIndent(map[string]any{
			"photos": records,
			"count":  len(records),
		}, "", "  ")
		blocks = append(blocks, mcpContentBlock{
			Type: "text",
			Text: string(metaBytes),
		})
		return mcpCallToolResult{Content: blocks}

	case "vrm_bot_poll_events":
		sinceSeq := uint64(max(0, argInt(args, "sinceSeq", 0)))
		limit := argInt(args, "limit", 50)
		includeAudio := argBool(args, "includeAudioBase64", false)
		excludeSelf := argBool(args, "excludeSelf", false)

		var rawTopics []string
		switch tv := args["topics"].(type) {
		case []any:
			for _, item := range tv {
				if s, ok := item.(string); ok {
					rawTopics = append(rawTopics, s)
				}
			}
		case []string:
			rawTopics = append(rawTopics, tv...)
		case string:
			rawTopics = strings.Split(tv, ",")
		}
		var (
			topicsMap map[string]bool
			allTopics = true
		)
		if len(rawTopics) > 0 {
			topicsMap, allTopics = parseTopicFilter(rawTopics)
			if !allTopics && len(topicsMap) == 0 {
				allTopics = true
			}
		}

		events, lastSeq, hasMore, truncated := g.pollEventsFiltered(sinceSeq, limit, topicsMap, allTopics, excludeSelf)

		outEvents := make([]map[string]any, 0, len(events))
		for _, ev := range events {
			item := map[string]any{
				"seq":       ev.Seq,
				"topic":     ev.Topic,
				"type":      ev.Type,
				"timestamp": ev.Timestamp,
				"data":      ev.Data,
			}
			if includeAudio && ev.Type == "voice_utterance" && g.bridge.botAudio != nil {
				if dataBytes, err := json.Marshal(ev.Data); err == nil {
					var metaMap map[string]any
					if json.Unmarshal(dataBytes, &metaMap) == nil {
						if uttID, _ := metaMap["id"].(string); uttID != "" {
							if wav, ok := g.bridge.botAudio.GetUtteranceWAV(uttID); ok && len(wav) <= 4*1024*1024 {
								metaMap["wavBase64"] = base64.StdEncoding.EncodeToString(wav)
								item["data"] = metaMap
							}
						}
					}
				}
			}
			outEvents = append(outEvents, item)
		}
		return mcpTextResult(map[string]any{
			"events":    outEvents,
			"lastSeq":   lastSeq,
			"hasMore":   hasMore,
			"truncated": truncated,
		})

	case "vrm_bot_session":
		action := strings.ToLower(argString(args, "action"))
		switch action {
		case "connect":
			addr := argString(args, "serverAddr")
			if addr == "" {
				return mcpToolError("vrm_bot_session(action='connect') requires 'serverAddr' (e.g. '127.0.0.1:25545').")
			}
			params := map[string]any{
				"serverAddr": addr,
				"password":   argString(args, "password"),
			}
			if _, hasRoom := args["roomId"]; hasRoom {
				params["roomId"] = max(0, argInt(args, "roomId", 0))
			}
			rpcCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			raw, err := g.bridge.CallFrontendRPC(rpcCtx, "session.connect", params)
			cancel()
			if err != nil {
				return mcpToolError(fmt.Sprintf("Failed to connect to %s: %v", addr, err))
			}
			var out any
			_ = json.Unmarshal(raw, &out)
			return mcpTextResult(out)

		case "disconnect":
			if g.bridge.botStatusSnapshot().RPCConnected {
				rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				raw, err := g.bridge.CallFrontendRPC(rpcCtx, "session.disconnect", nil)
				cancel()
				if err == nil {
					var out any
					_ = json.Unmarshal(raw, &out)
					return mcpTextResult(out)
				}
			}
			g.bridge.activeClient().Disconnect()
			return mcpTextResult(map[string]any{"disconnected": true})

		case "switch_room":
			if !g.bridge.activeClient().IsConnected() {
				return mcpToolError("Bot is not connected to any server. Call vrm_bot_session(action='connect', serverAddr=...) first.")
			}
			if _, ok := args["roomId"]; !ok {
				return mcpToolError("vrm_bot_session(action='switch_room') requires 'roomId'.")
			}
			roomID := uint32(max(0, argInt(args, "roomId", 0)))
			if err := g.bridge.activeClient().SwitchRoom(roomID); err != nil {
				return mcpToolError(fmt.Sprintf("Failed switching to room #%d: %v", roomID, err))
			}
			return mcpTextResult(map[string]any{"ok": true, "roomId": roomID})

		default:
			return mcpToolError("Invalid action for vrm_bot_session: use 'connect', 'disconnect', or 'switch_room'.")
		}

	case "vrm_bot_seat":
		if !g.bridge.activeClient().IsConnected() {
			return mcpToolError("Bot is not connected to a room. Call vrm_bot_session(action='connect', serverAddr=...) first.")
		}
		action := strings.ToLower(argString(args, "action"))
		switch action {
		case "select":
			seatIndex := argInt(args, "seatIndex", 0)
			room := g.bridge.activeClient().Room()
			maxSeats := max(7, room.MaxPlayers)
			if room.MaxPlayers > 0 {
				maxSeats = room.MaxPlayers
			}
			if seatIndex < 1 || seatIndex > maxSeats {
				return mcpToolError(fmt.Sprintf("Invalid seatIndex %d: must be between 1 and %d. Call vrm_bot_get_state to inspect room.freeSeats.", seatIndex, maxSeats))
			}
			occupied := make(map[int]uint32)
			selfID := g.bridge.activeClient().PlayerID()
			for _, p := range g.bridge.activeClient().Players() {
				if p.PlayerID != selfID && p.SeatIndex > 0 {
					occupied[p.SeatIndex] = p.PlayerID
				}
			}
			if occID, taken := occupied[seatIndex]; taken {
				freeSeats := make([]int, 0, maxSeats)
				selfSeat := g.bridge.activeClient().SeatIndex()
				for s := 1; s <= maxSeats; s++ {
					if occupied[s] == 0 && s != selfSeat {
						freeSeats = append(freeSeats, s)
					}
				}
				return mcpToolError(fmt.Sprintf("Seat #%d is already occupied by player #%d. Available free seats: %v", seatIndex, occID, freeSeats))
			}
			if err := g.bridge.activeClient().SelectSeat(seatIndex); err != nil {
				return mcpToolError(err.Error())
			}
			return mcpTextResult(map[string]any{"ok": true, "seatIndex": seatIndex})

		case "reset":
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.seat.reset", nil)
			cancel()
			if err != nil {
				return mcpToolError(err.Error())
			}
			var out any
			_ = json.Unmarshal(raw, &out)
			return mcpTextResult(out)

		default:
			return mcpToolError("Invalid action for vrm_bot_seat: use 'select' or 'reset'.")
		}

	case "vrm_bot_set_avatar":
		res, _, err := g.applyBotAvatar(ctx, argString(args, "modelId"), argString(args, "filePath"))
		if err != nil {
			return mcpToolError(fmt.Sprintf("%s Call vrm_bot_get_state(includeAssets=true) to list available saved models or pass a valid .vrm filePath.", err.Error()))
		}
		return mcpTextResult(res)

	case "vrm_bot_move":
		mode := argString(args, "mode")
		switch mode {
		case "move_to", "follow", "look_at", "stop":
		default:
			return mcpToolError("Invalid mode for vrm_bot_move: use 'move_to', 'follow', 'look_at', or 'stop'.")
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.motion.move", args)
		cancel()
		if err != nil {
			return mcpToolError(err.Error())
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		return mcpTextResult(out)

	case "vrm_bot_action":
		posture := argString(args, "posture")
		if posture != "" && posture != "stand" && posture != "crouch" && posture != "prone" {
			return mcpToolError("Invalid posture: must be 'stand', 'crouch', or 'prone'.")
		}
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.motion.action", map[string]any{
			"posture": posture,
			"jump":    argBool(args, "jump", false),
		})
		cancel()
		if err != nil {
			return mcpToolError(err.Error())
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		return mcpTextResult(out)

	case "vrm_bot_expression":
		blends := map[string]float64{}
		if rawMap, ok := args["blends"].(map[string]any); ok {
			for k, val := range rawMap {
				if f, ok := val.(float64); ok {
					blends[k] = f
				}
			}
		}
		fadeMs := argFloat(args, "fadeMs", 250)
		if fadeMs < 0 {
			fadeMs = 0
		} else if fadeMs > 5000 {
			fadeMs = 5000
		}
		durationMs := argFloat(args, "durationMs", 0)
		rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.expression.set", map[string]any{
			"blends":     blends,
			"durationMs": durationMs,
			"fadeMs":     fadeMs,
		})
		cancel()
		if err != nil {
			return mcpToolError(fmt.Sprintf("%s Call vrm_bot_get_state(includeAssets=true) to inspect loaded expressions or equip a VRM via vrm_bot_set_avatar.", err.Error()))
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		return mcpTextResult(out)

	case "vrm_bot_vrma":
		action := strings.ToLower(argString(args, "action"))
		switch action {
		case "stop":
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.vrma", map[string]any{"action": "stop"})
			cancel()
			if err != nil {
				return mcpToolError(err.Error())
			}
			var out any
			_ = json.Unmarshal(raw, &out)
			return mcpTextResult(out)

		case "play":
			cleanPath, _, err := validateBotLocalFile(argString(args, "filePath"), []string{".vrma"}, maxBotVRMAFileSize)
			if err != nil {
				return mcpToolError(err.Error())
			}
			token := g.registerTempVRMA(cleanPath)
			loop := argBool(args, "loop", true)
			rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			raw, err := g.bridge.CallFrontendRPC(rpcCtx, "bot.vrma", map[string]any{
				"action": "play",
				"token":  token,
				"name":   filepath.Base(cleanPath),
				"loop":   loop,
			})
			cancel()
			if err != nil {
				return mcpToolError(err.Error())
			}
			var out any
			_ = json.Unmarshal(raw, &out)
			return mcpTextResult(out)

		default:
			return mcpToolError("Invalid action for vrm_bot_vrma: use 'play' (with filePath) or 'stop'.")
		}

	case "vrm_bot_send_chat":
		text := argString(args, "text")
		if text == "" {
			return mcpToolError("vrm_bot_send_chat requires non-empty 'text'.")
		}
		if utf8.RuneCountInString(text) > 500 {
			return mcpToolError("Chat text exceeds 500 characters limit.")
		}
		if !g.bridge.activeClient().IsConnected() {
			return mcpToolError("Bot is not connected to a server. Call vrm_bot_session(action='connect', serverAddr=...) first.")
		}
		if err := g.bridge.activeClient().SendChat(text); err != nil {
			return mcpToolError(err.Error())
		}
		g.clearThinkingIfActive()
		return mcpTextResult(map[string]any{"ok": true, "text": text})

	case "vrm_bot_voice":
		if g.bridge.botAudio == nil {
			return mcpToolError("Bot audio pipeline is unavailable.")
		}
		action := strings.ToLower(argString(args, "action"))
		if action == "stop" {
			g.bridge.botAudio.StopSpeaking()
			return mcpTextResult(map[string]any{"ok": true, "stopped": true})
		}
		if action != "speak" {
			return mcpToolError("Invalid action for vrm_bot_voice: use 'speak' or 'stop'.")
		}
		if !g.bridge.activeClient().IsConnected() {
			return mcpToolError("Bot is not connected to a server. Call vrm_bot_session(action='connect', serverAddr=...) first.")
		}
		interrupt := argBool(args, "interrupt", false)

		var (
			pcm16 []byte
			err   error
		)
		if wavPath := argString(args, "wavPath"); wavPath != "" {
			cleanPath, _, vErr := validateBotLocalFile(wavPath, []string{".wav"}, maxBotWAVFileSize)
			if vErr != nil {
				return mcpToolError(vErr.Error())
			}
			wavBytes, rErr := os.ReadFile(cleanPath)
			if rErr != nil {
				return mcpToolError(rErr.Error())
			}
			pcm16, err = decodeWAVToPCM16Mono16k(wavBytes)
		} else if wavB64 := argString(args, "wavBase64"); wavB64 != "" {
			wavBytes, dErr := base64.StdEncoding.DecodeString(wavB64)
			if dErr != nil {
				return mcpToolError("Invalid wavBase64 payload.")
			}
			if len(wavBytes) > maxBotWAVFileSize {
				return mcpToolError("wavBase64 exceeds 20 MB limit.")
			}
			pcm16, err = decodeWAVToPCM16Mono16k(wavBytes)
		} else if pcmB64 := argString(args, "pcm16Base64"); pcmB64 != "" {
			pcm16, err = base64.StdEncoding.DecodeString(pcmB64)
			if err != nil {
				return mcpToolError("Invalid pcm16Base64 payload.")
			}
			if len(pcm16) > maxBotWAVFileSize {
				return mcpToolError("pcm16Base64 exceeds 20 MB limit.")
			}
		} else {
			return mcpToolError("vrm_bot_voice(action='speak') requires one of 'wavPath', 'wavBase64', or 'pcm16Base64'.")
		}
		if err != nil {
			return mcpToolError(err.Error())
		}
		durMs, frames, qLen := g.bridge.botAudio.EnqueuePCM16(pcm16, interrupt)
		g.clearThinkingIfActive()
		return mcpTextResult(map[string]any{
			"ok":         true,
			"durationMs": durMs,
			"frames":     frames,
			"queueLen":   qLen,
			"interrupt":  interrupt,
		})

	default:
		return mcpToolError(fmt.Sprintf("Unknown tool '%s'. Call tools/list to inspect the 14 supported vrm_bot_* tools.", name))
	}
}
