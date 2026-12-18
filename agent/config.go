package agent

import (
	"os"
	"strconv"
	"time"
)

// Config holds the configuration for the gococo agent
type Config struct {
	// Enabled indicates whether gococo agent is enabled
	Enabled bool
	// Port is the HTTP server port
	Port int
	// Endpoint is the HTTP endpoint path for coverage data
	Endpoint string
	// Host is the HTTP server host
	Host string

	// PushEnabled indicates whether push mode is enabled
	PushEnabled bool
	// PushServer is the URL of the central server for push mode
	PushServer string
	// PushInterval is the interval for checking coverage changes
	PushInterval time.Duration
	// ServiceName is the name of this service (required for push mode)
	ServiceName string
}

// LoadConfig loads configuration from environment variables
func LoadConfig() *Config {
	cfg := &Config{
		Enabled:      true,
		Port:         6060,
		Endpoint:     "/gococo",
		Host:         "0.0.0.0",
		PushEnabled:  false,
		PushInterval: 100 * time.Millisecond,
	}

	// GOCOCO_ENABLED
	if enabled := os.Getenv("GOCOCO_ENABLED"); enabled != "" {
		cfg.Enabled = enabled == "true" || enabled == "1"
	}

	// GOCOCO_PORT
	if port := os.Getenv("GOCOCO_PORT"); port != "" {
		if p, err := strconv.Atoi(port); err == nil {
			cfg.Port = p
		}
	}

	// GOCOCO_ENDPOINT
	if endpoint := os.Getenv("GOCOCO_ENDPOINT"); endpoint != "" {
		cfg.Endpoint = endpoint
	}

	// GOCOCO_HOST
	if host := os.Getenv("GOCOCO_HOST"); host != "" {
		cfg.Host = host
	}

	// GOCOCO_PUSH_ENABLED
	if pushEnabled := os.Getenv("GOCOCO_PUSH_ENABLED"); pushEnabled != "" {
		cfg.PushEnabled = pushEnabled == "true" || pushEnabled == "1"
	}

	// GOCOCO_PUSH_SERVER
	if pushServer := os.Getenv("GOCOCO_PUSH_SERVER"); pushServer != "" {
		cfg.PushServer = pushServer
	}

	// GOCOCO_PUSH_INTERVAL
	if pushInterval := os.Getenv("GOCOCO_PUSH_INTERVAL"); pushInterval != "" {
		if d, err := time.ParseDuration(pushInterval); err == nil {
			cfg.PushInterval = d
		}
	}

	// GOCOCO_SERVICE_NAME
	if serviceName := os.Getenv("GOCOCO_SERVICE_NAME"); serviceName != "" {
		cfg.ServiceName = serviceName
	}

	return cfg
}
