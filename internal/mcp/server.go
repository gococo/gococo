package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gococo/gococo/flow"
	"github.com/gococo/gococo/server"
)

const (
	ProtocolVersion = "2024-11-05"
	ServerName      = "gococo-mcp"
	ServerVersion   = "0.2.0"
)

// Server implements a zero-dependency MCP (Model Context Protocol) JSON-RPC 2.0 server over stdio.
type Server struct {
	centralURL string
	httpClient *http.Client
}

// NewServer creates a new MCP server backed by a gococo CentralServer at centralURL.
func NewServer(centralURL string) *Server {
	return &Server{
		centralURL: strings.TrimRight(centralURL, "/"),
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Serve processes newline-delimited JSON-RPC 2.0 MCP requests from r and writes responses to w.
func (s *Server) Serve(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	// Support large payloads up to 4MB.
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}

		// Notifications (no ID) must not receive a response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.handleRequest(&req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handleRequest(req *rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]interface{}{
					"name":    ServerName,
					"version": ServerVersion,
				},
			},
		}
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]interface{}{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"tools": s.listTools(),
			},
		}
	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		res := s.callTool(params.Name, params.Arguments)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) listTools() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "list_services",
			Description: "List all microservices registered with gococo-server.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "get_flow_summary",
			Description: "Get dynamic execution flow summary (call graph, first error origin, Mermaid diagram) for a specific X-Test-ID or all traffic.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"test_id": map[string]interface{}{
						"type":        "string",
						"description": "Optional X-Test-ID to isolate a single E2E test case.",
					},
					"format": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"text", "mermaid", "json"},
						"description": "Output format (default: text).",
					},
				},
			},
		},
		{
			Name:        "get_coverage_report",
			Description: "Fetch merged coverage profile from gococo-server and summarize coverage rate plus uncovered blocks.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"work_dir": map[string]interface{}{
						"type":        "string",
						"description": "Optional Go module directory for running `go tool cover -func`.",
					},
				},
			},
		},
		{
			Name:        "find_impacted_tests",
			Description: "Find E2E test_ids that executed a given function or package substring using dynamic test_impact mapping.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"symbol": map[string]interface{}{
						"type":        "string",
						"description": "Function name or package substring to match (case-insensitive).",
					},
				},
				"required": []string{"symbol"},
			},
		},
		{
			Name:        "reset_session",
			Description: "Clear both coverage counters and execution flow records across all registered services.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "toggle_flow",
			Description: "Enable or disable dynamic execution flow recording on a specific service agent.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"service_url": map[string]interface{}{
						"type":        "string",
						"description": "Agent base URL, e.g. http://127.0.0.1:6060/gococo",
					},
					"enabled": map[string]interface{}{
						"type":        "boolean",
						"description": "Whether flow recording should be enabled.",
					},
				},
				"required": []string{"service_url", "enabled"},
			},
		},
	}
}

func (s *Server) callTool(name string, rawArgs json.RawMessage) toolCallResult {
	switch name {
	case "list_services":
		return s.toolListServices()
	case "get_flow_summary":
		var args struct {
			TestID string `json:"test_id"`
			Format string `json:"format"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		return s.toolGetFlowSummary(args.TestID, args.Format)
	case "get_coverage_report":
		var args struct {
			WorkDir string `json:"work_dir"`
		}
		_ = json.Unmarshal(rawArgs, &args)
		return s.toolGetCoverageReport(args.WorkDir)
	case "find_impacted_tests":
		var args struct {
			Symbol string `json:"symbol"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Symbol) == "" {
			return errResult("symbol parameter is required")
		}
		return s.toolFindImpactedTests(args.Symbol)
	case "reset_session":
		return s.toolResetSession()
	case "toggle_flow":
		var args struct {
			ServiceURL string `json:"service_url"`
			Enabled    bool   `json:"enabled"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.ServiceURL) == "" {
			return errResult("service_url and enabled parameters are required")
		}
		return s.toolToggleFlow(args.ServiceURL, args.Enabled)
	default:
		return errResult("unknown tool: " + name)
	}
}

func textResult(text string) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: text}},
	}
}

func errResult(msg string) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func (s *Server) toolListServices() toolCallResult {
	resp, err := s.httpClient.Get(s.centralURL + "/api/services")
	if err != nil {
		return errResult("failed to query services: " + err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return errResult(fmt.Sprintf("server returned %d: %s", resp.StatusCode, string(body)))
	}
	return textResult(strings.TrimSpace(string(body)))
}

func (s *Server) fetchFlowSummary(testID string) (*server.AggregatedFlowSummary, error) {
	u := s.centralURL + "/api/flow/summary"
	if testID != "" {
		u += "?test_id=" + url.QueryEscape(testID)
	}
	resp, err := s.httpClient.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var agg server.AggregatedFlowSummary
	if err := json.NewDecoder(resp.Body).Decode(&agg); err != nil {
		return nil, err
	}
	return &agg, nil
}

func (s *Server) toolGetFlowSummary(testID, format string) toolCallResult {
	agg, err := s.fetchFlowSummary(testID)
	if err != nil {
		return errResult("failed to get flow summary: " + err.Error())
	}
	switch format {
	case "json":
		b, _ := json.MarshalIndent(agg, "", "  ")
		return textResult(string(b))
	case "mermaid":
		return textResult(agg.Mermaid)
	default:
		var firstErr *flow.ErrorEvent
		if agg.FirstError != nil {
			ev := agg.FirstError.Event
			ev.FuncName = agg.FirstError.Service + ":" + ev.FuncName
			firstErr = &ev
		}
		return textResult(flow.RenderCompactText(testID, agg.Edges, firstErr))
	}
}

func (s *Server) toolGetCoverageReport(workDir string) toolCallResult {
	resp, err := s.httpClient.Get(s.centralURL + "/api/coverage/merge")
	if err != nil {
		return errResult("failed to fetch merged coverage: " + err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return errResult(fmt.Sprintf("server returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}

	profile := string(body)
	var out strings.Builder

	if workDir != "" {
		tmpFile, err := os.CreateTemp("", "gococo-mcp-cov-*.txt")
		if err == nil {
			_, _ = tmpFile.Write(body)
			_ = tmpFile.Close()
			defer os.Remove(tmpFile.Name())

			cmd := exec.Command("go", "tool", "cover", "-func="+tmpFile.Name())
			cmd.Dir = workDir
			if funcOut, err := cmd.CombinedOutput(); err == nil {
				out.WriteString("Function Coverage (go tool cover -func):\n")
				out.Write(funcOut)
				out.WriteString("\n")
			}
		}
	}

	totalStmts, coveredStmts, uncovered := summarizeTextProfile(profile)
	pct := 0.0
	if totalStmts > 0 {
		pct = float64(coveredStmts) * 100.0 / float64(totalStmts)
	}
	fmt.Fprintf(&out, "Statement Coverage: %d/%d (%.1f%%)\n", coveredStmts, totalStmts, pct)
	if len(uncovered) > 0 {
		out.WriteString("Uncovered Blocks:\n")
		limit := len(uncovered)
		if limit > 30 {
			limit = 30
		}
		for _, blk := range uncovered[:limit] {
			fmt.Fprintf(&out, "  - %s\n", blk)
		}
		if len(uncovered) > limit {
			fmt.Fprintf(&out, "  ... (%d more uncovered blocks)\n", len(uncovered)-limit)
		}
	}
	return textResult(out.String())
}

func summarizeTextProfile(profile string) (totalStmts, coveredStmts int64, uncovered []string) {
	scanner := bufio.NewScanner(strings.NewReader(profile))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 3 {
			continue
		}
		stmts, err1 := strconv.ParseInt(parts[1], 10, 64)
		cnt, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		totalStmts += stmts
		if cnt > 0 {
			coveredStmts += stmts
		} else {
			uncovered = append(uncovered, fmt.Sprintf("%s (%d stmts)", parts[0], stmts))
		}
	}
	return totalStmts, coveredStmts, uncovered
}

func (s *Server) toolFindImpactedTests(symbol string) toolCallResult {
	agg, err := s.fetchFlowSummary("")
	if err != nil {
		return errResult("failed to fetch flow summary: " + err.Error())
	}

	needle := strings.ToLower(strings.TrimSpace(symbol))
	var matchedTests []string
	details := make(map[string][]string)

	for tid, funcs := range agg.TestImpact {
		for _, fn := range funcs {
			if strings.Contains(strings.ToLower(fn), needle) {
				details[tid] = append(details[tid], fn)
			}
		}
		if len(details[tid]) > 0 {
			matchedTests = append(matchedTests, tid)
		}
	}
	sort.Strings(matchedTests)

	if len(matchedTests) == 0 {
		return textResult(fmt.Sprintf("No recorded test_id matched symbol %q.", symbol))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Impacted tests for %q (%d matched):\n", symbol, len(matchedTests))
	for _, tid := range matchedTests {
		fmt.Fprintf(&b, "- %s: %s\n", tid, strings.Join(details[tid], ", "))
	}
	return textResult(b.String())
}

func (s *Server) toolResetSession() toolCallResult {
	var errs []string
	for _, endpoint := range []string{"/api/coverage/clear", "/api/flow/clear"} {
		resp, err := s.httpClient.Post(s.centralURL+endpoint, "application/json", nil)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", endpoint, err))
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Sprintf("%s: status %d (%s)", endpoint, resp.StatusCode, strings.TrimSpace(string(body))))
		}
	}
	if len(errs) > 0 {
		return errResult("reset_session partial failure: " + strings.Join(errs, "; "))
	}
	return textResult("Session reset: coverage counters and execution flow cleared on all services.")
}

func (s *Server) toolToggleFlow(serviceURL string, enabled bool) toolCallResult {
	payload, _ := json.Marshal(map[string]bool{"enabled": enabled})
	url := strings.TrimRight(serviceURL, "/") + "/flow/toggle"
	resp, err := s.httpClient.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		return errResult("failed to toggle flow: " + err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return errResult(fmt.Sprintf("toggle returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
	}
	return textResult(strings.TrimSpace(string(body)))
}
