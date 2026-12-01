// Package metrics registra el uso de las KBs (ADR-018) fuera del camino de la petición.
package metrics

import (
	"log/slog"
	"sync"
	"time"

	"github.com/duv0-x/scriba/internal/state"
)

const (
	Burst  = 5 * time.Second     // búsquedas web más juntas que esto son una ráfaga
	Useful = 10 * time.Minute    // ventana para contar una búsqueda como útil
	Keep   = 90 * 24 * time.Hour // retención del detalle
)

// Store es lo que el Recorder usa de state.Store.
type Store interface {
	LogSearch(kb string, q state.Search, burst time.Duration) error
	LogUse(kb, source, tool, path string, ts time.Time, useful time.Duration) error
	PurgeMetrics(before time.Time) error
}

// Recorder encola métricas y las escribe en una goroutine.
type Recorder struct {
	st     Store
	now    func() time.Time
	ch     chan func(Store) error
	done   chan struct{}
	mu     sync.Mutex
	closed bool
}

// New arranca la goroutine que escribe; purga al arrancar y cada 24 h (before = now - Keep).
func New(st Store) *Recorder { return newRecorder(st, time.Now) }

func newRecorder(st Store, now func() time.Time) *Recorder {
	r := &Recorder{st: st, now: now, ch: make(chan func(Store) error, 256), done: make(chan struct{})}
	go r.loop()
	return r
}

func (r *Recorder) loop() {
	defer close(r.done)
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	r.purge()
	for {
		select {
		case fn, ok := <-r.ch:
			if !ok {
				return
			}
			r.write(fn)
		case <-t.C:
			r.purge()
		}
	}
}

func (r *Recorder) purge() {
	if err := r.st.PurgeMetrics(r.now().Add(-Keep)); err != nil {
		slog.Warn("métricas: error al purgar", "err", err)
	}
}

func (r *Recorder) write(fn func(Store) error) {
	if err := fn(r.st); err != nil {
		slog.Warn("métricas: error al escribir", "err", err)
	}
}

// enqueue encola sin bloquear; con la cola llena o tras Close descarta la métrica.
func (r *Recorder) enqueue(fn func(Store) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	select {
	case r.ch <- fn:
	default:
		slog.Warn("métricas: cola llena, se descarta")
	}
}

// Search encola una búsqueda; burst = true aplica la ventana Burst (solo web). TS vacío = ahora.
func (r *Recorder) Search(kb string, q state.Search, burst bool) {
	if r == nil {
		return
	}
	if q.TS.IsZero() {
		q.TS = r.now()
	}
	var b time.Duration
	if burst {
		b = Burst
	}
	r.enqueue(func(st Store) error { return st.LogSearch(kb, q, b) })
}

// Use encola un uso (tool MCP o "web_open") con TS = ahora.
func (r *Recorder) Use(kb, source, tool, path string) {
	if r == nil {
		return
	}
	ts := r.now()
	r.enqueue(func(st Store) error { return st.LogUse(kb, source, tool, path, ts, Useful) })
}

// Close deja de aceptar, escribe lo encolado y espera a la goroutine. Idempotente.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.mu.Unlock()
	close(r.ch)
	<-r.done
}
