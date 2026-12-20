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
	period    int64
	bytes     int64
	nonMotion int64
}

// Each sender/recipient pair costs one copy per update, even across rooms.
type motionStream struct {
	receiver <-chan struct{} // session identity without retaining the socket or queues
	key      rtFrameKey
}

type motionCost struct {
	last time.Time
	size int64
}

// One pacer per gateway. A range request or an extra connection cannot
// multiply the available uplink. Only the HTTP body writers wait for a turn.
type downloadLimiter struct {
	capacity   int64 // bytes per second
	start      time.Time
	mu         sync.Mutex
	samples    [4]trafficSample
	streams    map[motionStream]motionCost
	batchBytes int64
	nextSweep  time.Time
	pressure   linkPressure
	turn       chan struct{}
	next       time.Time // protected by turn; no network writes while holding it
}

func newDownloadLimiter(mbps int) *downloadLimiter {
	l := &downloadLimiter{
		start:   time.Now(),
		turn:    make(chan struct{}, 1),
		streams: make(map[motionStream]motionCost),
	}
	l.setUplink(mbps)
	return l
}

func (l *downloadLimiter) setUplink(mbps int) {
	l.mu.Lock()
	l.capacity = int64(mbps) * 1_000_000 / 8
	l.mu.Unlock()
}

func (l *downloadLimiter) record(now time.Time, bytes int, delay time.Duration, motion bool) {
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
		if !motion {
			sample.nonMotion += int64(bytes)
		}
	}
	l.pressure.observe(now, delay)
}

// Use the busiest quarter second of the last second, including the current
// partial window. Counting a partial window as a full second underestimates
// traffic and lets downloads fill the socket buffers.
func (l *downloadLimiter) peaks(now time.Time) (all, nonMotion int64) {
	period := int64(now.Sub(l.start) / sampleWindow)
	for _, sample := range l.samples {
		if period-sample.period < int64(len(l.samples)) {
			all = max(all, sample.bytes)
			nonMotion = max(nonMotion, sample.nonMotion)
		}
	}
	return all * int64(time.Second/sampleWindow), nonMotion * int64(time.Second/sampleWindow)
}

func (l *downloadLimiter) trackMotion(stream motionStream, size int) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.capacity == 0 {
		return
	}
	// Allow for WebSocket framing and a share of the TCP/IP overhead.
	cost := motionCost{last: time.Now(), size: int64(size + 32)}
	l.batchBytes += cost.size - l.streams[stream].size
	l.streams[stream] = cost
}

// Spread one complete round of transforms and poses over the remaining
// uplink after speech and signaling. This limits load before TCP backs up.
func (l *downloadLimiter) motionInterval(now time.Time) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.capacity == 0 {
		return 0
	}
	if !now.Before(l.nextSweep) {
		for key, cost := range l.streams {
			if now.Sub(cost.last) >= time.Second {
				delete(l.streams, key)
				l.batchBytes -= cost.size
			}
		}
		l.nextSweep = now.Add(sampleWindow)
	}
	_, reserved := l.peaks(now)
	available := max(l.capacity/50, l.capacity*78/100-reserved)
	return min(time.Second, time.Duration(l.batchBytes)*time.Second/time.Duration(available))
}

// A negative rate means the limiter is disabled. Zero temporarily pauses
// resource transfers while voice and signaling use the available capacity.
func (l *downloadLimiter) rate(now time.Time) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.capacity == 0 {
		return -1
	}
	wsBytes, _ := l.peaks(now)
	budget := l.capacity * 95 / 100
	if wsBytes > 0 {
		budget = max(0, l.capacity*84/100-wsBytes)
	}
	if now.Before(l.pressure.severeUntil) {
		budget = min(budget, l.capacity/5)
	} else if now.Before(l.pressure.slowUntil) {
		budget = min(budget, l.capacity*2/5)
	}
	return budget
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

// Send headers even if the first body chunk must wait for spare bandwidth.
// Otherwise clients can mistake a deliberate pause for a dead server.
func (w *pacedResponse) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	if status == http.StatusOK || status == http.StatusPartialContent {
		if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
			flusher.Flush()
		}
	}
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
	for rate == 0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
		now = time.Now()
		rate = l.rate(now)
	}
	if rate < 0 {
		return remaining, nil
	}
	// At most 20 ms of credit per turn. Never accumulate a burst while idle.
	size := min(remaining, 32<<10, max(1, int(rate/50)))
	l.next = now.Add(time.Duration(int64(size) * int64(time.Second) / rate))
	return size, nil
}
