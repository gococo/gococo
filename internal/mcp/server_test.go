package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gococo/gococo/agent"
	"github.com/gococo/gococo/flow"
	"github.com/gococo/gococo/server"
)

func TestMCPStdioHandshakeAndAllTools(t *testing.T) {
	// 1. Seed flow runtime and stand up a real Agent HTTP server + CentralServer.
	flow.Clear()
	flow.SetEnabled(true)

	idHandler := flow.HashFuncID("shop", "", "CheckoutHandler", 10)
	idPay := flow.HashFuncID("shop/pay", "", "Charge", 42)
	flow.RegisterFuncs([]flow.FuncMeta{
		{ID: idHandler, Pkg: "shop", Name: "CheckoutHandler", File: "main.go", Line: 10},
		{ID: idPay, Pkg: "shop/pay", Name: "Charge", File: "pay.go", Line: 42},
	})

	restore := flow.SetTestID("tc-pay-fail")
	ts1 := flow.Enter(idHandler)
	ts2 := flow.Enter(idPay)
	_ = flow.CheckError(idPay, errors.New("card declined"))
	flow.Exit(idPay, ts2)
	flow.Exit(idHandler, ts1)
	restore()

	agentSrv := agent.NewServer(&agent.Config{
		Enabled:  true,
		Host:     "127.0.0.1",
		Port:     6060,
		Endpoint: "/gococo",
	})
	agentTS := httptest.NewServer(agentSrv.Handler())
	defer agentTS.Close()

	centralSrv := server.NewHTTPServer()
	centralSrv.GetCentralServer().RegisterService("shop-svc", agentTS.URL+"/gococo")
	centralSrv.GetCentralServer().RecordPushedCoverage("shop-push", &server.CoverageResponse{
		Profile: "mode: set\nshop/pay.go:42.1,46.2 3 1\nshop/pay.go:47.1,50.2 2 0\n",
	})
	centralTS := httptest.NewServer(centralSrv.Handler())
	defer centralTS.Close()

	// 2. Build a full MCP JSON-RPC 2.0 session stream.
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"test-client","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_services","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_flow_summary","arguments":{"test_id":"tc-pay-fail","format":"text"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"find_impacted_tests","arguments":{"symbol":"Charge"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"toggle_flow","arguments":{"service_url":"` + agentTS.URL + `/gococo","enabled":false}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"toggle_flow","arguments":{"service_url":"` + agentTS.URL + `/gococo","enabled":true}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"reset_session","arguments":{}}}`,
	}

	var out bytes.Buffer
	mcpSrv := NewServer(centralTS.URL)
	if err := mcpSrv.Serve(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out); err != nil {
		t.Fatalf("mcp Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	// 8 requests have IDs (notification #2 produces no response)
	if len(lines) != 8 {
		t.Fatalf("expected 8 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}

	parseResp := func(line string) map[string]interface{} {
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid JSON response %q: %v", line, err)
		}
		if m["error"] != nil {
			t.Fatalf("unexpected RPC error: %v", m["error"])
		}
		return m
	}

	toolText := func(line string) string {
		m := parseResp(line)
		res := m["result"].(map[string]interface{})
		content := res["content"].([]interface{})
		first := content[0].(map[string]interface{})
		return first["text"].(string)
	}

	// Verify initialize
	initResp := parseResp(lines[0])
	initRes := initResp["result"].(map[string]interface{})
	if initRes["protocolVersion"] != ProtocolVersion {
		t.Fatalf("unexpected protocolVersion: %v", initRes["protocolVersion"])
	}

	// Verify tools/list returns all 6 tools
	listResp := parseResp(lines[1])
	tools := listResp["result"].(map[string]interface{})["tools"].([]interface{})
	if len(tools) != 6 {
		t.Fatalf("expected 6 MCP tools, got %d", len(tools))
	}

	// Verify list_services
	if txt := toolText(lines[2]); !strings.Contains(txt, "shop-svc") {
		t.Fatalf("expected shop-svc in list_services, got:\n%s", txt)
	}

	// Verify get_flow_summary
	summaryTxt := toolText(lines[3])
	t.Logf("MCP get_flow_summary output:\n%s", summaryTxt)
	if !strings.Contains(summaryTxt, `FirstError: shop-svc:shop/pay.Charge -> "card declined"`) {
		t.Fatalf("expected FirstError in summary, got:\n%s", summaryTxt)
	}

	// Verify find_impacted_tests
	impactTxt := toolText(lines[4])
	t.Logf("MCP find_impacted_tests output:\n%s", impactTxt)
	if !strings.Contains(impactTxt, "tc-pay-fail") {
		t.Fatalf("expected tc-pay-fail in impacted tests, got:\n%s", impactTxt)
	}

	// Verify toggle_flow off & on
	if txt := toolText(lines[5]); !strings.Contains(txt, `"flow_enabled":false`) {
		t.Fatalf("expected flow_enabled=false, got %s", txt)
	}
	if txt := toolText(lines[6]); !strings.Contains(txt, `"flow_enabled":true`) {
		t.Fatalf("expected flow_enabled=true, got %s", txt)
	}

	// Verify reset_session cleared flow
	if len(flow.GetSnapshot("").Edges) != 0 {
		t.Fatalf("expected flow edges cleared after reset_session")
	}

	// Verify get_coverage_report directly on a push-only CentralServer
	covCentral := server.NewHTTPServer()
	covCentral.GetCentralServer().RecordPushedCoverage("shop-push", &server.CoverageResponse{
		Profile: "mode: set\nshop/pay.go:42.1,46.2 3 1\nshop/pay.go:47.1,50.2 2 0\n",
	})
	covTS := httptest.NewServer(covCentral.Handler())
	defer covTS.Close()

	var covOut bytes.Buffer
	covMCP := NewServer(covTS.URL)
	covReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_coverage_report","arguments":{}}}` + "\n"
	if err := covMCP.Serve(strings.NewReader(covReq), &covOut); err != nil {
		t.Fatalf("covMCP Serve failed: %v", err)
	}
	covTxt := toolText(strings.TrimSpace(covOut.String()))
	t.Logf("MCP get_coverage_report output:\n%s", covTxt)
	if !strings.Contains(covTxt, "Statement Coverage: 3/5 (60.0%)") || !strings.Contains(covTxt, "shop/pay.go:47.1,50.2") {
		t.Fatalf("unexpected coverage report:\n%s", covTxt)
	}
}
