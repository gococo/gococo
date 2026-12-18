package toolexec

import (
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

	"github.com/gococo/gococo/flow"
)

func TestE2EDynamicFlowInstrumentation(t *testing.T) {
	repoRoot := DefaultRuntimeDir()
	tmpDir := t.TempDir()

	// 1. Build gococo CLI
	gococoBin := filepath.Join(tmpDir, "gococo")
	buildCLI := exec.Command("go", "build", "-o", gococoBin, "./cmd/gococo")
	buildCLI.Dir = repoRoot
	if out, err := buildCLI.CombinedOutput(); err != nil {
		t.Fatalf("failed to build gococo CLI: %v\n%s", err, string(out))
	}

	// 2. Create a multi-package external project (main + biz) with interface dispatch,
	// goroutine spawn, and err != nil return. ZERO gococo imports in its code!
	projDir := filepath.Join(tmpDir, "flowdemo")
	bizDir := filepath.Join(projDir, "biz")
	if err := os.MkdirAll(bizDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module flowdemo\n\ngo 1.25\n"), 0644); err != nil {
		t.Fatal(err)
	}

	bizSrc := `package biz

import (
	"errors"
	"sync"
)

type Validator interface {
	Validate(amount int) error
}

type OrderValidator struct{}

func (v *OrderValidator) Validate(amount int) error {
	if amount <= 0 {
		return errors.New("amount must be positive")
	}
	return nil
}

func AuditAsync() {
	// simulated background audit
	_ = 1 + 1
}

func ProcessOrder(v Validator, amount int) error {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		AuditAsync()
	}()
	err := v.Validate(amount)
	wg.Wait()
	if err != nil {
		return err
	}
	return nil
}
`
	if err := os.WriteFile(filepath.Join(bizDir, "order.go"), []byte(bizSrc), 0644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"

	"flowdemo/biz"
)

func handleOrder(w http.ResponseWriter, r *http.Request) {
	amt, _ := strconv.Atoi(r.URL.Query().Get("amount"))
	v := &biz.OrderValidator{}
	if err := biz.ProcessOrder(v, amt); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fmt.Fprint(w, "ok")
}

func main() {
	http.HandleFunc("/order", handleOrder)
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Build with `gococo build --flow --flow-pkg=flowdemo`
	appBin := filepath.Join(tmpDir, "flowapp")
	buildApp := exec.Command(gococoBin, "build",
		"--runtime-dir", repoRoot,
		"--flow",
		"--flow-pkg=flowdemo",
		"-o", appBin, ".",
	)
	buildApp.Dir = projDir
	if out, err := buildApp.CombinedOutput(); err != nil {
		t.Fatalf("gococo build --flow failed: %v\n%s", err, string(out))
	}

	// 4. Start app and trigger failing order request
	appPort := freePort(t)
	agentPort := freePort(t)
	cmd := exec.Command(appBin)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", appPort),
		fmt.Sprintf("GOCOCO_PORT=%d", agentPort),
		"GOCOCO_HOST=127.0.0.1",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start flowapp: %v", err)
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

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/order?amount=-5", appPort))
	if err != nil {
		t.Fatalf("GET /order failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "amount must be positive") {
		t.Fatalf("unexpected /order response: %d %q", resp.StatusCode, string(body))
	}

	// 5. Fetch dynamic execution flow snapshot from /gococo/flow
	flowResp, err := http.Get(agentURL + "/flow")
	if err != nil {
		t.Fatalf("GET /gococo/flow failed: %v", err)
	}
	defer flowResp.Body.Close()
	var snap flow.Snapshot
	if err := json.NewDecoder(flowResp.Body).Decode(&snap); err != nil {
		t.Fatalf("failed to decode flow snapshot: %v", err)
	}

	// Verify edges:
	// - main.handleOrder -> flowdemo/biz.ProcessOrder
	// - flowdemo/biz.ProcessOrder -> flowdemo/biz.(*OrderValidator).Validate (interface dispatch!)
	// - async edge from ProcessOrder -> func$1 -> AuditAsync
	hasHandleToProcess := false
	hasInterfaceDispatch := false
	hasAsyncEdge := false
	hasAuditCall := false

	for _, e := range snap.Edges {
		t.Logf("edge: %s -> %s (async=%v count=%d)", e.CallerName, e.CalleeName, e.Async, e.Count)
		if e.CallerName == "main.handleOrder" && e.CalleeName == "flowdemo/biz.ProcessOrder" {
			hasHandleToProcess = true
		}
		if e.CallerName == "flowdemo/biz.ProcessOrder" && e.CalleeName == "flowdemo/biz.(*OrderValidator).Validate" {
			hasInterfaceDispatch = true
		}
		if e.CallerName == "flowdemo/biz.ProcessOrder" && e.Async {
			hasAsyncEdge = true
		}
		if e.CalleeName == "flowdemo/biz.AuditAsync" {
			hasAuditCall = true
		}
	}

	if !hasHandleToProcess {
		t.Fatalf("missing edge main.handleOrder -> flowdemo/biz.ProcessOrder")
	}
	if !hasInterfaceDispatch {
		t.Fatalf("missing interface dispatch edge ProcessOrder -> (*OrderValidator).Validate")
	}
	if !hasAsyncEdge || !hasAuditCall {
		t.Fatalf("missing async goroutine edge or AuditAsync call (async=%v, audit=%v)", hasAsyncEdge, hasAuditCall)
	}

	// Verify err != nil capture in Validate (first error origin!)
	foundValidateErr := false
	for _, er := range snap.Errors {
		t.Logf("error: %s -> %q", er.FuncName, er.Error)
		if er.FuncName == "flowdemo/biz.(*OrderValidator).Validate" && er.Error == "amount must be positive" {
			foundValidateErr = true
		}
	}
	if !foundValidateErr {
		t.Fatalf("expected error capture in (*OrderValidator).Validate, got %+v", snap.Errors)
	}
}
