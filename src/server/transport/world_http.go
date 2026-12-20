package transport

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"vrmlanserver/src/server/core"
)

func (s *Server) handleRoomGet(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimSpace(r.PathValue("id"))
	idVal, err := strconv.ParseUint(idStr, 10, 32)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid room id"})
		return
	}
	info, ok := s.core.GetPublicRoomInfo(uint32(idVal))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "room not found"})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func extractAdminSessionToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-Session-Token")); tok != "" {
		return tok
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func extractUploadFilename(r *http.Request) string {
	if raw := strings.TrimSpace(r.Header.Get("X-Filename")); raw != "" {
		if decoded, err := url.QueryUnescape(raw); err == nil && strings.TrimSpace(decoded) != "" {
			return decoded
		}
		return raw
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("filename")); raw != "" {
		return raw
	}
	return ""
}

func (s *Server) handleAdminWorldAssetUpload(w http.ResponseWriter, r *http.Request) {
	tok := extractAdminSessionToken(r)
	if _, ok := s.core.ValidateWorldAdminSessionToken(tok); !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": core.ErrAdminRequired.Error()})
		return
	}
	if !s.core.USDWorldsEnabled() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": core.ErrUSDWorldDisabled.Error()})
		return
	}
	fileName := extractUploadFilename(r)
	if fileName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing X-Filename header or filename query parameter"})
		return
	}
	defer r.Body.Close()
	meta, err := s.core.WorldStore().ImportReader(r.Body, fileName)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrWorldAssetTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) handleAdminCoverUpload(w http.ResponseWriter, r *http.Request) {
	tok := extractAdminSessionToken(r)
	if _, ok := s.core.ValidateWorldAdminSessionToken(tok); !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": core.ErrAdminRequired.Error()})
		return
	}
	store := s.core.CoverStore()
	if store == nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cover store disabled"})
		return
	}
	defer r.Body.Close()
	hash, ct, size, err := store.ImportReader(r.Body, extractUploadFilename(r))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, core.ErrCoverTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"coverHash":   hash,
		"coverUrl":    "/api/v1/covers/" + hash,
		"contentType": ct,
		"size":        size,
	})
}

func (s *Server) handleWorldInfo(w http.ResponseWriter, r *http.Request) {
	if !s.core.USDWorldsEnabled() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": core.ErrUSDWorldDisabled.Error()})
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	info, err := s.core.GetWorldAssetInfo(hash)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrUSDWorldDisabled):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		case errors.Is(err, core.ErrInvalidWorldHash):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, core.ErrWorldAssetNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleWorldHead(w http.ResponseWriter, r *http.Request) {
	if !s.core.USDWorldsEnabled() {
		http.Error(w, core.ErrUSDWorldDisabled.Error(), http.StatusForbidden)
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	if !core.IsValidSHA256(hash) {
		http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		return
	}
	meta, ok := s.core.WorldStore().GetMeta(hash)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(meta.CipherSize, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-World-Format", meta.Format)
	w.Header().Set("X-World-Plain-Size", strconv.FormatInt(meta.PlainSize, 10))
	if meta.AssetKind != "" {
		w.Header().Set("X-World-Asset-Kind", meta.AssetKind)
	}
	if meta.BundleScene != "" {
		w.Header().Set("X-World-Scene-Name", meta.BundleScene)
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleWorldGet(w http.ResponseWriter, r *http.Request) {
	if !s.core.USDWorldsEnabled() {
		http.Error(w, core.ErrUSDWorldDisabled.Error(), http.StatusForbidden)
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	f, meta, modTime, err := s.core.WorldStore().Open(hash)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrInvalidWorldHash):
			http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		case errors.Is(err, core.ErrWorldAssetNotFound):
			http.Error(w, "world asset not found", http.StatusNotFound)
		default:
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-World-Format", meta.Format)
	w.Header().Set("X-World-Plain-Size", strconv.FormatInt(meta.PlainSize, 10))
	serveName := hash + ".usdz.enc"
	if meta.AssetKind == core.WorldAssetKindBundle {
		serveName = hash + ".bundle.enc"
	}
	if meta.AssetKind != "" {
		w.Header().Set("X-World-Asset-Kind", meta.AssetKind)
	}
	if meta.BundleScene != "" {
		w.Header().Set("X-World-Scene-Name", meta.BundleScene)
	}
	http.ServeContent(s.downloads.wrap(w, r), r, serveName, modTime, f)
}

func (s *Server) handleCoverHead(w http.ResponseWriter, r *http.Request) {
	store := s.core.CoverStore()
	if store == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	if !core.IsValidSHA256(hash) {
		http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		return
	}
	ct, size, ok := store.Has(hash)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleCoverGet(w http.ResponseWriter, r *http.Request) {
	store := s.core.CoverStore()
	if store == nil {
		http.Error(w, "cover not found", http.StatusNotFound)
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	f, ct, _, modTime, err := store.Open(hash)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrInvalidCoverHash):
			http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		case errors.Is(err, core.ErrCoverNotFound):
			http.Error(w, "cover not found", http.StatusNotFound)
		default:
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(s.downloads.wrap(w, r), r, hash, modTime, f)
}
