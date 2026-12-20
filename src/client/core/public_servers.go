package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Accept DNS names without resolving them during startup. The port belongs
// in its own field, and numeric addresses must pass net.ParseIP.
var publicServerDomain = regexp.MustCompile("^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?[.])+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$")

func publicServerHost(raw string) string {
	host := strings.TrimSpace(raw)
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	host = strings.ToLower(host)
	if len(host) > 253 || !publicServerDomain.MatchString(host) {
		return ""
	}
	return host
}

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
		host := publicServerHost(e.IP)
		if host == "" || e.Port < 1 || e.Port > 65535 {
			return nil, fmt.Errorf("invalid public server at index %d", i)
		}
		addr := net.JoinHostPort(host, strconv.Itoa(e.Port))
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
			Host: host, Port: e.Port, Password: e.Password, AutoConnect: true,
		})
	}
	return servers, nil
}
