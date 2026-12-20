package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// These defaults are merged only into live connections. Never persist them in
// the profile store or return their passwords to the server editor.
func ParsePublicServers(raw string) ([]SavedServer, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var entries []struct {
		Name     string `json:"name"`
		IP       string `json:"ip"`
		Port     int    `json:"port"`
		Password string `json:"password"`
	}
	if json.Unmarshal([]byte(raw), &entries) != nil || entries == nil {
		return nil, errors.New("invalid public server list")
	}
	var servers []SavedServer
	seen := make(map[string]bool)
	for i, e := range entries {
		ip := net.ParseIP(strings.TrimSpace(e.IP))
		if ip == nil || e.Port < 1 || e.Port > 65535 {
			return nil, fmt.Errorf("invalid public server at index %d", i)
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(e.Port))
		if seen[addr] {
			continue
		}
		seen[addr] = true
		name := strings.TrimSpace(e.Name)
		if name == "" {
			name = fmt.Sprintf("公共服务器 %d", i+1)
		}
		digest := sha256.Sum256([]byte(addr))
		servers = append(servers, SavedServer{
			ID: fmt.Sprintf("public-%x", digest[:12]), Name: name,
			Host: ip.String(), Port: e.Port, Password: e.Password, AutoConnect: true,
		})
	}
	return servers, nil
}
