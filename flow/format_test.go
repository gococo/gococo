package flow

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildSummaryAndMermaid(t *testing.T) {
	snap := &Snapshot{
		Enabled: true,
		TestID:  "tc-42",
		Edges: []Edge{
			{TestID: "tc-42", CallerID: 1, CallerName: "main.handle", CalleeID: 2, CalleeName: "biz.Pay", Count: 2, MaxNs: 500000},
			{TestID: "tc-42", CallerID: 2, CallerName: "biz.Pay", CalleeID: 3, CalleeName: "biz.Notify", Async: true, Count: 1, MaxNs: 100000},
		},
		Errors: []ErrorEvent{
			{TestID: "tc-42", FuncID: 2, FuncName: "biz.Pay", Error: "insufficient balance"},
		},
	}

	s := BuildSummary(snap)
	if s.FirstError == nil || s.FirstError.FuncName != "biz.Pay" {
		t.Fatalf("expected FirstError in biz.Pay, got %+v", s.FirstError)
	}
	if len(s.ExecutedFuncs) != 3 {
		t.Fatalf("expected 3 executed funcs, got %v", s.ExecutedFuncs)
	}
	if !strings.Contains(s.Mermaid, "flowchart TD") || !strings.Contains(s.Mermaid, "-.->|go x1|") {
		t.Fatalf("unexpected mermaid:\n%s", s.Mermaid)
	}
	if !strings.Contains(s.CompactText, `FirstError: biz.Pay -> "insufficient balance"`) {
		t.Fatalf("unexpected compact text:\n%s", s.CompactText)
	}
}

func TestHTTPMiddlewareTestID(t *testing.T) {
	var seen string
	h := HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = CurrentTestID()
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(TestIDHeader, "tc-mw-1")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if seen != "tc-mw-1" {
		t.Fatalf("expected CurrentTestID=tc-mw-1 inside handler, got %q", seen)
	}
	if after := CurrentTestID(); after != "" {
		t.Fatalf("expected TestID restored after handler, got %q", after)
	}
}
