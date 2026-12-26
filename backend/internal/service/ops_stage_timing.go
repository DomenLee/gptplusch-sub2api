package service

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Only the handler/SSE consumer accesses StageTiming. Transport callbacks close
// over a separate, synchronized object per send, never the request or gin.Context.
type StageTiming struct {
	ops                                       *OpsService
	start, read, route, firstForward, forward time.Time
	bytes, forwards, sends                    int
	wire                                      *stageWire
	event, visible, text, flush               time.Time
}

type stageWire struct {
	mu                                  sync.Mutex
	start, acquire, got, written, first time.Time
	reused                              bool
	connections                         int
}

const timingKey = "ops.responses.timing"

func normalizeTimingGroups(raw string) (string, error) {
	if len(raw) > 1024 {
		return "", errors.New("too many timing groups")
	}
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	ids := strings.Split(raw, ",")
	for i, id := range ids {
		n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
		if err != nil || n < 1 {
			return "", errors.New("invalid timing_group_ids: expected comma-separated positive IDs")
		}
		ids[i] = strconv.FormatInt(n, 10)
	}
	return strings.Join(ids, ","), nil
}

func (s *OpsService) BeginStageTiming(c *gin.Context, group *int64, start, read, route time.Time, size int) *StageTiming {
	if s == nil || !s.IsMonitoringEnabled(c.Request.Context()) {
		return nil
	}
	cfg := s.OpsAdvancedSettingsSnapshot()
	if !cfg.TimingEnabled {
		return nil
	}
	if cfg.TimingGroupIDs != "" && (group == nil || !strings.Contains(","+cfg.TimingGroupIDs+",", ","+strconv.FormatInt(*group, 10)+",")) {
		return nil
	}
	t := &StageTiming{ops: s, start: start, read: read, route: route, bytes: size}
	c.Set(timingKey, t)
	return t
}

func (t *StageTiming) Forward(at time.Time) {
	if t == nil {
		return
	}
	t.forwards++
	if t.forwards == 1 {
		t.firstForward = at
	}
	t.forward = at
	t.wire = nil
}

func stageTiming(c *gin.Context) *StageTiming {
	if c == nil {
		return nil
	}
	value, _ := c.Get(timingKey)
	t, _ := value.(*StageTiming)
	return t
}

func (t *StageTiming) trace(req *http.Request) *http.Request {
	if t == nil {
		return req
	}
	t.sends++
	t.event, t.visible, t.text, t.flush = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	w := &stageWire{start: time.Now()}
	t.wire = w
	trace := &httptrace.ClientTrace{
		GetConn: func(_ string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.acquire = time.Now()
			w.got, w.written, w.first = time.Time{}, time.Time{}, time.Time{}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.connections++
			w.got, w.reused = time.Now(), info.Reused
			w.written, w.first = time.Time{}, time.Time{}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				return
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			w.written = time.Now()
		},
		GotFirstResponseByte: func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.first.IsZero() {
				w.first = time.Now()
			}
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (t *StageTiming) observe(data, kind string) {
	if t == nil || t.wire == nil || !t.text.IsZero() {
		return
	}
	if t.event.IsZero() && openAIStreamDataStartsFirstEvent(data, kind) {
		t.event = time.Now()
	}
	if t.visible.IsZero() && openAIStreamDataStartsVisibleOutput(data, kind) {
		t.visible = time.Now()
	}
	if kind == "response.output_text.delta" && gjson.Valid(data) {
		if d := gjson.Get(data, "delta"); d.Type == gjson.String && d.Str != "" {
			t.text = time.Now()
		}
	}
}

func (t *StageTiming) flushed() {
	if t != nil && !t.text.IsZero() && t.flush.IsZero() {
		t.flush = time.Now()
	}
}

type StageSample struct {
	MS          map[string]int64 `json:"ms"`
	Bytes       int              `json:"bytes"`
	Forwards    int              `json:"forwards"`
	Sends       int              `json:"sends"`
	Connections int              `json:"connections"`
	Reused      *bool            `json:"reused"`
}

// StageObservation is immutable by the time it crosses the async usage boundary.
type StageObservation struct {
	ops    *OpsService
	sample StageSample
}

func (t *StageTiming) Snapshot() *StageObservation {
	if t == nil || t.wire == nil || t.event.IsZero() {
		return nil
	}
	w := t.wire
	w.mu.Lock()
	defer w.mu.Unlock()
	sample := StageSample{MS: make(map[string]int64, 13), Bytes: t.bytes, Forwards: t.forwards, Sends: t.sends, Connections: w.connections}
	if !w.got.IsZero() {
		reused := w.reused
		sample.Reused = &reused
	}
	add := func(key string, a, b time.Time) {
		if !a.IsZero() && !b.IsZero() && !b.Before(a) {
			sample.MS[key] = b.Sub(a).Milliseconds()
		}
	}
	add("read", t.start, t.read)
	add("prepare", t.read, t.route)
	add("schedule", t.route, t.firstForward)
	if t.forwards > 1 {
		add("retry", t.firstForward, t.forward)
	}
	add("forward", t.forward, w.start)
	add("transport", w.start, w.acquire)
	add("acquire", w.acquire, w.got)
	add("write", w.got, w.written)
	add("wait", w.written, w.first)
	add("decode", w.first, t.event)
	add("generate", t.event, t.text)
	add("flush", t.text, t.flush)
	add("to_event", t.start, t.event)
	add("to_visible", t.start, t.visible)
	add("to_text", t.start, t.text)
	add("to_flush", t.start, t.flush)
	return &StageObservation{ops: t.ops, sample: sample}
}

type StageRecord struct {
	RequestID string      `json:"request_id"`
	KeyID     int64       `json:"api_key_id"`
	Created   time.Time   `json:"created_at"`
	Sample    StageSample `json:"sample"`
}

type StageFilter struct {
	Start, End      time.Time
	Group, Account  int64
	Model, Platform string
}
type StagePercentile struct {
	Stage string `json:"stage"`
	Count int64  `json:"count"`
	P50   int64  `json:"p50"`
	P90   int64  `json:"p90"`
	P99   int64  `json:"p99"`
}

type stageRepository interface {
	SaveStages(context.Context, []StageRecord) error
	PurgeStages(context.Context) error
	FindStage(context.Context, string, int64) (*StageSample, error)
	StageSummary(context.Context, StageFilter) ([]StagePercentile, error)
}

func (s *OpsService) FindStage(ctx context.Context, request string, key int64) (*StageSample, error) {
	repo, ok := s.opsRepo.(stageRepository)
	if !ok {
		return nil, errors.New("timing repository unavailable")
	}
	return repo.FindStage(ctx, request, key)
}

func (s *OpsService) StageSummary(ctx context.Context, f StageFilter) ([]StagePercentile, error) {
	repo, ok := s.opsRepo.(stageRepository)
	if !ok {
		return nil, errors.New("timing repository unavailable")
	}
	return repo.StageSummary(ctx, f)
}

type stageQueue struct {
	rows    chan StageRecord
	dropped atomic.Uint64
}

func (o *StageObservation) enqueue(id string, key int64, created time.Time) {
	if o == nil || o.ops == nil || id == "" || len(id) > 512 {
		return
	}
	id = strings.Clone(strings.TrimSpace(id))
	q := &o.ops.stages
	select {
	case q.rows <- StageRecord{RequestID: id, KeyID: key, Created: created, Sample: o.sample}:
	default:
		q.dropped.Add(1)
	}
}

// Independent of the optional general cleanup schedule and the capture switch.
func (q *stageQueue) run(ctx context.Context, repo stageRepository) {
	purge := time.NewTicker(5 * time.Minute)
	defer purge.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	clean := func() {
		deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := repo.PurgeStages(deadline); err != nil && ctx.Err() == nil {
			log.Print("ops.stage_timing: cleanup failed")
		}
	}
	batch := make([]StageRecord, 0, 128)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := repo.SaveStages(deadline, batch); err != nil {
			q.dropped.Add(uint64(len(batch)))
		}
		clear(batch)
		batch = batch[:0]
	}
	clean()
	for {
		select {
		case <-ctx.Done():
			for n := len(q.rows); n > 0; n-- {
				batch = append(batch, <-q.rows)
				if len(batch) == cap(batch) {
					flush()
				}
			}
			flush()
			return
		case <-purge.C:
			clean()
		case <-tick.C:
			flush()
			if n := q.dropped.Swap(0); n > 0 {
				log.Printf("ops.stage_timing: dropped %d observations", n)
			}
		case row := <-q.rows:
			batch = append(batch, row)
			if len(batch) == cap(batch) {
				flush()
			}
		}
	}
}
