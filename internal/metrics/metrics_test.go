package metrics

import (
	"sync"
	"testing"
	"time"

	"github.com/duv0-x/scriba/internal/state"
)

type searchCall struct {
	kb    string
	q     state.Search
	burst time.Duration
}

type useCall struct {
	kb, source, tool, path string
	ts                     time.Time
	useful                 time.Duration
}

type fakeStore struct {
	mu       sync.Mutex
	searches []searchCall
	uses     []useCall
	purges   []time.Time
}

func (f *fakeStore) LogSearch(kb string, q state.Search, burst time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, searchCall{kb: kb, q: q, burst: burst})
	return nil
}

func (f *fakeStore) LogUse(kb, source, tool, path string, ts time.Time, useful time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uses = append(f.uses, useCall{kb: kb, source: source, tool: tool, path: path, ts: ts, useful: useful})
	return nil
}

func (f *fakeStore) PurgeMetrics(before time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.purges = append(f.purges, before)
	return nil
}

var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func fixedNow() func() time.Time { return func() time.Time { return t0 } }

func TestEncolaEnOrdenConTS(t *testing.T) {
	f := &fakeStore{}
	r := newRecorder(f, fixedNow())
	r.Search("kb", state.Search{Source: "web", Query: "a"}, true)
	r.Search("kb", state.Search{Source: "mcp:x", Query: "b", TS: t0.Add(time.Second)}, false)
	r.Use("kb", "web", "web_open", "nota.md")
	r.Close()

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.searches) != 2 || len(f.uses) != 1 {
		t.Fatalf("llamadas: %+v %+v", f.searches, f.uses)
	}
	// Primera: TS vacío → now; burst = true → Burst.
	if c := f.searches[0]; c.kb != "kb" || !c.q.TS.Equal(t0) || c.burst != Burst {
		t.Fatalf("search[0]: %+v", c)
	}
	// Segunda: TS propio se conserva; burst = false → 0.
	if c := f.searches[1]; !c.q.TS.Equal(t0.Add(time.Second)) || c.burst != 0 {
		t.Fatalf("search[1]: %+v", c)
	}
	// Use: TS = ahora, ventana Useful.
	if c := f.uses[0]; c.source != "web" || c.tool != "web_open" || c.path != "nota.md" || !c.ts.Equal(t0) || c.useful != Useful {
		t.Fatalf("use: %+v", c)
	}
}

func TestNilRecorder(t *testing.T) {
	var r *Recorder
	r.Search("kb", state.Search{}, true) // no panic
	r.Use("kb", "web", "kb_read", "x")   // no panic
	r.Close()                            // no panic
}

func TestTrasCloseEsNoOp(t *testing.T) {
	f := &fakeStore{}
	r := newRecorder(f, fixedNow())
	r.Close()
	r.Close() // idempotente
	r.Use("kb", "web", "kb_read", "x")
	r.Search("kb", state.Search{}, false)

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.uses) != 0 || len(f.searches) != 0 {
		t.Fatalf("tras Close escribió: %+v %+v", f.searches, f.uses)
	}
}

func TestPurgaAlArrancar(t *testing.T) {
	f := &fakeStore{}
	r := newRecorder(f, fixedNow())
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		n := len(f.purges)
		f.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("New no llamó PurgeMetrics al arrancar")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.purges[0].Equal(t0.Add(-Keep)) {
		t.Fatalf("purga con before = %v, se esperaba %v", f.purges[0], t0.Add(-Keep))
	}
}
