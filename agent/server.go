package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gococo/gococo/flow"
)

// Server represents the HTTP server for exposing coverage and execution flow data.
type Server struct {
	config *Config
	mux    *http.ServeMux
}

// NewServer creates a new gococo agent server.
func NewServer(cfg *Config) *Server {
	s := &Server{
		config: cfg,
		mux:    http.NewServeMux(),
	}
	s.registerHandlers()
	return s
}

// Handler returns the underlying HTTP handler (useful for testing).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Start starts the HTTP server.
func (s *Server) Start() error {
	if !s.config.Enabled {
		log.Println("[gococo] agent is disabled")
		return nil
	}

	addr := fmt.Sprintf("%s:%d", s.config.Host, s.config.Port)
	log.Printf("[gococo] starting agent server on %s, endpoint: %s\n", addr, s.config.Endpoint)

	go func() {
		if err := http.ListenAndServe(addr, s.mux); err != nil {
			log.Printf("[gococo] server error: %v\n", err)
		}
	}()

	return nil
}

// registerHandlers registers HTTP handlers.
func (s *Server) registerHandlers() {
	// Coverage endpoints
	s.mux.HandleFunc(s.config.Endpoint, s.handleCoverage)
	s.mux.HandleFunc(s.config.Endpoint+"/clear", s.handleClear)
	s.mux.HandleFunc(s.config.Endpoint+"/health", s.handleHealth)

	// Native C/C++/Rust coverage endpoints (Phase 7)
	s.mux.HandleFunc(s.config.Endpoint+"/native", s.handleNativeCoverage)
	s.mux.HandleFunc(s.config.Endpoint+"/native/clear", s.handleNativeClear)

	// Execution flow endpoints (Phase 3 & Phase 4)
	s.mux.HandleFunc(s.config.Endpoint+"/flow", s.handleFlowSnapshot)
	s.mux.HandleFunc(s.config.Endpoint+"/flow/summary", s.handleFlowSummary)
	s.mux.HandleFunc(s.config.Endpoint+"/flow/stream", s.handleFlowStream)
	s.mux.HandleFunc(s.config.Endpoint+"/flow/toggle", s.handleFlowToggle)
	s.mux.HandleFunc(s.config.Endpoint+"/flow/clear", s.handleFlowClear)
}

func (s *Server) handleCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	data, err := GetCoverageData()
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to get coverage data: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := ClearCoverageData(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to clear coverage data: %v", err), http.StatusInternalServerError)
		return
	}

	nativeResetCount, nativeBackends := ResetNativeCoverage()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":          "success",
		"message":         "Coverage data cleared",
		"native_reset":    nativeResetCount,
		"native_backends": nativeBackends,
	})
}

func (s *Server) handleNativeCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	scanDir := r.URL.Query().Get("dir")
	data, err := DumpNativeCoverage(scanDir)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to dump native coverage: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (s *Server) handleNativeClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	count, backends := ResetNativeCoverage()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "success",
		"reset":    count,
		"backends": backends,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	status := map[string]interface{}{
		"status":       "ok",
		"flow_enabled": flow.IsEnabled(),
	}
	json.NewEncoder(w).Encode(status)
}

func (s *Server) handleFlowSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	testID := r.URL.Query().Get("test_id")
	snap := flow.GetSnapshot(testID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snap)
}

func (s *Server) handleFlowSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	testID := r.URL.Query().Get("test_id")
	format := r.URL.Query().Get("format")
	summary := flow.BuildSummary(flow.GetSnapshot(testID))

	switch format {
	case "mermaid":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(summary.Mermaid))
	case "text":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(summary.CompactText))
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(summary)
	}
}

// handleFlowStream streams real-time execution flow events over Server-Sent Events (SSE)
// using periodic + size-triggered batching to minimize CPU and syscall overhead on the
// instrumented service.
//
// Query parameters:
//   - test_id:    optional X-Test-ID / TraceID filter
//   - mode:       "batch" emits JSON arrays as `event: batch\ndata: [...]\n\n` (recommended for high throughput);
//                 default ("single") emits individual `event: <type>\ndata: {...}\n\n` frames flushed in batches.
//   - batch_size: max events accumulated before flushing (default 512, max 4096)
//   - flush_ms:   max interval in milliseconds before flushing a partial batch (default 100ms, min 10ms)
//   - buf_size:   subscriber channel capacity (default 65536)
func (s *Server) handleFlowStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	q := r.URL.Query()
	testID := q.Get("test_id")
	batchMode := q.Get("mode") == "batch"

	batchSize := 512
	if v := q.Get("batch_size"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 4096 {
				n = 4096
			}
			batchSize = n
		}
	}

	flushInterval := 100 * time.Millisecond
	if v := q.Get("flush_ms"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms >= 10 {
			if ms > 5000 {
				ms = 5000
			}
			flushInterval = time.Duration(ms) * time.Millisecond
		}
	}

	bufSize := 65536
	if v := q.Get("buf_size"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 256 && n <= 262144 {
			bufSize = n
		}
	}

	ch, unsub := flow.Subscribe(bufSize)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	bw := bufio.NewWriterSize(w, 256*1024)
	// Emit an initial comment so clients know the SSE stream is open.
	_, _ = fmt.Fprintf(bw, ": connected mode=%s batch_size=%d flush_ms=%d\n\n",
		map[bool]string{true: "batch", false: "single"}[batchMode], batchSize, flushInterval.Milliseconds())
	_ = bw.Flush()
	flusher.Flush()

	batch := make([]flow.Event, 0, batchSize)
	flushBatch := func() bool {
		if len(batch) == 0 {
			return true
		}
		if batchMode {
			data, err := json.Marshal(batch)
			if err == nil {
				if _, err := fmt.Fprintf(bw, "event: batch\ndata: %s\n\n", data); err != nil {
					return false
				}
			}
		} else {
			for _, ev := range batch {
				data, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				if _, err := fmt.Fprintf(bw, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
					return false
				}
			}
		}
		if err := bw.Flush(); err != nil {
			return false
		}
		flusher.Flush()
		batch = batch[:0]
		return true
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-ch:
			if !open {
				flushBatch()
				return
			}
			if testID != "" && ev.TestID != testID {
				continue
			}
			batch = append(batch, ev)
			if len(batch) >= batchSize {
				if !flushBatch() {
					return
				}
			}
		case <-ticker.C:
			if !flushBatch() {
				return
			}
		}
	}
}

func (s *Server) handleFlowToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request: %v", err), http.StatusBadRequest)
		return
	}
	flow.SetEnabled(req.Enabled)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":       "success",
		"flow_enabled": flow.IsEnabled(),
	})
}

func (s *Server) handleFlowClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flow.Clear()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "success",
		"message": "Flow data cleared",
	})
}
