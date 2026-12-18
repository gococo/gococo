package analyze

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnalyzeSSEAndCoverageTracingBlindFindings(t *testing.T) {
	tmp := t.TempDir()

	sseFile := filepath.Join(tmp, "events.sse")
	sseData := `: connected
event: batch
data: [{"seq":1,"type":"enter","test_id":"tr-1","callee_name":"app/dql.Search"},{"seq":2,"type":"error","test_id":"tr-1","callee_name":"app/dql.Search","error":"child stream 0 Recv failed: child stream 0 Recv failed: boom"},{"seq":3,"type":"error","test_id":"","callee_name":"app/conn.KeepActive","error":"no identifier found in metadata"}]
`
	if err := os.WriteFile(sseFile, []byte(sseData), 0644); err != nil {
		t.Fatal(err)
	}

	covFile := filepath.Join(tmp, "cov.txt")
	covData := `mode: atomic
app/dql/search.go:1.1,50.2 100 1
app/dql/search.go:51.1,200.2 500 0
app/ddl/snapshot.go:1.1,90.2 120 0
app/ddl/mock_cache.go:1.1,90.2 120 0
`
	if err := os.WriteFile(covFile, []byte(covData), 0644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(Options{
		SSEPath: sseFile,
		CovPath: covFile,
		TopN:    10,
	})
	if err != nil {
		t.Fatalf("analyze.Run failed: %v", err)
	}

	if rep.TotalEvents != 3 || rep.ForegroundEvents != 2 || rep.BackgroundEvents != 1 {
		t.Fatalf("unexpected event counts: %+v", rep)
	}
	if len(rep.DoubleWrappedErrs) != 1 || rep.DoubleWrappedErrs[0].FuncName != "app/dql.Search" {
		t.Fatalf("expected double-wrapped error detected, got %+v", rep.DoubleWrappedErrs)
	}
	if len(rep.ZeroCoverageFiles) != 1 || rep.ZeroCoverageFiles[0].File != "app/ddl/snapshot.go" {
		t.Fatalf("expected only snapshot.go (mock_cache.go excluded) in zero coverage, got %+v", rep.ZeroCoverageFiles)
	}
	if len(rep.HitButBailedFiles) != 1 || rep.HitButBailedFiles[0].File != "app/dql/search.go" {
		t.Fatalf("expected search.go in hit-but-bailed (<25%%), got %+v", rep.HitButBailedFiles)
	}

	md := RenderMarkdown(rep)
	if !strings.Contains(md, "Suspected Error Double-Wrapping Bugs") || !strings.Contains(md, "Hit-but-Bailed Files") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}
}
