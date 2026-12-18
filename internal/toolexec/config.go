package toolexec

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// EnvConfigPath is the environment variable pointing to the serialized ProxyConfig JSON file.
	EnvConfigPath = "GOCOCO_TOOLEXEC_CFG"
	// Version is included in the -V=full signature for Go build cache invalidation.
	Version = "v0.2.0"
)

// ProxyConfig holds compile-time configuration passed from `gococo build` to `__toolexec`.
type ProxyConfig struct {
	Version         string            `json:"version"`
	ConfigHash      string            `json:"config_hash"`
	WorkDir         string            `json:"work_dir"`
	RuntimePackages map[string]string `json:"runtime_packages"` // ImportPath -> .a archive path
	FlowEnabled     bool              `json:"flow_enabled"`
	FlowPkgPrefixes []string          `json:"flow_pkg_prefixes,omitempty"`
	MinFuncLines    int               `json:"min_func_lines,omitempty"`
}

// ComputeHash computes a deterministic short hash of the proxy configuration for Go build cache keys.
func (c *ProxyConfig) ComputeHash() string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "v=%s;flow=%v;pkgs=%s;minLines=%d;",
		c.Version, c.FlowEnabled, strings.Join(c.FlowPkgPrefixes, ","), c.MinFuncLines)
	// Include archive paths of gococo runtime packages so changes to runtime invalidate cache.
	for _, key := range []string{"github.com/gococo/gococo", "github.com/gococo/gococo/agent", "github.com/gococo/gococo/flow"} {
		if path, ok := c.RuntimePackages[key]; ok {
			_, _ = fmt.Fprintf(h, "%s=%s;", key, path)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:16]
}

// Save writes ProxyConfig as JSON to path.
func (c *ProxyConfig) Save(path string) error {
	if c.Version == "" {
		c.Version = Version
	}
	if c.ConfigHash == "" {
		c.ConfigHash = c.ComputeHash()
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// LoadConfig loads ProxyConfig from the path in EnvConfigPath.
func LoadConfig() (*ProxyConfig, error) {
	path := os.Getenv(EnvConfigPath)
	if path == "" {
		return nil, fmt.Errorf("%s is not set", EnvConfigPath)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	var cfg ProxyConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal proxy config: %w", err)
	}
	return &cfg, nil
}

// DefaultRuntimeDir locates the gococo module root directory based on source file location.
func DefaultRuntimeDir() string {
	_, file, _, ok := runtime.Caller(0)
	if ok {
		// internal/toolexec/config.go -> repo root
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			return root
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return "."
}

// PrepareRuntimePackages precompiles the specified gococo runtime packages and all their
// transitive dependencies using `go list -export -deps`, returning ImportPath -> .a path.
// extraBuildFlags (such as -race, -asan, -msan) are forwarded to match the target binary ABI.
func PrepareRuntimePackages(runtimeModDir string, pkgs []string, extraBuildFlags ...string) (map[string]string, error) {
	if len(pkgs) == 0 {
		pkgs = []string{"github.com/gococo/gococo"}
	}

	args := []string{"list", "-export", "-deps"}
	args = append(args, extraBuildFlags...)
	args = append(args, "-f", "{{.ImportPath}}={{.Export}}")
	args = append(args, pkgs...)

	cmd := exec.Command("go", args...)
	cmd.Dir = runtimeModDir
	// Strip target-project-specific CGO_CFLAGS/CGO_LDFLAGS/CGO_CXXFLAGS so C/C++
	// linker flags do not interfere with compiling gococo's pure-Go runtime packages.
	cleanEnv := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CGO_CFLAGS=") ||
			strings.HasPrefix(kv, "CGO_LDFLAGS=") ||
			strings.HasPrefix(kv, "CGO_CXXFLAGS=") ||
			strings.HasPrefix(kv, "CGO_CPPFLAGS=") {
			continue
		}
		cleanEnv = append(cleanEnv, kv)
	}
	cmd.Env = cleanEnv

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("failed to prepare gococo runtime packages in %s: %w\n%s",
			runtimeModDir, err, strings.TrimSpace(stderr.String()))
	}

	result := make(map[string]string)
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		imp := line[:eq]
		exp := line[eq+1:]
		if exp == "" {
			continue // e.g. unsafe has no .a file
		}
		result[imp] = exp
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for _, pkg := range pkgs {
		if _, ok := result[pkg]; !ok {
			return nil, fmt.Errorf("runtime package %s was not exported by go list", pkg)
		}
	}

	return result, nil
}
