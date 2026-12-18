package toolexec

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gococo/gococo/server"
)

func TestParseToolArgs(t *testing.T) {
	args := []string{"-o", "/tmp/pkg.a", "-p", "main", "-importcfg", "/tmp/importcfg", "main.go", "util.go"}
	parsed := ParseToolArgs(args)
	if parsed.PkgPath != "main" {
		t.Fatalf("expected PkgPath=main, got %q", parsed.PkgPath)
	}
	if parsed.ImportCfgPath != "/tmp/importcfg" || parsed.ImportCfgIdx != 5 || parsed.ImportCfgEq {
		t.Fatalf("unexpected importcfg parse: %+v", parsed)
	}
	if len(parsed.GoFiles) != 2 {
		t.Fatalf("expected 2 go files, got %v", parsed.GoFiles)
	}

	ver := ParseToolArgs([]string{"-V=full"})
	if !ver.IsVersion {
		t.Fatalf("expected IsVersion=true")
	}
}

func TestAugmentImportCfgPreservesExisting(t *testing.T) {
	tmp := t.TempDir()
	orig := filepath.Join(tmp, "orig.importcfg")
	out := filepath.Join(tmp, "out.importcfg")

	origContent := "# import config\npackagefile fmt=/orig/fmt.a\n"
	if err := os.WriteFile(orig, []byte(origContent), 0644); err != nil {
		t.Fatal(err)
	}

	extra := map[string]string{
		"fmt":                     "/override/should-not-replace.a",
		"github.com/gococo/gococo": "/gococo/gococo.a",
	}
	if err := AugmentImportCfg(orig, extra, out); err != nil {
		t.Fatalf("AugmentImportCfg failed: %v", err)
	}

	gotBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.Contains(got, "packagefile fmt=/orig/fmt.a") {
		t.Fatalf("original fmt entry lost:\n%s", got)
	}
	if strings.Contains(got, "/override/should-not-replace.a") {
		t.Fatalf("existing entry should not be overwritten:\n%s", got)
	}
	if !strings.Contains(got, "packagefile github.com/gococo/gococo=/gococo/gococo.a") {
		t.Fatalf("expected gococo entry appended:\n%s", got)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestE2EZeroIntrusionBuildWithEmbed(t *testing.T) {
	repoRoot := DefaultRuntimeDir()
	tmpDir := t.TempDir()

	// 1. Build the gococo CLI binary
	gococoBin := filepath.Join(tmpDir, "gococo")
	buildCLI := exec.Command("go", "build", "-o", gococoBin, "./cmd/gococo")
	buildCLI.Dir = repoRoot
	if out, err := buildCLI.CombinedOutput(); err != nil {
		t.Fatalf("failed to build gococo CLI: %v\n%s", err, string(out))
	}

	// 2. Create a completely untouched Go project (NO gococo import, WITH //go:embed)
	projDir := filepath.Join(tmpDir, "cleanproj")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	origGoMod := "module cleanproj\n\ngo 1.25\n"
	if err := os.WriteFile(filepath.Join(projDir, "go.mod"), []byte(origGoMod), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "hello.txt"), []byte("embedded-ok"), 0644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

import (
	_ "embed"
	"fmt"
	"net/http"
	"os"
)

//go:embed hello.txt
var greeting string

func greet(name string) string {
	if name == "" {
		return greeting
	}
	return greeting + ":" + name
}

func main() {
	http.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, greet(r.URL.Query().Get("name")))
	})
	_ = http.ListenAndServe(os.Getenv("APP_ADDR"), nil)
}
`
	if err := os.WriteFile(filepath.Join(projDir, "main.go"), []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Build using `gococo build` (zero code changes!)
	appBin := filepath.Join(tmpDir, "cleanapp")
	buildApp := exec.Command(gococoBin, "build", "--runtime-dir", repoRoot, "-o", appBin, ".")
	buildApp.Dir = projDir
	if out, err := buildApp.CombinedOutput(); err != nil {
		t.Fatalf("gococo build failed: %v\n%s", err, string(out))
	}

	// 4. Verify go.mod was NOT modified
	afterGoMod, err := os.ReadFile(filepath.Join(projDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterGoMod) != origGoMod {
		t.Fatalf("go.mod was polluted:\n%s", string(afterGoMod))
	}

	// 5. Run the instrumented binary and verify both //go:embed and injected gococo agent!
	appPort := freePort(t)
	agentPort := freePort(t)
	cmd := exec.Command(appBin)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("APP_ADDR=127.0.0.1:%d", appPort),
		fmt.Sprintf("GOCOCO_PORT=%d", agentPort),
		"GOCOCO_HOST=127.0.0.1",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start cleanapp: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	agentURL := fmt.Sprintf("http://127.0.0.1:%d/gococo", agentPort)
	appURL := fmt.Sprintf("http://127.0.0.1:%d/hello?name=gococo", appPort)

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
		t.Fatalf("injected gococo agent did not become healthy at %s", agentURL)
	}

	// Verify //go:embed works
	resp, err := http.Get(appURL)
	if err != nil {
		t.Fatalf("GET /hello failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "embedded-ok:gococo" {
		t.Fatalf("expected embedded-ok:gococo, got %q", string(body))
	}

	// Pull coverage via CentralServer & verify with `go tool cover -func`
	cs := server.NewCentralServer()
	cs.RegisterService("cleanproj", agentURL)
	allCov, err := cs.CollectAllCoverage()
	if err != nil {
		t.Fatalf("CollectAllCoverage failed: %v", err)
	}
	merged, err := server.MergeCoverageProfiles(allCov)
	if err != nil {
		t.Fatalf("MergeCoverageProfiles failed: %v", err)
	}
	covFile := filepath.Join(tmpDir, "cov.txt")
	if err := os.WriteFile(covFile, []byte(merged), 0644); err != nil {
		t.Fatal(err)
	}
	coverCmd := exec.Command("go", "tool", "cover", "-func="+covFile)
	coverCmd.Dir = projDir
	coverOut, err := coverCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go tool cover -func failed: %v\n%s", err, string(coverOut))
	}
	if !strings.Contains(string(coverOut), "greet") {
		t.Fatalf("expected greet in cover output:\n%s", string(coverOut))
	}
	t.Logf("Zero-intrusion coverage output:\n%s", string(coverOut))

	// 6. Second build should hit Go build cache and succeed fast
	t0 := time.Now()
	rebuild := exec.Command(gococoBin, "build", "--runtime-dir", repoRoot, "-o", appBin, ".")
	rebuild.Dir = projDir
	if out, err := rebuild.CombinedOutput(); err != nil {
		t.Fatalf("second gococo build failed: %v\n%s", err, string(out))
	}
	t.Logf("Cached second build completed in %v", time.Since(t0))
}
