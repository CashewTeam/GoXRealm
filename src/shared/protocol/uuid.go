package protocol

import (
	"crypto/rand"
	"fmt"
	"strings"
)

// NewUUIDv4 generates a random RFC 4122 version 4 UUID string.
func NewUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// NormalizeUUID trims whitespace and lowercases a UUID, returning empty if invalid length.
func NormalizeUUID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) < 8 || len(s) > 64 {
		return ""
	}
	return s
}
