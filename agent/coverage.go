package agent

import (
	"bytes"
	"fmt"
	"runtime/coverage"
)

// CoverageData represents the coverage data collected from the service.
// It supports both Go 1.20+ binary coverage format (Meta + Counters)
// and legacy text format (Profile).
type CoverageData struct {
	// Meta holds the binary coverage metadata emitted by runtime/coverage.WriteMeta.
	Meta []byte `json:"meta,omitempty"`
	// Counters holds the binary coverage counters emitted by runtime/coverage.WriteCounters.
	Counters []byte `json:"counters,omitempty"`
	// Profile holds optional text-format coverage profile data for backward compatibility.
	Profile string `json:"Profile,omitempty"`
}

// GetCoverageData retrieves the current coverage data from the running process
// using the standard library runtime/coverage package.
func GetCoverageData() (*CoverageData, error) {
	var metaBuf bytes.Buffer
	if err := coverage.WriteMeta(&metaBuf); err != nil {
		return nil, fmt.Errorf("failed to write coverage meta (was the binary built with -cover?): %w", err)
	}

	var counterBuf bytes.Buffer
	if err := coverage.WriteCounters(&counterBuf); err != nil {
		return nil, fmt.Errorf("failed to write coverage counters: %w", err)
	}

	return &CoverageData{
		Meta:     metaBuf.Bytes(),
		Counters: counterBuf.Bytes(),
	}, nil
}

// ClearCoverageData resets the in-memory coverage counters.
func ClearCoverageData() error {
	return coverage.ClearCounters()
}
