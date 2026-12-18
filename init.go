package gococo

import (
	"log"

	"github.com/gococo/gococo/agent"
)

// init is automatically called when the package is imported
func init() {
	cfg := agent.LoadConfig()

	if !cfg.Enabled {
		return
	}

	// Start the pull-mode server (always enabled for backward compatibility)
	server := agent.NewServer(cfg)
	if err := server.Start(); err != nil {
		log.Printf("[gococo] failed to start agent: %v\n", err)
	}

	// Start the push-mode pusher if enabled
	if cfg.PushEnabled {
		pusher := agent.NewPusher(cfg, cfg.PushServer)
		if err := pusher.Start(); err != nil {
			log.Printf("[gococo] failed to start pusher: %v\n", err)
		}
	}
}
