package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// Service represents a microservice registered with the central server.
type Service struct {
	Name     string    `json:"name"`
	URL      string    `json:"url"`
	Mode     string    `json:"mode,omitempty"` // "pull" or "push"
	LastSeen time.Time `json:"last_seen"`
}

// CoverageResponse represents the coverage data response from a service.
// It supports both Go 1.20+ binary format (Meta + Counters) and legacy text format (Profile).
type CoverageResponse struct {
	Meta     []byte `json:"meta,omitempty"`
	Counters []byte `json:"counters,omitempty"`
	Profile  string `json:"Profile,omitempty"`
}

// CentralServer is the central server for collecting coverage data from multiple services.
type CentralServer struct {
	services map[string]*Service
	pushed   map[string]*CoverageResponse
	mu       sync.RWMutex
	client   *http.Client
}

// NewCentralServer creates a new central server.
func NewCentralServer() *CentralServer {
	return &CentralServer{
		services: make(map[string]*Service),
		pushed:   make(map[string]*CoverageResponse),
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// RegisterService registers a pull-mode service with the central server.
func (cs *CentralServer) RegisterService(name, url string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.services[name] = &Service{
		Name:     name,
		URL:      url,
		Mode:     "pull",
		LastSeen: time.Now(),
	}
}

// UnregisterService removes a service (and any pushed snapshot) from the central server.
func (cs *CentralServer) UnregisterService(name string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	delete(cs.services, name)
	delete(cs.pushed, name)
}

// RecordPushedCoverage stores the latest coverage snapshot pushed by a service.
func (cs *CentralServer) RecordPushedCoverage(name string, cov *CoverageResponse) {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	cs.pushed[name] = cov
	if svc, ok := cs.services[name]; ok {
		svc.LastSeen = time.Now()
	} else {
		cs.services[name] = &Service{
			Name:     name,
			Mode:     "push",
			LastSeen: time.Now(),
		}
	}
}

// GetServices returns all registered or push-reporting services.
func (cs *CentralServer) GetServices() []*Service {
	cs.mu.RLock()
	defer cs.mu.RUnlock()

	services := make([]*Service, 0, len(cs.services))
	for _, svc := range cs.services {
		cp := *svc
		services = append(services, &cp)
	}
	return services
}

// CollectCoverage collects coverage data from a specific pull-mode service.
func (cs *CentralServer) CollectCoverage(serviceURL string) (*CoverageResponse, error) {
	resp, err := cs.client.Get(serviceURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch coverage from %s: %w", serviceURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("service returned status %d: %s", resp.StatusCode, string(body))
	}

	var coverage CoverageResponse
	if err := json.NewDecoder(resp.Body).Decode(&coverage); err != nil {
		return nil, fmt.Errorf("failed to decode coverage response: %w", err)
	}

	return &coverage, nil
}

// CollectAllCoverage collects coverage data from all pull-mode services
// and combines them with the latest snapshots from push-mode services.
func (cs *CentralServer) CollectAllCoverage() (map[string]*CoverageResponse, error) {
	cs.mu.RLock()
	pullServices := make([]*Service, 0, len(cs.services))
	for _, svc := range cs.services {
		if svc.URL != "" {
			cp := *svc
			pullServices = append(pullServices, &cp)
		}
	}
	results := make(map[string]*CoverageResponse, len(cs.services))
	for name, cov := range cs.pushed {
		results[name] = cov
	}
	cs.mu.RUnlock()

	errors := make(map[string]error)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, svc := range pullServices {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()

			coverage, err := cs.CollectCoverage(s.URL)
			mu.Lock()
			defer mu.Unlock()

			if err != nil {
				errors[s.Name] = err
			} else {
				results[s.Name] = coverage
			}
		}(svc)
	}

	wg.Wait()

	if len(errors) > 0 {
		return results, fmt.Errorf("failed to collect coverage from some services: %v", errors)
	}

	return results, nil
}

// ClearServiceCoverage clears coverage data on a specific pull-mode service.
func (cs *CentralServer) ClearServiceCoverage(serviceURL string) error {
	clearURL := serviceURL + "/clear"
	req, err := http.NewRequest(http.MethodPost, clearURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create clear request: %w", err)
	}

	resp, err := cs.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to clear coverage on %s: %w", serviceURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("service returned status %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

// ClearAllCoverage clears coverage data on all pull-mode services and resets pushed snapshots.
func (cs *CentralServer) ClearAllCoverage() error {
	cs.mu.Lock()
	pullServices := make([]*Service, 0, len(cs.services))
	for _, svc := range cs.services {
		if svc.URL != "" {
			cp := *svc
			pullServices = append(pullServices, &cp)
		}
	}
	cs.pushed = make(map[string]*CoverageResponse)
	cs.mu.Unlock()

	var wg sync.WaitGroup
	errors := make([]error, 0)
	var mu sync.Mutex

	for _, svc := range pullServices {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()

			if err := cs.ClearServiceCoverage(s.URL); err != nil {
				mu.Lock()
				errors = append(errors, fmt.Errorf("service %s: %w", s.Name, err))
				mu.Unlock()
			}
		}(svc)
	}

	wg.Wait()

	if len(errors) > 0 {
		return fmt.Errorf("failed to clear coverage on some services: %v", errors)
	}

	return nil
}
