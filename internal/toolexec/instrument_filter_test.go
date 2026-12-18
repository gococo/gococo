package toolexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstrumentMinFuncLinesAndContextProbe(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "rpc.go")
	src := `package rpc

import (
	"context"
	"errors"
)

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func HandleSearch(ctx context.Context, query string) error {
	if len(query) == 0 {
		return errors.New("empty query")
	}
	if !isAlpha(query[0]) {
		return errors.New("invalid prefix")
	}
	return nil
}
`
	if err := os.WriteFile(srcFile, []byte(src), 0644); err != nil {
		t.Fatal(err)
	}

	outPath, pkgName, metas, modified, err := InstrumentFileForFlow(srcFile, "demo/rpc", tmpDir, 5)
	if err != nil {
		t.Fatalf("InstrumentFileForFlow failed: %v", err)
	}
	if !modified || pkgName != "rpc" {
		t.Fatalf("expected modified=true pkgName=rpc, got %v %q", modified, pkgName)
	}

	// Only HandleSearch (>=5 lines) should be instrumented; tiny 3-line isAlpha must be skipped!
	if len(metas) != 1 || metas[0].Name != "HandleSearch" {
		t.Fatalf("expected only HandleSearch instrumented with minFuncLines=5, got %+v", metas)
	}

	outBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	outStr := string(outBytes)
	if !strings.Contains(outStr, "__gococo_flow.BindTestIDFromContext(ctx)") {
		t.Fatalf("expected BindTestIDFromContext(ctx) probe in instrumented file:\n%s", outStr)
	}
	if !strings.Contains(outStr, "__gococo_flow.CheckError(") {
		t.Fatalf("expected CheckError probe in HandleSearch:\n%s", outStr)
	}
}
