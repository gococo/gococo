package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"sync"

	"github.com/gococo/gococo/flow"
)

// AggregatedFlowSummary combines dynamic execution flows across all registered microservices
// into an AI-Agent / E2E-ready diagnostic summary plus TestCaseID -> Functions impact map.
type AggregatedFlowSummary struct {
	TestID     string                       `json:"test_id,omitempty"`
	Services   map[string]*flow.Summary     `json:"services"`
	FirstError *ServiceErrorOrigin          `json:"first_error,omitempty"`
	Edges      []flow.Edge                  `json:"edges"`
	Mermaid    string                       `json:"mermaid"`
	TestImpact map[string][]string          `json:"test_impact"` // test_id -> sorted list of "service:func"
}

// ServiceErrorOrigin identifies the earliest error returned across all services.
type ServiceErrorOrigin struct {
	Service string          `json:"service"`
	Event   flow.ErrorEvent `json:"event"`
}

// CollectFlow collects dynamic execution flow snapshots from all pull-mode services.
func (cs *CentralServer) CollectFlow(testID string) (map[string]*flow.Snapshot, error) {
	cs.mu.RLock()
	pullServices := make([]*Service, 0, len(cs.services))
	for _, svc := range cs.services {
		if svc.URL != "" {
			cp := *svc
			pullServices = append(pullServices, &cp)
		}
	}
	cs.mu.RUnlock()

	results := make(map[string]*flow.Snapshot)
	errs := make(map[string]error)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, svc := range pullServices {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()

			flowURL := s.URL + "/flow"
			if testID != "" {
				flowURL += "?test_id=" + url.QueryEscape(testID)
			}
			resp, err := cs.client.Get(flowURL)
			if err != nil {
				mu.Lock()
				errs[s.Name] = err
				mu.Unlock()
				return
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				mu.Lock()
				errs[s.Name] = fmt.Errorf("status %d: %s", resp.StatusCode, string(body))
				mu.Unlock()
				return
			}

			var snap flow.Snapshot
			if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
				mu.Lock()
				errs[s.Name] = err
				mu.Unlock()
				return
			}

			mu.Lock()
			results[s.Name] = &snap
			mu.Unlock()
		}(svc)
	}

	wg.Wait()
	if len(errs) > 0 {
		return results, fmt.Errorf("failed to collect flow from some services: %v", errs)
	}
	return results, nil
}

// ClearAllFlow clears dynamic execution flow records on all pull-mode services.
func (cs *CentralServer) ClearAllFlow() error {
	cs.mu.RLock()
	pullServices := make([]*Service, 0, len(cs.services))
	for _, svc := range cs.services {
		if svc.URL != "" {
			cp := *svc
			pullServices = append(pullServices, &cp)
		}
	}
	cs.mu.RUnlock()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error

	for _, svc := range pullServices {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodPost, s.URL+"/flow/clear", nil)
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
				return
			}
			resp, err := cs.client.Do(req)
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("service %s: %w", s.Name, err))
				mu.Unlock()
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				mu.Lock()
				errs = append(errs, fmt.Errorf("service %s status %d: %s", s.Name, resp.StatusCode, string(body)))
				mu.Unlock()
			}
		}(svc)
	}

	wg.Wait()
	if len(errs) > 0 {
		return fmt.Errorf("failed to clear flow on some services: %v", errs)
	}
	return nil
}

// AggregateFlowSummaries builds an AggregatedFlowSummary from per-service snapshots.
func AggregateFlowSummaries(testID string, snaps map[string]*flow.Snapshot) *AggregatedFlowSummary {
	agg := &AggregatedFlowSummary{
		TestID:     testID,
		Services:   make(map[string]*flow.Summary, len(snaps)),
		TestImpact: make(map[string][]string),
	}

	impactSets := make(map[string]map[string]struct{})
	names := make([]string, 0, len(snaps))
	for name := range snaps {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, svcName := range names {
		snap := snaps[svcName]
		if snap == nil {
			continue
		}
		summary := flow.BuildSummary(snap)
		agg.Services[svcName] = summary

		// Track earliest error across all services.
		if summary.FirstError != nil {
			if agg.FirstError == nil || summary.FirstError.Timestamp < agg.FirstError.Event.Timestamp {
				agg.FirstError = &ServiceErrorOrigin{
					Service: svcName,
					Event:   *summary.FirstError,
				}
			}
		}

		// Collect cross-service edges and TestID -> Executed Functions impact map.
		for _, e := range snap.Edges {
			cp := e
			if cp.CallerName != "" && cp.CallerName != "<root>" {
				cp.CallerName = svcName + ":" + cp.CallerName
			}
			if cp.CalleeName != "" {
				cp.CalleeName = svcName + ":" + cp.CalleeName
			}
			agg.Edges = append(agg.Edges, cp)

			tid := e.TestID
			if tid == "" {
				tid = "<untagged>"
			}
			if impactSets[tid] == nil {
				impactSets[tid] = make(map[string]struct{})
			}
			if cp.CalleeName != "" {
				impactSets[tid][cp.CalleeName] = struct{}{}
			}
		}
	}

	for tid, set := range impactSets {
		list := make([]string, 0, len(set))
		for fn := range set {
			list = append(list, fn)
		}
		sort.Strings(list)
		agg.TestImpact[tid] = list
	}

	agg.Mermaid = flow.RenderMermaid(agg.Edges)
	return agg
}
