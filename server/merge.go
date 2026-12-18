package server

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MergeCoverageProfiles merges multiple coverage profiles into a single standard text profile.
// It supports both Go 1.20+ binary coverage data (Meta + Counters, converted & merged via
// `go tool covdata textfmt`) and legacy text profiles (`mode: set/count/atomic`).
func MergeCoverageProfiles(profiles map[string]*CoverageResponse) (string, error) {
	if len(profiles) == 0 {
		return "", fmt.Errorf("no profiles to merge")
	}

	textProfiles := make(map[string]*CoverageResponse)
	binaryProfiles := make(map[string]*CoverageResponse)

	for name, cov := range profiles {
		if cov == nil {
			continue
		}
		if len(cov.Meta) > 0 && len(cov.Counters) > 0 {
			binaryProfiles[name] = cov
		} else if strings.TrimSpace(cov.Profile) != "" {
			textProfiles[name] = cov
		}
	}

	if len(binaryProfiles) == 0 && len(textProfiles) == 0 {
		return "", fmt.Errorf("no valid coverage data to merge")
	}

	if len(binaryProfiles) > 0 {
		converted, err := convertBinaryProfilesToText(binaryProfiles)
		if err != nil {
			return "", err
		}
		if len(textProfiles) == 0 {
			return converted, nil
		}
		textProfiles["__binary_merged__"] = &CoverageResponse{Profile: converted}
	}

	return mergeTextProfiles(textProfiles)
}

// convertBinaryProfilesToText writes binary meta/counter pairs into a temporary directory
// and invokes `go tool covdata textfmt` to merge them into standard Go text profile format.
func convertBinaryProfilesToText(profiles map[string]*CoverageResponse) (string, error) {
	tmpDir, err := os.MkdirTemp("", "gococo-covdata-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Sort service names for deterministic ordering.
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)

	ts := time.Now().UnixNano()
	inputDirs := make([]string, 0, len(names))

	for idx, name := range names {
		cov := profiles[name]
		svcDir := filepath.Join(tmpDir, fmt.Sprintf("svc-%d", idx))
		if err := os.MkdirAll(svcDir, 0755); err != nil {
			return "", fmt.Errorf("failed to create service dir: %w", err)
		}

		hash := fmt.Sprintf("%x", sha256.Sum256(cov.Meta))[:32]
		metaFile := filepath.Join(svcDir, fmt.Sprintf("covmeta.%s", hash))
		counterFile := filepath.Join(svcDir, fmt.Sprintf("covcounters.%s.%d.%d", hash, idx+1, ts+int64(idx)))

		if err := os.WriteFile(metaFile, cov.Meta, 0644); err != nil {
			return "", fmt.Errorf("failed to write meta for %s: %w", name, err)
		}
		if err := os.WriteFile(counterFile, cov.Counters, 0644); err != nil {
			return "", fmt.Errorf("failed to write counters for %s: %w", name, err)
		}

		inputDirs = append(inputDirs, svcDir)
	}

	outFile := filepath.Join(tmpDir, "merged.txt")
	cmd := exec.Command("go", "tool", "covdata", "textfmt",
		"-i="+strings.Join(inputDirs, ","),
		"-o="+outFile,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go tool covdata textfmt failed: %w: %s", err, strings.TrimSpace(string(output)))
	}

	data, err := os.ReadFile(outFile)
	if err != nil {
		return "", fmt.Errorf("failed to read merged coverage output: %w", err)
	}
	return string(data), nil
}

// mergeTextProfiles merges legacy text-format coverage profiles deterministically.
func mergeTextProfiles(profiles map[string]*CoverageResponse) (string, error) {
	merged := make(map[string]map[string]int64) // file -> "file:start,end stmts" -> count
	var mode string

	for serviceName, coverage := range profiles {
		if coverage == nil || coverage.Profile == "" {
			continue
		}

		scanner := bufio.NewScanner(strings.NewReader(coverage.Profile))
		lineNum := 0

		for scanner.Scan() {
			line := scanner.Text()
			lineNum++

			if lineNum == 1 && strings.HasPrefix(line, "mode:") {
				if mode == "" {
					mode = line
				} else if mode != line {
					return "", fmt.Errorf("service %s has different mode: %s vs %s", serviceName, line, mode)
				}
				continue
			}

			parts := strings.Fields(line)
			if len(parts) < 3 {
				continue
			}

			fileAndBlock := parts[0] + " " + parts[1]
			countStr := parts[2]

			count, err := strconv.ParseInt(countStr, 10, 64)
			if err != nil {
				return "", fmt.Errorf("invalid count in profile from %s: %s", serviceName, countStr)
			}

			colonIdx := strings.Index(parts[0], ":")
			if colonIdx == -1 {
				continue
			}
			filename := parts[0][:colonIdx]

			if merged[filename] == nil {
				merged[filename] = make(map[string]int64)
			}

			if strings.Contains(mode, "count") || strings.Contains(mode, "atomic") {
				merged[filename][fileAndBlock] += count
			} else {
				if count > 0 || merged[filename][fileAndBlock] > 0 {
					merged[filename][fileAndBlock] = 1
				} else {
					merged[filename][fileAndBlock] = 0
				}
			}
		}

		if err := scanner.Err(); err != nil {
			return "", fmt.Errorf("error scanning profile from %s: %w", serviceName, err)
		}
	}

	var result strings.Builder
	if mode == "" {
		mode = "mode: set"
	}
	result.WriteString(mode)
	result.WriteString("\n")

	files := make([]string, 0, len(merged))
	for f := range merged {
		files = append(files, f)
	}
	sort.Strings(files)

	for _, f := range files {
		blocks := make([]string, 0, len(merged[f]))
		for b := range merged[f] {
			blocks = append(blocks, b)
		}
		sort.Strings(blocks)
		for _, block := range blocks {
			result.WriteString(fmt.Sprintf("%s %d\n", block, merged[f][block]))
		}
	}

	return result.String(), nil
}
