package toolexec

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestE2ECGOMultiServiceAndMCPSubprocess verifies the full production-like workflow:
//   - Drop-in `GO=gococo` with env vars (GOCOCO_BUILD_FLOW=1, GOCOCO_BUILD_FLOW_PKG=...)
//   - CGO_ENABLED=1 + `import "C"` + `-tags` + `-ldflags="-X ..."` + `//go:nosplit`
//   - Two real microservice subprocesses (svc-a -> svc-b) registered to real `gococo-server`
//   - Real `gococo mcp` subprocess queried over stdin/stdout JSON-RPC 2.0 pipes
func TestE2ECGOMultiServiceAndMCPSubprocess(t *testing.T) {
	repoRoot := DefaultRuntimeDir()
	tmpDir := t.TempDir()

	// 1. Build real `gococo` and `gococo-server` binaries
	gococoBin := filepath.Join(tmpDir, "gococo")
	serverBin := filepath.Join(tmpDir, "gococo-server")

	if out, err := exec.Command("go", "build", "-o", gococoBin, filepath.Join(repoRoot, "cmd/gococo")).CombinedOutput(); err != nil {
		t.Fatalf("build gococo failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command("go", "build", "-o", serverBin, filepath.Join(repoRoot, "cmd/gococo-server")).CombinedOutput(); err != nil {
		t.Fatalf("build gococo-server failed: %v\n%s", err, string(out))
	}

	// Verify drop-in passthrough (`gococo env GOVERSION`) works like `go`
	if out, err := exec.Command(gococoBin, "env", "GOVERSION").CombinedOutput(); err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "go") {
		t.Fatalf("gococo env passthrough failed: %v, out=%q", err, string(out))
	}

	// 2. Create a multi-service project with CGO + custom build tags + //go:nosplit
	projDir := filepath.Join(tmpDir, "cgosvc")
	svcADir := filepath.Join(projDir, "cmd/svca")
	svcBDir := filepath.Join(projDir, "cmd/svcb")
	engineDir := filepath.Join(projDir, "engine")
	for _, d := range []string{svcADir, svcBDir, engineDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module cgosvc\n\ngo 1.25\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// CGO file (must be skipped safely by AST instrumenter without breaking compilation)
	cgoFile := `package engine

/*
static int c_double(int x) { return x * 2; }
*/
import "C"

func NativeDouble(x int) int {
	return int(C.c_double(C.int(x)))
}
`
	if err := os.WriteFile(filepath.Join(engineDir, "cgo_math.go"), []byte(cgoFile), 0644); err != nil {
		t.Fatal(err)
	}

	// Pure Go business file in same package as CGO file + //go:nosplit function
	bizFile := `package engine

import "errors"

//go:nosplit
func fastGuard(x int) bool {
	return x >= 0
}

func Compute(x int) (int, error) {
	if !fastGuard(x) {
		return 0, errors.New("negative vector dim")
	}
	return NativeDouble(x), nil
}
`
	if err := os.WriteFile(filepath.Join(engineDir, "compute.go"), []byte(bizFile), 0644); err != nil {
		t.Fatal(err)
	}

	// Service B: invokes engine.Compute (with CGO)
	svcBSrc := `//go:build cgo_demo

package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"

	"cgosvc/engine"
)

var Version = "dev"

func computeHandler(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	res, err := engine.Compute(n)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fmt.Fprintf(w, "%s:%d", Version, res)
}

func main() {
	http.HandleFunc("/compute", computeHandler)
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(svcBDir, "main.go"), []byte(svcBSrc), 0644); err != nil {
		t.Fatal(err)
	}

	// Service A: HTTP gateway calling Service B and propagating X-Test-ID
	svcASrc := `package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
)

func proxyHandler(w http.ResponseWriter, r *http.Request) {
	n := r.URL.Query().Get("n")
	req, _ := http.NewRequest(http.MethodGet, os.Getenv("SVCB_URL")+"/compute?n="+n, nil)
	if tid := r.Header.Get("X-Test-ID"); tid != "" {
		req.Header.Set("X-Test-ID", tid)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	w.WriteHeader(resp.StatusCode)
	fmt.Fprint(w, string(body))
}

func main() {
	http.HandleFunc("/proxy", proxyHandler)
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(svcADir, "main.go"), []byte(svcASrc), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Build both services using drop-in env vars + CGO_ENABLED=1 + -tags + -ldflags
	svcABin := filepath.Join(tmpDir, "svca")
	svcBBin := filepath.Join(tmpDir, "svcb")

	buildEnv := append(os.Environ(),
		"CGO_ENABLED=1",
		"GOCOCO_RUNTIME_DIR="+repoRoot,
		"GOCOCO_BUILD_FLOW=1",
		"GOCOCO_BUILD_FLOW_PKG=cgosvc",
	)

	buildA := exec.Command(gococoBin, "build", "-o", svcABin, "./cmd/svca")
	buildA.Dir = projDir
	buildA.Env = buildEnv
	if out, err := buildA.CombinedOutput(); err != nil {
		t.Fatalf("build svca failed: %v\n%s", err, string(out))
	}

	buildB := exec.Command(gococoBin, "build",
		"-tags", "cgo_demo",
		"-ldflags=-X main.Version=2.6-test",
		"-o", svcBBin,
		"./cmd/svcb/main.go",
	)
	buildB.Dir = projDir
	buildB.Env = buildEnv
	if out, err := buildB.CombinedOutput(); err != nil {
		t.Fatalf("build svcb (CGO + tags + ldflags) failed: %v\n%s", err, string(out))
	}

	// 4. Start real gococo-server, svcb, and svca subprocesses
	centralPort := freePort(t)
	svcAPort := freePort(t)
	svcAAgentPort := freePort(t)
	svcBPort := freePort(t)
	svcBAgentPort := freePort(t)

	centralURL := fmt.Sprintf("http://127.0.0.1:%d", centralPort)
	centralCmd := exec.Command(serverBin, "-addr", fmt.Sprintf("127.0.0.1:%d", centralPort))
	if err := centralCmd.Start(); err != nil {
		t.Fatalf("start gococo-server failed: %v", err)
	}
	defer func() {
		_ = centralCmd.Process.Kill()
		_ = centralCmd.Wait()
	}()

	svcBCmd := exec.Command(svcBBin)
	svcBCmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", svcBPort),
		fmt.Sprintf("GOCOCO_PORT=%d", svcBAgentPort),
		"GOCOCO_HOST=127.0.0.1",
	)
	if err := svcBCmd.Start(); err != nil {
		t.Fatalf("start svcb failed: %v", err)
	}
	defer func() {
		_ = svcBCmd.Process.Kill()
		_ = svcBCmd.Wait()
	}()

	svcACmd := exec.Command(svcABin)
	svcACmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", svcAPort),
		fmt.Sprintf("SVCB_URL=http://127.0.0.1:%d", svcBPort),
		fmt.Sprintf("GOCOCO_PORT=%d", svcAAgentPort),
		"GOCOCO_HOST=127.0.0.1",
	)
	if err := svcACmd.Start(); err != nil {
		t.Fatalf("start svca failed: %v", err)
	}
	defer func() {
		_ = svcACmd.Process.Kill()
		_ = svcACmd.Wait()
	}()

	waitHealthy := func(url string) {
		t.Helper()
		for i := 0; i < 80; i++ {
			resp, err := http.Get(url)
			if err == nil && resp.StatusCode == http.StatusOK {
				resp.Body.Close()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("service at %s did not become healthy", url)
	}

	waitHealthy(centralURL + "/health")
	waitHealthy(fmt.Sprintf("http://127.0.0.1:%d/gococo/health", svcAAgentPort))
	waitHealthy(fmt.Sprintf("http://127.0.0.1:%d/gococo/health", svcBAgentPort))

	// Register both services with gococo-server
	for _, svc := range []struct{ name, url string }{
		{"svc-a", fmt.Sprintf("http://127.0.0.1:%d/gococo", svcAAgentPort)},
		{"svc-b", fmt.Sprintf("http://127.0.0.1:%d/gococo", svcBAgentPort)},
	} {
		payload, _ := json.Marshal(map[string]string{"name": svc.name, "url": svc.url})
		resp, err := http.Post(centralURL+"/api/services/register", "application/json", bytes.NewReader(payload))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("register %s failed: %v", svc.name, err)
		}
		resp.Body.Close()
	}

	// 5. Execute two cross-service E2E requests: tc-cgo-ok and tc-cgo-fail
	reqOK, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/proxy?n=21", svcAPort), nil)
	reqOK.Header.Set("X-Test-ID", "tc-cgo-ok")
	respOK, err := http.DefaultClient.Do(reqOK)
	if err != nil {
		t.Fatalf("tc-cgo-ok failed: %v", err)
	}
	okBody, _ := io.ReadAll(respOK.Body)
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK || string(okBody) != "2.6-test:42" {
		t.Fatalf("unexpected tc-cgo-ok response: %d %q", respOK.StatusCode, string(okBody))
	}

	reqFail, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/proxy?n=-3", svcAPort), nil)
	reqFail.Header.Set("X-Test-ID", "tc-cgo-fail")
	respFail, err := http.DefaultClient.Do(reqFail)
	if err != nil {
		t.Fatalf("tc-cgo-fail failed: %v", err)
	}
	respFail.Body.Close()
	if respFail.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for tc-cgo-fail, got %d", respFail.StatusCode)
	}

	// 6. Spawn REAL `gococo mcp` subprocess and drive it over stdin/stdout pipes!
	mcpCmd := exec.Command(gococoBin, "mcp", "--server", centralURL)
	mcpIn, err := mcpCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	mcpOut, err := mcpCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := mcpCmd.Start(); err != nil {
		t.Fatalf("start gococo mcp failed: %v", err)
	}
	defer func() {
		_ = mcpIn.Close()
		_ = mcpCmd.Wait()
	}()

	scanner := bufio.NewScanner(mcpOut)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	callMCP := func(reqJSON string) string {
		t.Helper()
		if _, err := io.WriteString(mcpIn, reqJSON+"\n"); err != nil {
			t.Fatalf("write to mcp stdin failed: %v", err)
		}
		if !scanner.Scan() {
			t.Fatalf("mcp stdout closed unexpectedly: %v", scanner.Err())
		}
		return scanner.Text()
	}

	extractText := func(line string) string {
		t.Helper()
		var resp map[string]interface{}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid mcp json %q: %v", line, err)
		}
		if resp["error"] != nil {
			t.Fatalf("mcp returned error: %v", resp["error"])
		}
		res := resp["result"].(map[string]interface{})
		if isErr, _ := res["isError"].(bool); isErr {
			t.Fatalf("mcp tool returned isError=true: %v", res)
		}
		content := res["content"].([]interface{})
		return content[0].(map[string]interface{})["text"].(string)
	}

	// Handshake
	_ = callMCP(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
	_, _ = io.WriteString(mcpIn, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	// list_services
	svcList := extractText(callMCP(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_services","arguments":{}}}`))
	if !strings.Contains(svcList, "svc-a") || !strings.Contains(svcList, "svc-b") {
		t.Fatalf("expected both svc-a and svc-b in list_services, got: %s", svcList)
	}

	// get_flow_summary for tc-cgo-fail
	flowSummary := extractText(callMCP(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_flow_summary","arguments":{"test_id":"tc-cgo-fail","format":"text"}}}`))
	t.Logf("Real MCP subprocess get_flow_summary (tc-cgo-fail):\n%s", flowSummary)
	if !strings.Contains(flowSummary, `FirstError: svc-b:cgosvc/engine.Compute -> "negative vector dim"`) {
		t.Fatalf("expected cross-service FirstError in svc-b:cgosvc/engine.Compute, got:\n%s", flowSummary)
	}
	if !strings.Contains(flowSummary, "svc-a:main.proxyHandler") || !strings.Contains(flowSummary, "svc-b:main.computeHandler") {
		t.Fatalf("expected both svc-a and svc-b in cross-service call graph:\n%s", flowSummary)
	}

	// find_impacted_tests for Compute
	impact := extractText(callMCP(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"find_impacted_tests","arguments":{"symbol":"Compute"}}}`))
	t.Logf("Real MCP subprocess find_impacted_tests:\n%s", impact)
	if !strings.Contains(impact, "tc-cgo-ok") || !strings.Contains(impact, "tc-cgo-fail") {
		t.Fatalf("expected both tc-cgo-ok and tc-cgo-fail in impact report:\n%s", impact)
	}

	// get_coverage_report (real merged binary->text coverage from BOTH services!)
	covReport := extractText(callMCP(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_coverage_report","arguments":{"work_dir":"` + projDir + `"}}}`))
	t.Logf("Real MCP subprocess get_coverage_report:\n%s", covReport)
	if !strings.Contains(covReport, "Statement Coverage:") || !strings.Contains(covReport, "computeHandler") {
		t.Fatalf("unexpected coverage report:\n%s", covReport)
	}

	// reset_session
	resetMsg := extractText(callMCP(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"reset_session","arguments":{}}}`))
	if !strings.Contains(resetMsg, "Session reset") {
		t.Fatalf("unexpected reset_session output: %s", resetMsg)
	}
}
