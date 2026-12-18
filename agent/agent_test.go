package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gococo/gococo/flow"
)

func TestLoadConfigDefaultsAndEnv(t *testing.T) {
	t.Setenv("GOCOCO_ENABLED", "false")
	t.Setenv("GOCOCO_PORT", "7070")
	t.Setenv("GOCOCO_ENDPOINT", "/custom")
	t.Setenv("GOCOCO_HOST", "127.0.0.1")
	t.Setenv("GOCOCO_PUSH_ENABLED", "true")
	t.Setenv("GOCOCO_PUSH_SERVER", "http://127.0.0.1:8080")
	t.Setenv("GOCOCO_PUSH_INTERVAL", "250ms")
	t.Setenv("GOCOCO_SERVICE_NAME", "orders")

	cfg := LoadConfig()
	if cfg.Enabled {
		t.Fatalf("expected Enabled=false")
	}
	if cfg.Port != 7070 {
		t.Fatalf("expected Port=7070, got %d", cfg.Port)
	}
	if cfg.Endpoint != "/custom" {
		t.Fatalf("expected Endpoint=/custom, got %s", cfg.Endpoint)
	}
	if cfg.Host != "127.0.0.1" {
		t.Fatalf("expected Host=127.0.0.1, got %s", cfg.Host)
	}
	if !cfg.PushEnabled || cfg.PushServer != "http://127.0.0.1:8080" {
		t.Fatalf("unexpected push config: %+v", cfg)
	}
	if cfg.PushInterval != 250*time.Millisecond {
		t.Fatalf("expected PushInterval=250ms, got %v", cfg.PushInterval)
	}
	if cfg.ServiceName != "orders" {
		t.Fatalf("expected ServiceName=orders, got %s", cfg.ServiceName)
	}
}

func TestAgentServerHealthAndMethodCheck(t *testing.T) {
	srv := NewServer(&Config{
		Enabled:  true,
		Host:     "127.0.0.1",
		Port:     6060,
		Endpoint: "/gococo",
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/gococo/health")
	if err != nil {
		t.Fatalf("GET /gococo/health failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// POST to /gococo should return 405
	resp2, err := http.Post(ts.URL+"/gococo", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /gococo failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp2.StatusCode)
	}
}

func TestPusherChangeDetectionAndDeduplication(t *testing.T) {
	var pushCount atomic.Int32
	var lastService atomic.Value

	central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/coverage/push" {
			http.NotFound(w, r)
			return
		}
		var payload map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		lastService.Store(payload["service_name"])
		pushCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer central.Close()

	var counterVal atomic.Int32
	counterVal.Store(1)

	cfg := &Config{
		Enabled:      true,
		PushEnabled:  true,
		PushServer:   central.URL,
		PushInterval: 20 * time.Millisecond,
		ServiceName:  "demo-svc",
	}

	pusher := NewPusher(cfg, central.URL)
	pusher.collectFn = func() (*CoverageData, error) {
		v := byte(counterVal.Load())
		return &CoverageData{
			Meta:     []byte{1, 2, 3},
			Counters: []byte{v, v, v},
		}, nil
	}

	if err := pusher.Start(); err != nil {
		t.Fatalf("pusher.Start failed: %v", err)
	}

	// Wait for initial push
	time.Sleep(80 * time.Millisecond)
	if got := pushCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 push when counters unchanged, got %d", got)
	}

	// Mutate counter -> should trigger exactly 1 more push
	counterVal.Store(2)
	time.Sleep(80 * time.Millisecond)
	if got := pushCount.Load(); got != 2 {
		t.Fatalf("expected 2 pushes after counter change, got %d", got)
	}

	if err := pusher.Stop(); err != nil {
		t.Fatalf("pusher.Stop failed: %v", err)
	}
	if lastService.Load() != "demo-svc" {
		t.Fatalf("expected service_name=demo-svc, got %v", lastService.Load())
	}
}

func TestBatchedSSEZeroDrop(t *testing.T) {
	flow.Clear()
	flow.SetEnabled(true)

	srv := NewServer(&Config{
		Enabled:  true,
		Host:     "127.0.0.1",
		Port:     6060,
		Endpoint: "/gococo",
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/gococo/flow/stream?mode=batch&batch_size=50&flush_ms=20", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer resp.Body.Close()

	received := make(chan int, 1)
	go func() {
		total := 0
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				var batch []flow.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &batch); err == nil {
					total += len(batch)
					if total >= 1000 {
						received <- total
						return
					}
				}
			}
		}
		received <- total
	}()

	time.Sleep(40 * time.Millisecond)

	// Emit 500 Enter + 500 Exit = 1000 events rapidly
	id := flow.HashFuncID("bench", "", "Work", 10)
	for i := 0; i < 500; i++ {
		ts0 := flow.Enter(id)
		flow.Exit(id, ts0)
	}

	select {
	case got := <-received:
		if got < 1000 {
			t.Fatalf("expected 1000 events via batched SSE, got %d", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for 1000 batched SSE events")
	}

	snap := flow.GetSnapshot("")
	if snap.StreamDroppedEvents != 0 {
		t.Fatalf("expected 0 stream dropped events, got %d", snap.StreamDroppedEvents)
	}
}
