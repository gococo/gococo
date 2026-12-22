//go:build linux && cgo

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

	"github.com/gococo/gococo/agent"
)

// TestE2ENativeCGOCoverageDumpAndReset verifies online C/C++ coverage collection and reset
// without killing the target process:
//  1. Compiles a real C shared library (libcalc.so) with `gcc --coverage -fprofile-update=atomic`
//  2. Compiles a clean Go HTTP service linking libcalc.so via `gococo build --native-cov=gcov`
//  3. Sends an HTTP request hitting the positive C branch -> calls GET /gococo/native ->
//     verifies `gcov` reports the positive branch covered and negative branch uncovered (#####)
//  4. Calls POST /gococo/clear -> verifies C counters reset to 0 online without restarting!
func TestE2ENativeCGOCoverageDumpAndReset(t *testing.T) {
	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("gcc not installed")
	}
	if _, err := exec.LookPath("gcov"); err != nil {
		t.Skip("gcov not installed")
	}

	repoRoot := DefaultRuntimeDir()
	tmpDir := t.TempDir()

	// 1. Build static gococo CLI (also verifies CGO_ENABLED=0 build of gococo CLI stays unbroken!)
	gococoBin := filepath.Join(tmpDir, "gococo")
	buildCLI := exec.Command("go", "build", "-o", gococoBin, "./cmd/gococo")
	buildCLI.Dir = repoRoot
	buildCLI.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCLI.CombinedOutput(); err != nil {
		t.Fatalf("failed to build static gococo CLI: %v\n%s", err, string(out))
	}

	// 2. Build a real C shared library (libcalc.so) with GCC gcov instrumentation
	clibDir := filepath.Join(tmpDir, "clib")
	if err := os.MkdirAll(clibDir, 0755); err != nil {
		t.Fatal(err)
	}
	cHeader := `int calc_branch(int x);`
	cSource := `int calc_branch(int x) {
    if (x > 0) {
        return x * 2;
    }
    return -x;
}
`
	if err := os.WriteFile(filepath.Join(clibDir, "calc.h"), []byte(cHeader), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clibDir, "calc.c"), []byte(cSource), 0644); err != nil {
		t.Fatal(err)
	}

	gccCmd := exec.Command("gcc", "--coverage", "-fprofile-update=atomic", "-shared", "-fPIC",
		"-Wl,-u,__gcov_dump", "-Wl,-u,__gcov_reset", "-o", "libcalc.so", "calc.c")
	gccCmd.Dir = clibDir
	if out, err := gccCmd.CombinedOutput(); err != nil {
		t.Fatalf("gcc build libcalc.so failed: %v\n%s", err, string(out))
	}

	// 3. Create a clean Go HTTP service linking libcalc.so (ZERO gococo imports!)
	projDir := filepath.Join(tmpDir, "nativeproj")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module nativeproj\n\ngo 1.25\n"), 0644); err != nil {
		t.Fatal(err)
	}

	mainSrc := fmt.Sprintf(`package main

/*
#cgo CFLAGS: -I%s
#cgo LDFLAGS: -L%s -lcalc -Wl,-rpath,%s
#include "calc.h"
*/
import "C"

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
)

func handleCalc(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("x"))
	res := int(C.calc_branch(C.int(n)))
	fmt.Fprintf(w, "%%d", res)
}

func main() {
	http.HandleFunc("/calc", handleCalc)
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`, clibDir, clibDir, clibDir)

	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}

	// 4. Build with `gococo build --native-cov=gcov`
	appBin := filepath.Join(tmpDir, "nativeapp")
	buildApp := exec.Command(gococoBin, "build",
		"--runtime-dir", repoRoot,
		"--native-cov=gcov",
		"-o", appBin, ".",
	)
	buildApp.Dir = projDir
	if out, err := buildApp.CombinedOutput(); err != nil {
		t.Fatalf("gococo build --native-cov=gcov failed: %v\n%s", err, string(out))
	}

	// 5. Run the instrumented Go+C service
	appPort := freePort(t)
	agentPort := freePort(t)
	cmd := exec.Command(appBin)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", appPort),
		fmt.Sprintf("GOCOCO_PORT=%d", agentPort),
		"GOCOCO_HOST=127.0.0.1",
		"GOCOCO_NATIVE_COV_DIR="+clibDir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start nativeapp: %v", err)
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

	// 6. Trigger positive C branch (x=21 -> 42)
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/calc?x=21", appPort))
	if err != nil {
		t.Fatalf("GET /calc failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "42" {
		t.Fatalf("expected 42 from C calc_branch(21), got %q", string(body))
	}

	// 7. Online dump via GET /gococo/native (process is STILL RUNNING!)
	natResp, err := http.Get(agentURL + "/native")
	if err != nil {
		t.Fatalf("GET /gococo/native failed: %v", err)
	}
	var natData agent.NativeCoverageData
	if err := json.NewDecoder(natResp.Body).Decode(&natData); err != nil {
		t.Fatalf("decode /gococo/native failed: %v", err)
	}
	natResp.Body.Close()

	if !natData.Available || natData.DumpedCount < 1 {
		t.Fatalf("expected native gcov dump available, got %+v", natData)
	}
	if len(natData.Files) == 0 {
		t.Fatalf("expected .gcda files collected from %s, got none", clibDir)
	}
	t.Logf("Online native dump: backends=%v dumpedCount=%d files=%d", natData.Backends, natData.DumpedCount, len(natData.Files))

	// Run `gcov` on clibDir to verify exact line hits in calc.c!
	gcovCmd := exec.Command("gcov", "libcalc.so-calc.gcno")
	gcovCmd.Dir = clibDir
	gcovOut, err := gcovCmd.CombinedOutput()
	if err != nil {
		// Some GCC versions name it calc.gcno
		gcovCmd2 := exec.Command("gcov", "calc.c")
		gcovCmd2.Dir = clibDir
		gcovOut, err = gcovCmd2.CombinedOutput()
		if err != nil {
			t.Fatalf("gcov failed: %v\n%s", err, string(gcovOut))
		}
	}
	t.Logf("gcov output (after x=21):\n%s", string(gcovOut))
	gcovFile, err := os.ReadFile(filepath.Join(clibDir, "calc.c.gcov"))
	if err != nil {
		t.Fatalf("failed to read calc.c.gcov: %v", err)
	}
	t.Logf("calc.c.gcov:\n%s", string(gcovFile))
	if !strings.Contains(string(gcovFile), "1:    3:        return x * 2;") || !strings.Contains(string(gcovFile), "#####:    5:    return -x;") {
		t.Fatalf("expected positive branch=1 and negative branch=##### in calc.c.gcov:\n%s", string(gcovFile))
	}

	// 8. Clear BOTH Go + Native counters online via POST /gococo/clear
	clearResp, err := http.Post(agentURL+"/clear", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /gococo/clear failed: %v", err)
	}
	clearBody, _ := io.ReadAll(clearResp.Body)
	clearResp.Body.Close()
	t.Logf("POST /gococo/clear response: %s", string(clearBody))
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on clear, got %d", clearResp.StatusCode)
	}

	// Remove old .gcda, dump again without calling /calc, verify counters are now 0!
	matches, _ := filepath.Glob(filepath.Join(clibDir, "*.gcda"))
	for _, m := range matches {
		_ = os.Remove(m)
	}
	natResp2, err := http.Get(agentURL + "/native")
	if err != nil {
		t.Fatalf("second GET /gococo/native failed: %v", err)
	}
	natResp2.Body.Close()

	gcovReset := exec.Command("gcov", "libcalc.so-calc.gcno")
	gcovReset.Dir = clibDir
	if _, err := gcovReset.CombinedOutput(); err != nil {
		gcovReset2 := exec.Command("gcov", "calc.c")
		gcovReset2.Dir = clibDir
		_, _ = gcovReset2.CombinedOutput()
	}
	gcovFile2, err := os.ReadFile(filepath.Join(clibDir, "calc.c.gcov"))
	if err != nil {
		t.Fatalf("failed to read calc.c.gcov after reset: %v", err)
	}
	if !strings.Contains(string(gcovFile2), "#####:    3:        return x * 2;") {
		t.Fatalf("expected C positive branch reset to ##### after online clear:\n%s", string(gcovFile2))
	}
}
