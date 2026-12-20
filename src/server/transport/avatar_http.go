package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"vrmlanserver/src/server/core"
)

func (s *Server) handleAvatarHead(w http.ResponseWriter, r *http.Request) {
	store := s.core.AvatarStore()
	if store == nil {
		http.Error(w, "avatar store unavailable", http.StatusServiceUnavailable)
		return
	}
	hash := strings.ToLower(r.PathValue("hash"))
	if !core.IsValidSHA256(hash) {
		http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		return
	}
	size, ok := store.Has(hash)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleAvatarPut(w http.ResponseWriter, r *http.Request) {
	store := s.core.AvatarStore()
	if store == nil {
		http.Error(w, "avatar store unavailable", http.StatusServiceUnavailable)
		return
	}
	hash := strings.ToLower(r.PathValue("hash"))
	if !core.IsValidSHA256(hash) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid sha256 hash"})
		return
	}

	created, size, err := store.Put(hash, r.Body)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrAvatarTooLarge):
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		case errors.Is(err, core.ErrAvatarHashMismatch), errors.Is(err, core.ErrInvalidAvatarHash):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{
		"hash":    hash,
		"size":    size,
		"created": created,
	})
}

func (s *Server) handleAvatarGet(w http.ResponseWriter, r *http.Request) {
	store := s.core.AvatarStore()
	if store == nil {
		http.Error(w, "avatar store unavailable", http.StatusServiceUnavailable)
		return
	}
	hash := strings.ToLower(r.PathValue("hash"))
	rs, closer, _, modTime, err := store.OpenReadSeeker(hash)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrInvalidAvatarHash):
			http.Error(w, "invalid sha256 hash", http.StatusBadRequest)
		case errors.Is(err, core.ErrAvatarNotFound):
			http.Error(w, "avatar not found", http.StatusNotFound)
		default:
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return
	}
	if closer != nil {
		defer closer.Close()
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(s.downloads.wrap(w, r), r, hash+".vrm", modTime, rs)
}
