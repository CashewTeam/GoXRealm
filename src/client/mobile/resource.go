package mobile

import (
	"errors"
	"io"
	"net/http"
	"time"

	clientcore "vrmlanserver/src/client/core"
)

// ResourceStream keeps large world and avatar transfers out of the Java heap.
// The Kotlin cache still verifies hashes and commits files atomically.
type ResourceStream struct {
	response *http.Response
}

func OpenResource(rawURL, method string, timeoutMs int64) (*ResourceStream, error) {
	if method != http.MethodGet && method != http.MethodHead {
		return nil, errors.New("unsupported resource method")
	}
	req, err := http.NewRequest(method, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	timeout := clientcore.AssetDownloadTimeout
	if timeoutMs > 0 && timeoutMs < timeout.Milliseconds() {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	}
	resp, err := clientcore.NewServerHTTPClient(timeout).Do(req)
	if err != nil {
		return nil, err
	}
	return &ResourceStream{response: resp}, nil
}

func (s *ResourceStream) StatusCode() int      { return s.response.StatusCode }
func (s *ResourceStream) ContentLength() int64 { return s.response.ContentLength }

// ReadChunk returns nil at EOF. Reuse the caller's streaming checks on every chunk.
func (s *ResourceStream) ReadChunk(limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, errors.New("invalid chunk length")
	}
	buf := make([]byte, min(limit, 64*1024))
	n, err := io.ReadFull(s.response.Body, buf)
	if err == io.EOF {
		return nil, nil
	}
	if err != nil && (err != io.ErrUnexpectedEOF || n == 0) {
		return nil, err
	}
	return buf[:n], nil
}

func (s *ResourceStream) Close() { s.response.Body.Close() }
