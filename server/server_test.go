package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMergeTextProfilesSetAndCount(t *testing.T) {
	t.Run("set mode", func(t *testing.T) {
		merged, err := MergeCoverageProfiles(map[string]*CoverageResponse{
			"svc1": {Profile: "mode: set\nfoo.go:1.1,2.2 1 1\nfoo.go:3.1,4.2 1 0\n"},
			"svc2": {Profile: "mode: set\nfoo.go:1.1,2.2 1 0\nfoo.go:3.1,4.2 1 1\n"},
		})
		if err != nil {
			t.Fatalf("MergeCoverageProfiles failed: %v", err)
		}
		if !strings.Contains(merged, "foo.go:1.1,2.2 1 1") || !strings.Contains(merged, "foo.go:3.1,4.2 1 1") {
			t.Fatalf("unexpected merged output:\n%s", merged)
		}
	})

	t.Run("count mode", func(t *testing.T) {
		merged, err := MergeCoverageProfiles(map[string]*CoverageResponse{
			"svc1": {Profile: "mode: count\nfoo.go:1.1,2.2 1 2\n"},
			"svc2": {Profile: "mode: count\nfoo.go:1.1,2.2 1 3\n"},
		})
		if err != nil {
			t.Fatalf("MergeCoverageProfiles failed: %v", err)
		}
		if !strings.Contains(merged, "foo.go:1.1,2.2 1 5") {
			t.Fatalf("expected summed count 5, got:\n%s", merged)
		}
	})
}

func TestHTTPServerPushAndMergeText(t *testing.T) {
	srv := NewHTTPServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	body, _ := json.Marshal(map[string]interface{}{
		"service_name": "push-svc",
		"timestamp":    time.Now().Format(time.RFC3339),
		"profile":      "mode: set\nbar.go:10.1,12.2 2 1\n",
	})
	resp, err := http.Post(ts.URL+"/api/coverage/push", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/coverage/push failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	mergeResp, err := http.Get(ts.URL + "/api/coverage/merge")
	if err != nil {
		t.Fatalf("GET /api/coverage/merge failed: %v", err)
	}
	defer mergeResp.Body.Close()
	mergedBytes, _ := io.ReadAll(mergeResp.Body)
	if !strings.Contains(string(mergedBytes), "bar.go:10.1,12.2 2 1") {
		t.Fatalf("expected pushed profile in merged output, got:\n%s", string(mergedBytes))
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// TestE2ECoveragePullPushMergeClear builds examples/service1 with standard `go build -cover`,
// runs it with both Pull and Push enabled, executes requests, verifies merged binary->text
// coverage via `go tool cover -func`, clears counters, and verifies counters reset.
func TestE2ECoveragePullPushMergeClear(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatalf("failed to locate repo root: %v", err)
	}

	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "e2e-svc")

	// Build a minimal real HTTP service importing gococo using official `go build -cover`
	svcDir := filepath.Join(tmpDir, "svc")
	if err := os.MkdirAll(svcDir, 0755); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

import (
	"fmt"
	"net/http"
	"os"

	_ "github.com/gococo/gococo"
)

func coveredBranch(x int) int {
	if x > 0 {
		return x * 2
	}
	return -x
}

func main() {
	http.HandleFunc("/calc", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%d", coveredBranch(21))
	})
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(svcDir, "main.go"), []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}
	goMod := fmt.Sprintf("module e2esvc\n\ngo 1.25\n\nrequire github.com/gococo/gococo v0.0.0\n\nreplace github.com/gococo/gococo => %s\n", repoRoot)
	if err := os.WriteFile(filepath.Join(svcDir, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatal(err)
	}

	buildCmd := exec.Command("go", "build", "-cover", "-covermode=atomic", "-o", binPath, ".")
	buildCmd.Dir = svcDir
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build -cover failed: %v\n%s", err, string(out))
	}

	// Start CentralServer
	centralHTTP := NewHTTPServer()
	centralTS := httptest.NewServer(centralHTTP.Handler())
	defer centralTS.Close()

	appPort := freePort(t)
	agentPort := freePort(t)

	cmd := exec.Command(binPath)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", appPort),
		fmt.Sprintf("GOCOCO_PORT=%d", agentPort),
		"GOCOCO_HOST=127.0.0.1",
		"GOCOCO_PUSH_ENABLED=true",
		"GOCOCO_PUSH_SERVER="+centralTS.URL,
		"GOCOCO_PUSH_INTERVAL=50ms",
		"GOCOCO_SERVICE_NAME=e2e-svc",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start e2e service: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	agentURL := fmt.Sprintf("http://127.0.0.1:%d/gococo", agentPort)
	appURL := fmt.Sprintf("http://127.0.0.1:%d/calc", appPort)

	// Wait until agent health check passes
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(agentURL + "/health")
		if err == nil && resp.StatusCode == http.StatusOK {
			resp.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Register service for pull mode as well
	centralHTTP.GetCentralServer().RegisterService("e2e-svc-pull", agentURL)

	// Trigger business endpoint
	resp, err := http.Get(appURL)
	if err != nil {
		t.Fatalf("GET /calc failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "42" {
		t.Fatalf("expected 42, got %q", string(body))
	}

	// Wait briefly for push mode to deliver updated counters
	time.Sleep(150 * time.Millisecond)

	// Fetch merged coverage profile from central server
	mergeResp, err := http.Get(centralTS.URL + "/api/coverage/merge")
	if err != nil {
		t.Fatalf("GET /api/coverage/merge failed: %v", err)
	}
	mergedBytes, _ := io.ReadAll(mergeResp.Body)
	mergeResp.Body.Close()
	if mergeResp.StatusCode != http.StatusOK {
		t.Fatalf("merge returned %d: %s", mergeResp.StatusCode, string(mergedBytes))
	}
	merged := string(mergedBytes)
	if !strings.HasPrefix(merged, "mode:") || !strings.Contains(merged, "e2esvc/main.go") {
		t.Fatalf("unexpected merged coverage output:\n%s", merged)
	}

	// Verify merged profile is valid for `go tool cover -func`
	covFile := filepath.Join(tmpDir, "coverage.txt")
	if err := os.WriteFile(covFile, mergedBytes, 0644); err != nil {
		t.Fatal(err)
	}
	coverCmd := exec.Command("go", "tool", "cover", "-func="+covFile)
	coverCmd.Dir = svcDir
	coverOut, err := coverCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go tool cover -func failed: %v\n%s", err, string(coverOut))
	}
	if !strings.Contains(string(coverOut), "coveredBranch") {
		t.Fatalf("expected coveredBranch in cover output:\n%s", string(coverOut))
	}
	t.Logf("go tool cover -func output:\n%s", string(coverOut))

	// Clear counters via central server
	clearResp, err := http.Post(centralTS.URL+"/api/coverage/clear", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/coverage/clear failed: %v", err)
	}
	clearResp.Body.Close()
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on clear, got %d", clearResp.StatusCode)
	}

	// Fetch merged coverage again after clear; coveredBranch should now be 0.0%
	mergeResp2, err := http.Get(centralTS.URL + "/api/coverage/merge")
	if err != nil {
		t.Fatalf("GET /api/coverage/merge after clear failed: %v", err)
	}
	mergedBytes2, _ := io.ReadAll(mergeResp2.Body)
	mergeResp2.Body.Close()
	if err := os.WriteFile(covFile, mergedBytes2, 0644); err != nil {
		t.Fatal(err)
	}
	coverCmd2 := exec.Command("go", "tool", "cover", "-func="+covFile)
	coverCmd2.Dir = svcDir
	coverOut2, err := coverCmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("go tool cover -func after clear failed: %v\n%s", err, string(coverOut2))
	}
	if !strings.Contains(string(coverOut2), "coveredBranch") || !strings.Contains(string(coverOut2), "0.0%") {
		t.Fatalf("expected coveredBranch to reset to 0.0%% after clear:\n%s", string(coverOut2))
	}
}
