package transport

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	slowWrite    = 20 * time.Millisecond
	severeWrite  = 60 * time.Millisecond
	sampleWindow = 250 * time.Millisecond
)

// Pressure is local to each receiving WebSocket. The shared download budget
// also uses the same recovery windows, without reducing other peers' pose rates.
type linkPressure struct {
	slowUntil   time.Time
	severeUntil time.Time
}

func (p *linkPressure) observe(now time.Time, delay time.Duration) {
	if delay >= slowWrite {
		p.slowUntil = now.Add(3 * time.Second)
	}
	if delay >= severeWrite {
		p.severeUntil = now.Add(time.Second)
	}
}

func (p *linkPressure) motionInterval(now time.Time) time.Duration {
	switch {
	case now.Before(p.severeUntil):
		return time.Second / 15
	case now.Before(p.slowUntil):
		return time.Second / 30
	default:
		return 0
	}
}

type trafficSample struct {
	period int64
	bytes  int64
}

// One pacer per gateway. A range request or an extra connection cannot
// multiply the available uplink. Only the HTTP body writers wait for a turn.
type downloadLimiter struct {
	capacity int64 // bytes per second
	start    time.Time
	mu       sync.Mutex
	samples  [4]trafficSample
	pressure linkPressure
	turn     chan struct{}
	next     time.Time // protected by turn; no network writes while holding it
}

func newDownloadLimiter(mbps int) *downloadLimiter {
	l := &downloadLimiter{start: time.Now(), turn: make(chan struct{}, 1)}
	l.setUplink(mbps)
	return l
}

func (l *downloadLimiter) setUplink(mbps int) {
	l.mu.Lock()
	l.capacity = int64(mbps) * 1_000_000 / 8
	l.mu.Unlock()
}

func (l *downloadLimiter) record(now time.Time, bytes int, delay time.Duration) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	period := int64(now.Sub(l.start) / sampleWindow)
	sample := &l.samples[period%int64(len(l.samples))]
	if sample.period < period {
		*sample = trafficSample{period: period}
	}
	if sample.period == period {
		sample.bytes += int64(bytes)
	}
	l.pressure.observe(now, delay)
}

func (l *downloadLimiter) rate(now time.Time) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	period := int64(now.Sub(l.start) / sampleWindow)
	var wsBytes int64
	for _, sample := range l.samples {
		if period-sample.period < int64(len(l.samples)) {
			wsBytes += sample.bytes
		}
	}
	// Leave room for protocol overhead, reserve extra space during realtime
	// traffic and keep large downloads progressing even under sustained load.
	budget := l.capacity * 95 / 100
	switch {
	case now.Before(l.pressure.severeUntil):
		budget = l.capacity / 5
	case now.Before(l.pressure.slowUntil):
		budget = l.capacity * 2 / 5
	case wsBytes > 0:
		budget = l.capacity * 4 / 5
	}
	return max(l.capacity/20, min(budget, l.capacity*95/100-wsBytes))
}

func (l *downloadLimiter) wrap(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if l == nil {
		return w
	}
	return &pacedResponse{ResponseWriter: w, ctx: r.Context(), limiter: l}
}

type pacedResponse struct {
	http.ResponseWriter
	ctx     context.Context
	limiter *downloadLimiter
}

func (w *pacedResponse) Write(data []byte) (int, error) {
	written := 0
	for written < len(data) {
		size, err := w.limiter.grant(w.ctx, len(data)-written)
		if err != nil {
			return written, err
		}
		n, err := w.ResponseWriter.Write(data[written : written+size])
		written += n
		if err != nil {
			return written, err
		}
		if n != size {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

func (l *downloadLimiter) grant(ctx context.Context, remaining int) (int, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case l.turn <- struct{}{}:
	}
	defer func() { <-l.turn }()
	if delay := time.Until(l.next); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	now := time.Now()
	rate := l.rate(now)
	if rate <= 0 {
		return remaining, nil
	}
	// At most 20 ms of credit per turn. Never accumulate a burst while idle.
	size := min(remaining, 32<<10, int(rate/50))
	l.next = now.Add(time.Duration(int64(size) * int64(time.Second) / rate))
	return size, nil
}
