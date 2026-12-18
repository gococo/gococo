package flow

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// TestIDHeader is the HTTP header used to isolate execution flow per E2E test case.
const TestIDHeader = "X-Test-ID"

// Summary is a compact, LLM/AI-Agent-friendly diagnostic view of an execution flow snapshot.
type Summary struct {
	TestID        string       `json:"test_id,omitempty"`
	ExecutedFuncs []string     `json:"executed_funcs"`
	Edges         []Edge       `json:"edges"`
	FirstError    *ErrorEvent  `json:"first_error,omitempty"`
	Errors        []ErrorEvent `json:"errors,omitempty"`
	Mermaid       string       `json:"mermaid"`
	CompactText   string       `json:"compact_text"`
}

// HTTPMiddleware wraps an http.Handler to bind the X-Test-ID header to the request goroutine.
func HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tid := r.Header.Get(TestIDHeader); tid != "" {
			restore := SetTestID(tid)
			defer restore()
		}
		next.ServeHTTP(w, r)
	})
}

// BuildSummary converts a Snapshot into a compact Summary optimized for AI Agent diagnosis
// and human visualization (Mermaid + concise text).
func BuildSummary(snap *Snapshot) *Summary {
	if snap == nil {
		return &Summary{}
	}

	funcSet := make(map[string]struct{})
	for _, e := range snap.Edges {
		if e.CallerName != "" && e.CallerName != "<root>" {
			funcSet[e.CallerName] = struct{}{}
		}
		if e.CalleeName != "" {
			funcSet[e.CalleeName] = struct{}{}
		}
	}
	executed := make([]string, 0, len(funcSet))
	for fn := range funcSet {
		executed = append(executed, fn)
	}
	sort.Strings(executed)

	var firstErr *ErrorEvent
	if len(snap.Errors) > 0 {
		cp := snap.Errors[0]
		firstErr = &cp
	}

	return &Summary{
		TestID:        snap.TestID,
		ExecutedFuncs: executed,
		Edges:         snap.Edges,
		FirstError:    firstErr,
		Errors:        snap.Errors,
		Mermaid:       RenderMermaid(snap.Edges),
		CompactText:   RenderCompactText(snap.TestID, snap.Edges, firstErr),
	}
}

// RenderMermaid generates a Mermaid flowchart TD representing the dynamic call edges.
func RenderMermaid(edges []Edge) string {
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	if len(edges) == 0 {
		b.WriteString("    empty[\"No calls recorded\"]\n")
		return b.String()
	}

	nodeIDs := make(map[string]string)
	getNode := func(name string) string {
		if name == "" {
			name = "<root>"
		}
		if id, ok := nodeIDs[name]; ok {
			return id
		}
		id := fmt.Sprintf("N%d", len(nodeIDs)+1)
		nodeIDs[name] = id
		escaped := strings.ReplaceAll(name, "\"", "'")
		fmt.Fprintf(&b, "    %s[\"%s\"]\n", id, escaped)
		return id
	}

	for _, e := range edges {
		from := getNode(e.CallerName)
		to := getNode(e.CalleeName)
		arrow := "-->"
		label := fmt.Sprintf("x%d", e.Count)
		if e.Async {
			arrow = "-.->"
			label = fmt.Sprintf("go x%d", e.Count)
		}
		fmt.Fprintf(&b, "    %s %s|%s| %s\n", from, arrow, label, to)
	}
	return b.String()
}

// RenderCompactText produces a low-token plain-text diagnostic summary for AI Agents.
func RenderCompactText(testID string, edges []Edge, firstErr *ErrorEvent) string {
	var b strings.Builder
	if testID != "" {
		fmt.Fprintf(&b, "TestID: %s\n", testID)
	}
	if firstErr != nil {
		fmt.Fprintf(&b, "FirstError: %s -> %q\n", firstErr.FuncName, firstErr.Error)
	}
	b.WriteString("CallGraph:\n")
	for _, e := range edges {
		kind := "->"
		if e.Async {
			kind = "-[go]->"
		}
		fmt.Fprintf(&b, "  %s %s %s (count=%d, max=%dus)\n",
			e.CallerName, kind, e.CalleeName, e.Count, e.MaxNs/1000)
	}
	return b.String()
}
