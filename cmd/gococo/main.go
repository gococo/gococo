package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gococo/gococo/internal/analyze"
	"github.com/gococo/gococo/internal/mcp"
	"github.com/gococo/gococo/internal/toolexec"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "__toolexec":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "gococo __toolexec requires a tool path")
			os.Exit(1)
		}
		if err := toolexec.RunProxy(os.Args[2], os.Args[3:]); err != nil {
			exitWithError("[gococo-toolexec] error", err)
		}
	case "build":
		if err := runBuild(os.Args[2:]); err != nil {
			exitWithError("[gococo] build error", err)
		}
	case "mcp":
		if err := runMCP(os.Args[2:]); err != nil {
			exitWithError("[gococo-mcp] error", err)
		}
	case "analyze":
		if err := runAnalyze(os.Args[2:]); err != nil {
			exitWithError("[gococo-analyze] error", err)
		}
	case "-h", "--help", "help":
		printUsage()
	case "-v", "--version":
		fmt.Printf("gococo %s\n", toolexec.Version)
	default:
		// Drop-in `go` wrapper mode: pass through `env`, `version`, `list`, `test`, etc.
		// so projects can use `make GO=/path/to/gococo build-go` with zero Makefile changes.
		if err := passThroughGo(os.Args[1:]); err != nil {
			exitWithError("[gococo] go passthrough error", err)
		}
	}
}

func exitWithError(prefix string, err error) {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		os.Exit(exitErr.ExitCode())
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", prefix, err)
	os.Exit(1)
}

func passThroughGo(args []string) error {
	cmd := exec.Command("go", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage:
  gococo build [gococo flags] [go build flags & packages]
  gococo mcp [--server http://127.0.0.1:8080]
  gococo analyze [--sse <file.sse.gz>] [--flow <file.json>] [--cov <file.txt>] [--pkg <filter>] [--format markdown|json]
  gococo <any other go subcommand>   (drop-in passthrough for Makefiles, e.g. make GO=gococo)

Gococo build flags (also configurable via env vars for drop-in Makefile usage):
  --runtime-dir <dir>     Path to gococo module root (env: GOCOCO_RUNTIME_DIR)
  --flow                  Enable dynamic execution flow instrumentation (env: GOCOCO_BUILD_FLOW=1)
  --flow-pkg <prefix>     Package prefix to instrument for flow, repeatable (env: GOCOCO_BUILD_FLOW_PKG=a,b)
  --min-func-lines <N>    Skip instrumenting functions shorter than N lines (env: GOCOCO_BUILD_MIN_FUNC_LINES)
  --native-cov <mode>     Inject CGO native coverage flags: gcov | llvm (env: GOCOCO_BUILD_NATIVE_COV)

Gococo mcp flags:
  --server <url>        Central gococo-server URL (env: GOCOCO_SERVER, default: http://127.0.0.1:8080)`)
}

func runAnalyze(args []string) error {
	var opts analyze.Options
	format := "markdown"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--sse" && i+1 < len(args):
			opts.SSEPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--sse="):
			opts.SSEPath = strings.TrimPrefix(arg, "--sse=")
		case arg == "--flow" && i+1 < len(args):
			opts.FlowPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--flow="):
			opts.FlowPath = strings.TrimPrefix(arg, "--flow=")
		case arg == "--cov" && i+1 < len(args):
			opts.CovPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--cov="):
			opts.CovPath = strings.TrimPrefix(arg, "--cov=")
		case arg == "--pkg" && i+1 < len(args):
			opts.PkgFilter = args[i+1]
			i++
		case strings.HasPrefix(arg, "--pkg="):
			opts.PkgFilter = strings.TrimPrefix(arg, "--pkg=")
		case arg == "--top" && i+1 < len(args):
			if n, err := strconv.Atoi(args[i+1]); err == nil && n > 0 {
				opts.TopN = n
			}
			i++
		case arg == "--format" && i+1 < len(args):
			format = args[i+1]
			i++
		case strings.HasPrefix(arg, "--format="):
			format = strings.TrimPrefix(arg, "--format=")
		}
	}
	if opts.SSEPath == "" && opts.FlowPath == "" && opts.CovPath == "" {
		return fmt.Errorf("at least one of --sse, --flow, or --cov is required")
	}

	rep, err := analyze.Run(opts)
	if err != nil {
		return err
	}
	if format == "json" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Print(analyze.RenderMarkdown(rep))
	return nil
}

func runMCP(args []string) error {
	serverURL := "http://127.0.0.1:8080"
	if envURL := os.Getenv("GOCOCO_SERVER"); envURL != "" {
		serverURL = envURL
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--server" && i+1 < len(args):
			serverURL = args[i+1]
			i++
		case strings.HasPrefix(arg, "--server="):
			serverURL = strings.TrimPrefix(arg, "--server=")
		}
	}
	srv := mcp.NewServer(serverURL)
	return srv.Serve(os.Stdin, os.Stdout)
}

func runBuild(args []string) error {
	runtimeDir := toolexec.DefaultRuntimeDir()
	if envDir := os.Getenv("GOCOCO_RUNTIME_DIR"); envDir != "" {
		runtimeDir = envDir
	}

	flowEnabled := os.Getenv("GOCOCO_BUILD_FLOW") == "1" || strings.EqualFold(os.Getenv("GOCOCO_BUILD_FLOW"), "true")
	var flowPkgs []string
	if envPkgs := os.Getenv("GOCOCO_BUILD_FLOW_PKG"); envPkgs != "" {
		for _, p := range strings.Split(envPkgs, ",") {
			if p = strings.TrimSpace(p); p != "" {
				flowPkgs = append(flowPkgs, p)
			}
		}
	}
	minFuncLines := 0
	if envMin := os.Getenv("GOCOCO_BUILD_MIN_FUNC_LINES"); envMin != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(envMin)); err == nil && n > 0 {
			minFuncLines = n
		}
	}
	nativeCov := strings.ToLower(strings.TrimSpace(os.Getenv("GOCOCO_BUILD_NATIVE_COV")))

	var goBuildArgs []string
	var runtimeExtraFlags []string
	hasCover := false
	hasCoverMode := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--runtime-dir" && i+1 < len(args):
			runtimeDir = args[i+1]
			i++
		case strings.HasPrefix(arg, "--runtime-dir="):
			runtimeDir = strings.TrimPrefix(arg, "--runtime-dir=")
		case arg == "--flow":
			flowEnabled = true
		case arg == "--flow-pkg" && i+1 < len(args):
			flowPkgs = append(flowPkgs, args[i+1])
			i++
		case strings.HasPrefix(arg, "--flow-pkg="):
			flowPkgs = append(flowPkgs, strings.TrimPrefix(arg, "--flow-pkg="))
		case arg == "--min-func-lines" && i+1 < len(args):
			if n, err := strconv.Atoi(args[i+1]); err == nil && n >= 0 {
				minFuncLines = n
			}
			i++
		case strings.HasPrefix(arg, "--min-func-lines="):
			if n, err := strconv.Atoi(strings.TrimPrefix(arg, "--min-func-lines=")); err == nil && n >= 0 {
				minFuncLines = n
			}
		case arg == "--native-cov" && i+1 < len(args):
			nativeCov = strings.ToLower(strings.TrimSpace(args[i+1]))
			i++
		case strings.HasPrefix(arg, "--native-cov="):
			nativeCov = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--native-cov=")))
		default:
			if arg == "-cover" || strings.HasPrefix(arg, "-cover=") {
				hasCover = true
			}
			if arg == "-covermode" || strings.HasPrefix(arg, "-covermode=") {
				hasCoverMode = true
			}
			if arg == "-race" || arg == "-asan" || arg == "-msan" {
				runtimeExtraFlags = append(runtimeExtraFlags, arg)
			}
			goBuildArgs = append(goBuildArgs, arg)
		}
	}

	selfBin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to locate gococo executable: %w", err)
	}

	if nativeCov != "" {
		// Ensure runtime packages (agent/native_linux_cgo.go) are prepared with CGO_ENABLED=1.
		_ = os.Setenv("CGO_ENABLED", "1")
	}

	pkgsToPrepare := []string{"github.com/gococo/gococo"}
	if flowEnabled {
		pkgsToPrepare = append(pkgsToPrepare, "github.com/gococo/gococo/flow")
	}
	runtimePkgs, err := toolexec.PrepareRuntimePackages(runtimeDir, pkgsToPrepare, runtimeExtraFlags...)
	if err != nil {
		return err
	}

	workDir, err := os.MkdirTemp("", "gococo-build-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	cfg := &toolexec.ProxyConfig{
		Version:         toolexec.Version,
		WorkDir:         workDir,
		RuntimePackages: runtimePkgs,
		FlowEnabled:     flowEnabled,
		FlowPkgPrefixes: flowPkgs,
		MinFuncLines:    minFuncLines,
	}
	cfgPath := filepath.Join(workDir, "proxy-config.json")
	if err := cfg.Save(cfgPath); err != nil {
		return err
	}

	finalArgs := []string{"build"}
	if !hasCover {
		finalArgs = append(finalArgs, "-cover")
	}
	if !hasCoverMode {
		finalArgs = append(finalArgs, "-covermode=atomic")
	}
	finalArgs = append(finalArgs, fmt.Sprintf("-toolexec=%s __toolexec", selfBin))
	finalArgs = append(finalArgs, goBuildArgs...)

	cmd := exec.Command("go", finalArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	env := append(os.Environ(), fmt.Sprintf("%s=%s", toolexec.EnvConfigPath, cfgPath))
	if nativeCov != "" {
		var err error
		env, err = appendNativeCovEnv(env, nativeCov)
		if err != nil {
			return err
		}
	}
	cmd.Env = env
	return cmd.Run()
}

func appendNativeCovEnv(env []string, mode string) ([]string, error) {
	var cFlags, ldFlags string
	switch mode {
	case "gcov":
		cFlags = "--coverage -fprofile-update=atomic"
		ldFlags = "--coverage -Wl,-u,__gcov_dump -Wl,-u,__gcov_reset -Wl,--export-dynamic"
	case "llvm":
		cFlags = "-fprofile-instr-generate -fcoverage-mapping"
		ldFlags = "-fprofile-instr-generate -Wl,-u,__llvm_profile_write_file -Wl,-u,__llvm_profile_reset_counters -Wl,--export-dynamic"
	default:
		return nil, fmt.Errorf("unsupported --native-cov mode %q (expected gcov or llvm)", mode)
	}

	env = setOrAppendEnv(env, "CGO_ENABLED", "1", false)
	env = setOrAppendEnv(env, "CGO_CFLAGS", cFlags, true)
	env = setOrAppendEnv(env, "CGO_CXXFLAGS", cFlags, true)
	env = setOrAppendEnv(env, "CGO_LDFLAGS", ldFlags, true)
	return env, nil
}

func setOrAppendEnv(env []string, key, val string, appendMode bool) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if appendMode {
				cur := strings.TrimPrefix(kv, prefix)
				if cur != "" {
					env[i] = prefix + cur + " " + val
					return env
				}
			}
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}
