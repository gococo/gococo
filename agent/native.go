package agent

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// NativeCoverageData represents C/C++/Rust coverage artifacts dumped online from the
// running process without terminating it.
type NativeCoverageData struct {
	Available   bool              `json:"available"`
	Backends    []string          `json:"backends,omitempty"`     // e.g. ["gcov"], ["llvm"]
	DumpedCount int               `json:"dumped_count"`           // number of unique native runtime dump hooks invoked
	ScanDir     string            `json:"scan_dir,omitempty"`     // directory scanned for .gcda / .profraw files
	Files       map[string][]byte `json:"files,omitempty"`        // relative path -> raw .gcda / .profraw bytes
	Message     string            `json:"message,omitempty"`
}

// DumpNativeCoverage triggers online coverage flush for any GCC gcov or LLVM
// (Clang C/C++ & Rust) coverage runtimes loaded in the current process (including
// shared libraries) and collects the resulting .gcda / .profraw files.
func DumpNativeCoverage(scanDir string) (*NativeCoverageData, error) {
	if scanDir == "" {
		scanDir = os.Getenv("GOCOCO_NATIVE_COV_DIR")
	}
	if scanDir == "" {
		scanDir = os.Getenv("GCOV_PREFIX")
	}

	// Prepare a dedicated temp dir for LLVM profraw dumps if LLVM is present.
	llvmDir, err := os.MkdirTemp("", "gococo-llvm-profraw-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir for llvm profraw: %w", err)
	}
	defer os.RemoveAll(llvmDir)

	llvmPattern := filepath.Join(llvmDir, "native-%p-%m.profraw")
	res := nativeDumpAll(llvmPattern)

	out := &NativeCoverageData{
		Available:   res.available,
		Backends:    res.backends,
		DumpedCount: res.dumpedCount,
		ScanDir:     scanDir,
		Files:       make(map[string][]byte),
	}

	if !res.available || res.dumpedCount == 0 {
		out.Message = "no native coverage runtime (__gcov_dump / __llvm_profile_write_file) detected in process"
		return out, nil
	}

	// 1. Collect any LLVM .profraw files written into our temp dir.
	_ = collectFilesByExt(llvmDir, ".profraw", out.Files)

	// 2. Collect .gcda / .profraw files from scanDir (or cwd if unset).
	effectiveDir := scanDir
	if effectiveDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			effectiveDir = cwd
		}
	}
	out.ScanDir = effectiveDir
	if effectiveDir != "" {
		_ = collectFilesByExt(effectiveDir, ".gcda", out.Files)
		_ = collectFilesByExt(effectiveDir, ".profraw", out.Files)
	}

	return out, nil
}

// ResetNativeCoverage resets in-memory counters for all loaded GCC gcov and LLVM
// coverage runtimes in the current process.
func ResetNativeCoverage() (int, []string) {
	res := nativeResetAll()
	return res.resetCount, res.backends
}

type nativeDumpResult struct {
	available   bool
	backends    []string
	dumpedCount int
}

type nativeResetResult struct {
	backends   []string
	resetCount int
}

func collectFilesByExt(root, ext string, dst map[string][]byte) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ext) {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = d.Name()
		}
		dst[filepath.ToSlash(rel)] = data
		return nil
	})
}
