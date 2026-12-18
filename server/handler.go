package server

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// HTTPServer wraps the CentralServer with HTTP handlers
type HTTPServer struct {
	central *CentralServer
	mux     *http.ServeMux
}

// NewHTTPServer creates a new HTTP server for the central service
func NewHTTPServer() *HTTPServer {
	s := &HTTPServer{
		central: NewCentralServer(),
		mux:     http.NewServeMux(),
	}
	s.registerHandlers()
	return s
}

// Handler returns the underlying HTTP handler (useful for testing).
func (s *HTTPServer) Handler() http.Handler {
	return s.mux
}

// Start starts the HTTP server
func (s *HTTPServer) Start(addr string) error {
	fmt.Printf("[gococo-server] starting central server on %s\n", addr)
	return http.ListenAndServe(addr, s.mux)
}

// registerHandlers registers HTTP handlers
func (s *HTTPServer) registerHandlers() {
	// Service management
	s.mux.HandleFunc("/api/services", s.handleServices)
	s.mux.HandleFunc("/api/services/register", s.handleRegister)
	s.mux.HandleFunc("/api/services/unregister", s.handleUnregister)

	// Coverage collection
	s.mux.HandleFunc("/api/coverage/collect", s.handleCollectCoverage)
	s.mux.HandleFunc("/api/coverage/clear", s.handleClearCoverage)
	s.mux.HandleFunc("/api/coverage/merge", s.handleMergeCoverage)

	// Push mode endpoint
	s.mux.HandleFunc("/api/coverage/push", s.handlePushCoverage)

	// Dynamic execution flow endpoints (Phase 4)
	s.mux.HandleFunc("/api/flow/collect", s.handleCollectFlow)
	s.mux.HandleFunc("/api/flow/summary", s.handleFlowSummary)
	s.mux.HandleFunc("/api/flow/clear", s.handleClearFlow)

	// Health check
	s.mux.HandleFunc("/health", s.handleHealth)
}

// handleServices lists all registered services
func (s *HTTPServer) handleServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	services := s.central.GetServices()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(services)
}

// handleRegister registers a new service
func (s *HTTPServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request: %v", err), http.StatusBadRequest)
		return
	}

	if req.Name == "" || req.URL == "" {
		http.Error(w, "Name and URL are required", http.StatusBadRequest)
		return
	}

	s.central.RegisterService(req.Name, req.URL)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "message": "Service registered"})
}

// handleUnregister unregisters a service
func (s *HTTPServer) handleUnregister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Name string `json:"name"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request: %v", err), http.StatusBadRequest)
		return
	}

	if req.Name == "" {
		http.Error(w, "Name is required", http.StatusBadRequest)
		return
	}

	s.central.UnregisterService(req.Name)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "message": "Service unregistered"})
}

// handleCollectCoverage collects coverage from all services
func (s *HTTPServer) handleCollectCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	coverage, err := s.central.CollectAllCoverage()
	if err != nil {
		// Return partial results with error information
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPartialContent)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":   "partial",
			"error":    err.Error(),
			"coverage": coverage,
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "success",
		"coverage": coverage,
	})
}

// handleClearCoverage clears coverage on all services
func (s *HTTPServer) handleClearCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := s.central.ClearAllCoverage(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to clear coverage: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success", "message": "Coverage cleared on all services"})
}

// handleMergeCoverage merges coverage from all services and returns a combined profile
func (s *HTTPServer) handleMergeCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	coverage, err := s.central.CollectAllCoverage()
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to collect coverage: %v", err), http.StatusInternalServerError)
		return
	}

	// Merge all coverage profiles
	merged, err := MergeCoverageProfiles(coverage)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to merge coverage: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte(merged))
}

// handleHealth handles health check requests
func (s *HTTPServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// handlePushCoverage handles real-time coverage data push from services
func (s *HTTPServer) handlePushCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ServiceName string `json:"service_name"`
		Timestamp   string `json:"timestamp"`
		Meta        []byte `json:"meta,omitempty"`
		Counters    []byte `json:"counters,omitempty"`
		Profile     string `json:"profile,omitempty"`
		Data        []byte `json:"data,omitempty"` // legacy field
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("Invalid request: %v", err), http.StatusBadRequest)
		return
	}

	if req.ServiceName == "" {
		http.Error(w, "service_name is required", http.StatusBadRequest)
		return
	}

	cov := &CoverageResponse{
		Meta:     req.Meta,
		Counters: req.Counters,
		Profile:  req.Profile,
	}
	s.central.RecordPushedCoverage(req.ServiceName, cov)

	fmt.Printf("[gococo-server] received coverage push from %s at %s (meta=%dB counters=%dB profile=%dB)\n",
		req.ServiceName, req.Timestamp, len(req.Meta), len(req.Counters), len(req.Profile))

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "success",
		"message": fmt.Sprintf("Received coverage data from %s", req.ServiceName),
	})
}

// GetCentralServer returns the underlying CentralServer
func (s *HTTPServer) GetCentralServer() *CentralServer {
	return s.central
}

func (s *HTTPServer) handleCollectFlow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	testID := r.URL.Query().Get("test_id")
	snaps, err := s.central.CollectFlow(testID)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPartialContent)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "partial",
			"error":  err.Error(),
			"flow":   snaps,
		})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "success",
		"flow":   snaps,
	})
}

func (s *HTTPServer) handleFlowSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	testID := r.URL.Query().Get("test_id")
	snaps, err := s.central.CollectFlow(testID)
	if err != nil && len(snaps) == 0 {
		http.Error(w, fmt.Sprintf("Failed to collect flow: %v", err), http.StatusInternalServerError)
		return
	}
	agg := AggregateFlowSummaries(testID, snaps)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(agg)
}

func (s *HTTPServer) handleClearFlow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := s.central.ClearAllFlow(); err != nil {
		http.Error(w, fmt.Sprintf("Failed to clear flow: %v", err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "success",
		"message": "Flow cleared on all services",
	})
}
