package web

import (
	"net/http"
	"time"

	"github.com/duv0-x/scriba/internal/metrics"
	"github.com/duv0-x/scriba/internal/state"
)

// Recorder registra el uso de la KB (ADR-018); *metrics.Recorder la cumple.
type Recorder interface {
	Search(kb string, q state.Search, burst bool)
	Use(kb, source, tool, path string)
}

// metricas exporta las métricas de uso de la KB en JSON (ADR-018).
func (s *kbServer) metricas(w http.ResponseWriter, r *http.Request) {
	if s.State == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "sin estado"})
		return
	}
	now := time.Now()
	usage, err := s.State.Usage(s.Slug, day(now))
	if err != nil {
		serverError(w, err)
		return
	}
	searches, err := s.State.Searches(s.Slug, now.Add(-metrics.Keep), 5000)
	if err != nil {
		serverError(w, err)
		return
	}
	daily, err := s.State.MetricsDaily(s.Slug)
	if err != nil {
		serverError(w, err)
		return
	}
	if searches == nil {
		searches = []state.Search{}
	}
	if daily == nil {
		daily = []state.Daily{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kb": s.Slug, "generated": now, "usage": usage,
		"searches": searches, "daily": daily,
	})
}
