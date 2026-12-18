package toolexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gococo/gococo/flow"
	"github.com/gococo/gococo/server"
)

func TestE2EPhase4SSETestIDIsolationAndAIAggregation(t *testing.T) {
	repoRoot := DefaultRuntimeDir()
	tmpDir := t.TempDir()

	// 1. Build gococo CLI
	gococoBin := filepath.Join(tmpDir, "gococo")
	buildCLI := exec.Command("go", "build", "-o", gococoBin, "./cmd/gococo")
	buildCLI.Dir = repoRoot
	if out, err := buildCLI.CombinedOutput(); err != nil {
		t.Fatalf("failed to build gococo CLI: %v\n%s", err, string(out))
	}

	// 2. Create a clean external HTTP service (ZERO gococo imports)
	projDir := filepath.Join(tmpDir, "e2edemo")
	svcDir := filepath.Join(projDir, "inventory")
	if err := os.MkdirAll(svcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module e2edemo\n\ngo 1.25\n"), 0644); err != nil {
		t.Fatal(err)
	}

	invSrc := `package inventory

import "errors"

func CheckStock(sku string) error {
	if sku == "out-of-stock" {
		return errors.New("sku out of stock")
	}
	return nil
}

func Reserve(sku string) error {
	if err := CheckStock(sku); err != nil {
		return err
	}
	return nil
}
`
	if err := os.WriteFile(filepath.Join(svcDir, "stock.go"), []byte(invSrc), 0644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"fmt"
	"net/http"
	"os"

	"e2edemo/inventory"
)

func checkoutHandler(w http.ResponseWriter, r *http.Request) {
	sku := r.URL.Query().Get("sku")
	if err := inventory.Reserve(sku); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	fmt.Fprint(w, "reserved")
}

func main() {
	http.HandleFunc("/checkout", checkoutHandler)
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Build with `gococo build --flow --flow-pkg=e2edemo`
	appBin := filepath.Join(tmpDir, "e2eapp")
	buildApp := exec.Command(gococoBin, "build",
		"--runtime-dir", repoRoot,
		"--flow",
		"--flow-pkg=e2edemo",
		"-o", appBin, ".",
	)
	buildApp.Dir = projDir
	if out, err := buildApp.CombinedOutput(); err != nil {
		t.Fatalf("gococo build --flow failed: %v\n%s", err, string(out))
	}

	// 4. Start app and CentralServer
	appPort := freePort(t)
	agentPort := freePort(t)
	cmd := exec.Command(appBin)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", appPort),
		fmt.Sprintf("GOCOCO_PORT=%d", agentPort),
		"GOCOCO_HOST=127.0.0.1",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start e2eapp: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	agentURL := fmt.Sprintf("http://127.0.0.1:%d/gococo", agentPort)
	ready := false
	for i := 0; i < 60; i++ {
		resp, err := http.Get(agentURL + "/health")
		if err == nil && resp.StatusCode == http.StatusOK {
			resp.Body.Close()
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("agent did not become healthy")
	}

	centralHTTP := server.NewHTTPServer()
	centralHTTP.GetCentralServer().RegisterService("checkout-svc", agentURL)
	centralTS := httptest.NewServer(centralHTTP.Handler())
	defer centralTS.Close()

	// 5. Open live SSE stream filtered to test_id=tc-fail BEFORE sending requests
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, agentURL+"/flow/stream?test_id=tc-fail", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan flow.Event, 32)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				var ev flow.Event
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err == nil {
					sseEvents <- ev
				}
			}
		}
	}()
	// Give SSE handler a brief moment to register subscription
	time.Sleep(50 * time.Millisecond)

	// 6. Execute two isolated E2E test cases: tc-pass and tc-fail
	reqPass, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/checkout?sku=book-1", appPort), nil)
	reqPass.Header.Set("X-Test-ID", "tc-pass")
	respPass, err := http.DefaultClient.Do(reqPass)
	if err != nil {
		t.Fatalf("tc-pass request failed: %v", err)
	}
	respPass.Body.Close()
	if respPass.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for tc-pass, got %d", respPass.StatusCode)
	}

	reqFail, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/checkout?sku=out-of-stock", appPort), nil)
	reqFail.Header.Set("X-Test-ID", "tc-fail")
	respFail, err := http.DefaultClient.Do(reqFail)
	if err != nil {
		t.Fatalf("tc-fail request failed: %v", err)
	}
	respFail.Body.Close()
	if respFail.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for tc-fail, got %d", respFail.StatusCode)
	}

	// 7. Verify SSE received real-time error event for tc-fail (and NO events for tc-pass)
	gotSSEError := false
	timeout := time.After(2 * time.Second)
	for !gotSSEError {
		select {
		case ev := <-sseEvents:
			if ev.TestID != "tc-fail" {
				t.Fatalf("SSE filter leaked event with test_id=%q", ev.TestID)
			}
			if ev.Type == "error" && ev.CalleeName == "e2edemo/inventory.CheckStock" {
				gotSSEError = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for SSE error event from CheckStock")
		}
	}
	sseCancel()

	// 8. Verify Agent /gococo/flow/summary isolation for tc-pass vs tc-fail
	passSumResp, err := http.Get(agentURL + "/flow/summary?test_id=tc-pass")
	if err != nil {
		t.Fatalf("GET /flow/summary?test_id=tc-pass failed: %v", err)
	}
	var passSummary flow.Summary
	_ = json.NewDecoder(passSumResp.Body).Decode(&passSummary)
	passSumResp.Body.Close()
	if passSummary.FirstError != nil {
		t.Fatalf("expected no error for tc-pass, got %+v", passSummary.FirstError)
	}
	if len(passSummary.Edges) == 0 {
		t.Fatalf("expected non-empty call edges for tc-pass")
	}

	failTextResp, err := http.Get(agentURL + "/flow/summary?test_id=tc-fail&format=text")
	if err != nil {
		t.Fatalf("GET /flow/summary?test_id=tc-fail&format=text failed: %v", err)
	}
	failTextBytes, _ := io.ReadAll(failTextResp.Body)
	failTextResp.Body.Close()
	t.Logf("AI Compact Diagnostic Text (tc-fail):\n%s", string(failTextBytes))
	if !strings.Contains(string(failTextBytes), `FirstError: e2edemo/inventory.CheckStock -> "sku out of stock"`) {
		t.Fatalf("expected CheckStock as FirstError in compact text:\n%s", string(failTextBytes))
	}

	// 9. Verify CentralServer /api/flow/summary cross-service aggregation & TestImpact map
	aggResp, err := http.Get(centralTS.URL + "/api/flow/summary")
	if err != nil {
		t.Fatalf("GET /api/flow/summary failed: %v", err)
	}
	var agg server.AggregatedFlowSummary
	if err := json.NewDecoder(aggResp.Body).Decode(&agg); err != nil {
		t.Fatalf("decode /api/flow/summary failed: %v", err)
	}
	aggResp.Body.Close()

	if agg.FirstError == nil || agg.FirstError.Service != "checkout-svc" || agg.FirstError.Event.FuncName != "e2edemo/inventory.CheckStock" {
		t.Fatalf("unexpected aggregated FirstError: %+v", agg.FirstError)
	}
	if len(agg.TestImpact["tc-pass"]) == 0 || len(agg.TestImpact["tc-fail"]) == 0 {
		t.Fatalf("expected test_impact entries for both tc-pass and tc-fail, got %+v", agg.TestImpact)
	}
	t.Logf("Aggregated TestImpact map: %+v", agg.TestImpact)

	// 10. Verify dynamic toggle (disable -> clear -> request -> stays empty)
	toggleOff, _ := http.Post(agentURL+"/flow/toggle", "application/json", bytes.NewBufferString(`{"enabled":false}`))
	toggleOff.Body.Close()
	clearResp, _ := http.Post(centralTS.URL+"/api/flow/clear", "application/json", nil)
	clearResp.Body.Close()

	reqIgnored, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/checkout?sku=book-2", appPort), nil)
	reqIgnored.Header.Set("X-Test-ID", "tc-disabled")
	respIgn, _ := http.DefaultClient.Do(reqIgnored)
	respIgn.Body.Close()

	afterResp, _ := http.Get(agentURL + "/flow?test_id=tc-disabled")
	var afterSnap flow.Snapshot
	_ = json.NewDecoder(afterResp.Body).Decode(&afterSnap)
	afterResp.Body.Close()
	if len(afterSnap.Edges) != 0 {
		t.Fatalf("expected 0 edges when flow toggled off, got %d", len(afterSnap.Edges))
	}
}
