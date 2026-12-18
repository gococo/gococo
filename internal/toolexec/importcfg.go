package toolexec

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"
)

// AugmentImportCfg reads an existing Go compiler/linker importcfg file, preserves all
// existing lines untouched, and appends `packagefile <imp>=<archive>` entries from extra
// for any ImportPath not already present in the original importcfg.
func AugmentImportCfg(origPath string, extra map[string]string, outPath string) error {
	origBytes, err := os.ReadFile(origPath)
	if err != nil {
		return fmt.Errorf("failed to read importcfg %s: %w", origPath, err)
	}

	existing := make(map[string]bool)
	scanner := bufio.NewScanner(strings.NewReader(string(origBytes)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "packagefile ") {
			rest := strings.TrimPrefix(line, "packagefile ")
			if eq := strings.IndexByte(rest, '='); eq > 0 {
				existing[rest[:eq]] = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	var buf strings.Builder
	buf.Write(origBytes)
	if len(origBytes) > 0 && origBytes[len(origBytes)-1] != '\n' {
		buf.WriteByte('\n')
	}

	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, imp := range keys {
		if existing[imp] {
			continue
		}
		archive := extra[imp]
		if archive == "" {
			continue
		}
		fmt.Fprintf(&buf, "packagefile %s=%s\n", imp, archive)
	}

	if err := os.WriteFile(outPath, []byte(buf.String()), 0644); err != nil {
		return fmt.Errorf("failed to write augmented importcfg %s: %w", outPath, err)
	}
	return nil
}
