package core

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const AssetUploadTimeout = 600 * time.Second
const uploadIdleTimeout = 30 * time.Second

var errUploadIdle = errors.New("上传超时，连续 30 秒无传输进度")
var errUploadCanceled = errors.New("已取消上传")

// Keep avatar and world operations independent, including their cancellation.
type uploadSlot struct {
	mu     sync.Mutex
	cancel context.CancelCauseFunc
}

func (c *Client) beginUpload(parent context.Context, slot *uploadSlot) (context.Context, func(), error) {
	c.mu.RLock()
	sess := c.sess
	c.mu.RUnlock()
	if sess == nil {
		return nil, nil, errors.New("server not connected")
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.cancel != nil {
		return nil, nil, errors.New("已有上传正在进行")
	}
	deadline, stop := context.WithTimeout(parent, AssetUploadTimeout)
	ctx, cancel := context.WithCancelCause(deadline)
	slot.cancel = cancel
	go func() {
		select {
		case <-sess.done:
			cancel(errors.New("服务器连接已断开"))
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		slot.mu.Lock()
		slot.cancel = nil
		slot.mu.Unlock()
		cancel(nil)
		stop()
	}, nil
}

// BeginWorldUpload shares a single deadline across the model, companion GLB and cover.
func (c *Client) BeginWorldUpload(ctx context.Context) (context.Context, func(), error) {
	return c.beginUpload(ctx, &c.worldUpload)
}

func (c *Client) CancelUpload(avatar bool) {
	slot := &c.worldUpload
	if avatar {
		slot = &c.avatarUpload
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.cancel != nil {
		slot.cancel(errUploadCanceled)
	}
}

func newUploadClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{Transport: withServerRoutes(transport), Timeout: AssetUploadTimeout}
}

var assetUploadClient = newUploadClient()

type UploadProgress func(sent, total, bytesPerSecond int64)

// The HTTP transport pulls data as it writes. Track every read for the idle
// deadline, but only send UI updates a few times per second.
type progressReader struct {
	io.ReadCloser
	total, sent int64
	lastEmit    time.Time
	lastBytes   int64
	onProg      UploadProgress
	idle        *time.Timer
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.ReadCloser.Read(buf)
	if n > 0 {
		p.idle.Reset(uploadIdleTimeout)
		p.sent += int64(n)
		now := time.Now()
		elapsed := now.Sub(p.lastEmit)
		if p.onProg != nil && (elapsed >= 250*time.Millisecond || p.sent == p.total) {
			var speed int64
			if elapsed >= 100*time.Millisecond {
				speed = int64(float64(p.sent-p.lastBytes) / elapsed.Seconds())
			}
			p.onProg(p.sent, p.total, speed)
			p.lastEmit, p.lastBytes = now, p.sent
		}
	}
	return n, err
}

// Cover HEAD, body transfer and waiting for the server's acknowledgement.
// The response is a small JSON result, never the uploaded file.
func doUpload(req *http.Request, onProgress UploadProgress, limit int64) (int, []byte, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	defer cancel(nil)
	req = req.WithContext(ctx)
	idle := time.AfterFunc(uploadIdleTimeout, func() { cancel(errUploadIdle) })
	defer idle.Stop()
	if req.Body != nil {
		if onProgress != nil {
			onProgress(0, req.ContentLength, 0)
		}
		req.Body = &progressReader{
			ReadCloser: req.Body,
			total:      req.ContentLength,
			onProg:     onProgress,
			lastEmit:   time.Now(),
			idle:       idle,
		}
		req.GetBody = nil
	}
	resp, err := assetUploadClient.Do(req)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return 0, nil, cause
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	idle.Reset(uploadIdleTimeout)
	reply := &progressReader{ReadCloser: resp.Body, idle: idle}
	raw, err := io.ReadAll(io.LimitReader(reply, limit))
	if cause := context.Cause(ctx); cause != nil {
		return 0, nil, cause
	}
	return resp.StatusCode, raw, err
}
