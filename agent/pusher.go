package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"runtime/coverage"
	"sync"
	"time"
)

// Pusher handles real-time coverage data pushing to the central server
// using standard Go runtime/coverage APIs (no custom Go runtime required).
type Pusher struct {
	config     *Config
	serverURL  string
	httpClient *http.Client

	// collectFn can be overridden in tests.
	collectFn func() (*CoverageData, error)

	mu       sync.Mutex
	started  bool
	stopCh   chan struct{}
	doneCh   chan struct{}
	lastHash uint64
	hasSent  bool
	meta     []byte
}

// NewPusher creates a new coverage data pusher.
func NewPusher(cfg *Config, serverURL string) *Pusher {
	return &Pusher{
		config:     cfg,
		serverURL:  serverURL,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		collectFn:  GetCoverageData,
	}
}

// Start initializes the pusher and starts the background polling goroutine.
func (p *Pusher) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.config.PushEnabled {
		log.Println("[gococo] pusher is disabled")
		return nil
	}

	if p.serverURL == "" {
		return fmt.Errorf("push server URL is required when push mode is enabled")
	}

	if p.started {
		return nil
	}

	interval := p.config.PushInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}

	p.stopCh = make(chan struct{})
	p.doneCh = make(chan struct{})
	p.started = true

	log.Printf("[gococo] pusher enabled (standard runtime/coverage), server: %s, interval: %v\n",
		p.serverURL, interval)

	go p.pollLoop(interval)

	return nil
}

// pollLoop periodically checks whether coverage counters have changed and pushes updates.
func (p *Pusher) pollLoop(interval time.Duration) {
	defer close(p.doneCh)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			p.checkAndPush()
		}
	}
}

func (p *Pusher) checkAndPush() {
	var data *CoverageData
	var err error

	if p.collectFn != nil {
		data, err = p.collectFn()
	} else {
		data, err = p.collectStandard()
	}
	if err != nil {
		// Binary might not be built with -cover; avoid spamming logs on every tick.
		return
	}

	hash := hashCoverageData(data)
	if p.hasSent && hash == p.lastHash {
		return
	}

	if err := p.pushToServer(data); err != nil {
		log.Printf("[gococo] failed to push coverage data: %v\n", err)
		return
	}

	p.lastHash = hash
	p.hasSent = true
}

func (p *Pusher) collectStandard() (*CoverageData, error) {
	if len(p.meta) == 0 {
		var metaBuf bytes.Buffer
		if err := coverage.WriteMeta(&metaBuf); err != nil {
			return nil, err
		}
		p.meta = metaBuf.Bytes()
	}

	var counterBuf bytes.Buffer
	if err := coverage.WriteCounters(&counterBuf); err != nil {
		return nil, err
	}

	return &CoverageData{
		Meta:     p.meta,
		Counters: counterBuf.Bytes(),
	}, nil
}

func hashCoverageData(d *CoverageData) uint64 {
	h := fnv.New64a()
	if len(d.Counters) > 0 {
		_, _ = h.Write(d.Counters)
	}
	if d.Profile != "" {
		_, _ = h.Write([]byte(d.Profile))
	}
	return h.Sum64()
}

// pushToServer sends coverage data to the central server.
func (p *Pusher) pushToServer(data *CoverageData) error {
	serviceName := p.config.ServiceName
	if serviceName == "" {
		serviceName = fmt.Sprintf("service-%d", p.config.Port)
	}

	payload := map[string]interface{}{
		"service_name": serviceName,
		"timestamp":    time.Now().Format(time.RFC3339),
		"meta":         data.Meta,
		"counters":     data.Counters,
		"profile":      data.Profile,
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	url := fmt.Sprintf("%s/api/coverage/push", p.serverURL)
	resp, err := p.httpClient.Post(url, "application/json", bytes.NewReader(jsonData))
	if err != nil {
		return fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("server returned %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

// Stop stops the pusher goroutine cleanly.
func (p *Pusher) Stop() error {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	close(p.stopCh)
	p.started = false
	doneCh := p.doneCh
	p.mu.Unlock()

	<-doneCh
	return nil
}
