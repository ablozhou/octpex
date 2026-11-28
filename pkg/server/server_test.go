package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"octpex/pkg/brain"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/protocol"
	"octpex/pkg/ring"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPServer_Endpoints(t *testing.T) {
	localBus := bus.NewLocalNervousBus(64)
	registry := ring.NewCapabilityRegistry(15 * time.Second)
	sub := substrate.NewInMemorySubstrate()
	rates := telemetry.DefaultPricingRates()
	finops := telemetry.NewFinOpsCollector(rates)

	// Register sample arm
	_ = registry.RegisterArm(&protocol.ArmManifest{
		ArmID:          "arm-test-01",
		RuntimeAdapter: "go-native-fsm",
		RoleName:       "tester",
		CapabilityTags: []string{"test_exec"},
		Endpoint:       "in-process",
		Telemetry: protocol.ArmTelemetry{
			Status: "HEALTHY",
		},
	})

	localBus.Subscribe("test_exec", func(ctx context.Context, env *protocol.NervousEnvelope) (*protocol.StepResult, error) {
		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: "executed_from_test",
		}, nil
	})

	srv := NewHTTPServer(ServerConfig{Port: 8089}, localBus, registry, sub, finops)

	// 1. Test Index HTML
	reqIndex := httptest.NewRequest(http.MethodGet, "/", nil)
	wIndex := httptest.NewRecorder()
	srv.handleIndex(wIndex, reqIndex)
	if wIndex.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", wIndex.Code)
	}

	// 2. Test Topology API
	reqTopo := httptest.NewRequest(http.MethodGet, "/api/v1/topology", nil)
	wTopo := httptest.NewRecorder()
	srv.handleTopology(wTopo, reqTopo)
	if wTopo.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for topology, got %d", wTopo.Code)
	}
	var topoResp map[string]any
	if err := json.Unmarshal(wTopo.Body.Bytes(), &topoResp); err != nil {
		t.Fatalf("failed to parse topology json: %v", err)
	}
	if topoResp["arm_count"].(float64) != 1 {
		t.Fatalf("expected 1 active arm, got %v", topoResp["arm_count"])
	}

	// 3. Test FinOps API
	reqFin := httptest.NewRequest(http.MethodGet, "/api/v1/finops", nil)
	wFin := httptest.NewRecorder()
	srv.handleFinOps(wFin, reqFin)
	if wFin.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for finops, got %d", wFin.Code)
	}

	// 4. Test Dispatch API
	dispatchBody := []byte(`{"plane":"VERTICAL","target_capability":"test_exec","parameters":{"test":"1"}}`)
	reqDisp := httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", bytes.NewReader(dispatchBody))
	wDisp := httptest.NewRecorder()
	srv.handleDispatch(wDisp, reqDisp)
	if wDisp.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for dispatch, got %d (body: %s)", wDisp.Code, wDisp.Body.String())
	}
	var stepRes protocol.StepResult
	if err := json.Unmarshal(wDisp.Body.Bytes(), &stepRes); err != nil {
		t.Fatalf("failed to decode step result: %v", err)
	}
	if stepRes.Status != "SUCCESS" || stepRes.OutputMessage != "executed_from_test" {
		t.Fatalf("unexpected step result: %+v", stepRes)
	}

	// 5. Test Events SSE endpoint
	ctx, cancel := context.WithCancel(context.Background())
	reqEvents := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil).WithContext(ctx)
	wEvents := httptest.NewRecorder()

	go func() {
		time.Sleep(50 * time.Millisecond)
		srv.BroadcastEvent(SystemEvent{
			Type:    "TEST_PULSE",
			Source:  "unit-test",
			Target:  "ring",
			Details: "ping",
		})
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	srv.handleEvents(wEvents, reqEvents)
	if wEvents.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for events stream, got %d", wEvents.Code)
	}
	if !bytes.Contains(wEvents.Body.Bytes(), []byte("CONNECTED")) {
		t.Fatalf("expected CONNECTED in event stream body, got: %s", wEvents.Body.String())
	}
	if !bytes.Contains(wEvents.Body.Bytes(), []byte("TEST_PULSE")) {
		t.Fatalf("expected TEST_PULSE in event stream body, got: %s", wEvents.Body.String())
	}
}

func TestFederationPreservesScope(t *testing.T) {
	b := bus.NewLocalNervousBus(1)
	defer b.Close()
	var observed protocol.SecurityContext
	b.Subscribe("check", func(_ context.Context, env *protocol.NervousEnvelope) (*protocol.StepResult, error) {
		observed = env.Security
		return &protocol.StepResult{Status: "SUCCESS"}, nil
	})
	srv := NewHTTPServer(ServerConfig{}, b, nil, nil, nil)
	for _, trusted := range []bool{false, true} {
		body := `{"plane":"LATERAL","source_node":"a","hop_count":1,"target_capability":"check","security":{"max_allowed_hops":2,"allow_mutation":false,"allowed_capabilities":["check"]}}`
		r := httptest.NewRequest("POST", "/api/v1/dispatch", strings.NewReader(body))
		r.Header.Set("X-Octpex-Federation-Source", "peer.test")
		if trusted {
			r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{DNSNames: []string{"peer.test"}}}}}
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if !trusted && w.Code != 403 {
			t.Fatal(w.Code)
		}
		if trusted && (w.Code != 200 || observed.AllowMutation || observed.MaxAllowedHops != 1) {
			t.Fatalf("%d %+v", w.Code, observed)
		}
	}
}

func TestChatCommandParsing(t *testing.T) {
	registry := ring.NewCapabilityRegistry(15 * time.Second)
	armDoc := &protocol.ArmManifest{
		ArmID:          "arm-doc-distiller",
		RuntimeAdapter: "go-native-fsm",
		RoleName:       "Document Distiller",
		Endpoint:       "in-process",
		CapabilityTags: []string{"analyze-document", "extract-action-items"},
		Skills: []protocol.SkillManifest{
			{ID: "doc_distillation", Name: "Document Distillation"},
		},
		Telemetry: protocol.ArmTelemetry{Status: "HEALTHY"},
	}
	armDoc.TouchHeartbeat()
	if err := registry.RegisterArm(armDoc); err != nil {
		t.Fatalf("failed to register armDoc: %v", err)
	}

	armWeather := &protocol.ArmManifest{
		ArmID:          "arm-weather-mcp",
		RuntimeAdapter: "python-rest",
		RoleName:       "Weather Service",
		Endpoint:       "in-process",
		CapabilityTags: []string{"get_current_temperature"},
		Skills: []protocol.SkillManifest{
			{ID: "geo_entity_disambiguation", Name: "Geographic Entity Disambiguation"},
		},
		Telemetry: protocol.ArmTelemetry{Status: "HEALTHY"},
	}
	armWeather.TouchHeartbeat()
	if err := registry.RegisterArm(armWeather); err != nil {
		t.Fatalf("failed to register armWeather: %v", err)
	}

	// 1. Bracket syntax: {-doc ./plan} (relative path normalized to Central Brain gateway CWD)
	cap1, params1 := parseChatCommand("analyze-document {-doc ./plan}", registry)
	if cap1 != "analyze-document" {
		t.Errorf("expected analyze-document, got %s", cap1)
	}
	expectedPlanDir, _ := filepath.Abs("./plan")
	if params1["dir"] != expectedPlanDir {
		t.Errorf("expected normalized dir '%s', got '%v'", expectedPlanDir, params1["dir"])
	}

	// 2. Standard flag syntax: -dir ./docs (relative path normalized to Central Brain gateway CWD)
	cap2, params2 := parseChatCommand("analyze-document -dir ./docs", registry)
	if cap2 != "analyze-document" {
		t.Errorf("expected analyze-document, got %s", cap2)
	}
	expectedDocsDir, _ := filepath.Abs("./docs")
	if params2["dir"] != expectedDocsDir {
		t.Errorf("expected normalized dir '%s', got '%v'", expectedDocsDir, params2["dir"])
	}

	// 3. Slash command: /get_current_temperature {-loc Beijing} {-u c}
	cap3, params3 := parseChatCommand("/get_current_temperature {-loc Beijing} {-u c}", registry)
	if cap3 != "get_current_temperature" {
		t.Errorf("expected get_current_temperature, got %s", cap3)
	}
	if params3["loc"] != "Beijing" || params3["unit"] != "c" {
		t.Errorf("expected loc 'Beijing' and unit 'c', got %+v", params3)
	}

	// 4. Natural language dynamic capability matching from registered skills
	cap4, _ := parseChatCommand("Please run document distillation on current project", registry)
	if cap4 != "analyze-document" {
		t.Errorf("expected analyze-document resolved from skill, got %s", cap4)
	}

	// 5. Test Chat HTTP handler with actual document analysis
	localBus := bus.NewLocalNervousBus(16)
	defer localBus.Close()
	sub := substrate.NewInMemorySubstrate()
	collector := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	srv := NewHTTPServer(ServerConfig{}, localBus, registry, sub, collector)

	localBus.Subscribe("analyze-document", func(ctx context.Context, env *protocol.NervousEnvelope) (*protocol.StepResult, error) {
		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: "Report for: " + fmt.Sprint(env.Parameters["path"]),
		}, nil
	})

	chatReq := httptest.NewRequest(http.MethodPost, "/api/v1/chat", strings.NewReader(`{"message":"analyze-document -path .docs/code_generation_strategy_cn.md"}`))
	chatRec := httptest.NewRecorder()
	srv.ServeHTTP(chatRec, chatReq)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", chatRec.Code, chatRec.Body.String())
	}
	var chatRes map[string]any
	_ = json.Unmarshal(chatRec.Body.Bytes(), &chatRes)
	if chatRes["dispatched_capability"] != "analyze-document" {
		t.Errorf("expected analyze-document, got %v", chatRes["dispatched_capability"])
	}

	// 6. CAS Substrate URI in chat command
	cap6, params6 := parseChatCommand("analyze-document -uri sub://sess-test/doc/architecture.md", registry)
	if cap6 != "analyze-document" {
		t.Errorf("expected analyze-document, got %s", cap6)
	}
	if params6["uri"] != "sub://sess-test/doc/architecture.md" {
		t.Errorf("expected uri 'sub://sess-test/doc/architecture.md', got '%v'", params6["uri"])
	}

	// 7. Natural language protocol-prefixed targets (sub:// and https:// priority)
	_, params7a := parseChatCommand("analyze sub://sess-002/cas_data.json", registry)
	if params7a["uri"] != "sub://sess-002/cas_data.json" {
		t.Errorf("expected uri 'sub://sess-002/cas_data.json', got '%v'", params7a["uri"])
	}
	_, params7b := parseChatCommand("distill https://raw.githubusercontent.com/test/spec.md", registry)
	if params7b["url"] != "https://raw.githubusercontent.com/test/spec.md" {
		t.Errorf("expected url 'https://raw.githubusercontent.com/test/spec.md', got '%v'", params7b["url"])
	}

	// 8. Extensionless file and directory dynamic classification
	tmpDir := t.TempDir()
	extlessFile := filepath.Join(tmpDir, "DOCKERFILE")
	_ = os.WriteFile(extlessFile, []byte("FROM alpine\nRUN echo test\n"), 0644)
	subFolder := filepath.Join(tmpDir, "spec_folder")
	_ = os.Mkdir(subFolder, 0755)

	// Passing extensionless file via chat
	_, params8a := parseChatCommand(fmt.Sprintf("analyze %s", extlessFile), registry)
	if params8a["path"] != extlessFile {
		t.Errorf("expected extensionless file to be identified as path '%s', got '%v'", extlessFile, params8a["path"])
	}

	// Passing directory via chat
	_, params8b := parseChatCommand(fmt.Sprintf("analyze %s", subFolder), registry)
	if params8b["dir"] != subFolder {
		t.Errorf("expected directory to be identified as dir '%s', got '%v'", subFolder, params8b["dir"])
	}

	// 9. Unmatched capability returns empty targetCap by default (no hardcoded fallback)
	cap9, _ := parseChatCommand("Hello world, who are you?", registry)
	if cap9 != "" {
		t.Errorf("expected empty targetCap for general conversation, got %s", cap9)
	}

	// Configured fallback works strictly when provided
	cap9b, _ := parseChatCommand("Hello world, who are you?", registry, "custom-fallback-cap")
	if cap9b != "custom-fallback-cap" {
		t.Errorf("expected configured fallback 'custom-fallback-cap', got %s", cap9b)
	}

	// 10. Central Brain direct response when no capability matches
	chatReqBrain := httptest.NewRequest(http.MethodPost, "/api/v1/chat", strings.NewReader(`{"message":"Hello, can you help me?"}`))
	chatRecBrain := httptest.NewRecorder()
	srv.ServeHTTP(chatRecBrain, chatReqBrain)
	if chatRecBrain.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for brain direct response, got %d", chatRecBrain.Code)
	}
	var brainRes map[string]any
	_ = json.Unmarshal(chatRecBrain.Body.Bytes(), &brainRes)
	if brainRes["dispatched_capability"] != "central-brain" {
		t.Errorf("expected dispatched_capability 'central-brain', got %v", brainRes["dispatched_capability"])
	}
	replyStr, _ := brainRes["reply"].(string)
	if !strings.Contains(replyStr, "Octo-Brain") || !strings.Contains(replyStr, "arm-doc-distiller") {
		t.Errorf("expected reply to contain Octo-Brain and active arms guidance: %s", replyStr)
	}
}

func TestWebMountGenericArm_SecurityAndDispatch(t *testing.T) {
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(8)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	armsDir := t.TempDir()
	srv := NewHTTPServer(ServerConfig{WorkspaceArmsDir: armsDir}, b, reg, sub, costs)

	// 1. Reject path traversal arm_id
	wBadID := httptest.NewRecorder()
	srv.ServeHTTP(wBadID, httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(`{"arm_id":"../escape","capability_tags":["x"]}`)))
	if wBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid arm_id, got %d", wBadID.Code)
	}

	// 2. Reject mcp_servers when AllowWebMCP is false
	wMCP := httptest.NewRecorder()
	srv.ServeHTTP(wMCP, httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(`{"arm_id":"arm-mcp-bad","capability_tags":["x"],"mcp_servers":[{"name":"sh","command":["sh"]}]}`)))
	if wMCP.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mcp_servers via Web UI, got %d", wMCP.Code)
	}

	// 3. Reject unknown tool not in allowlist
	wTool := httptest.NewRecorder()
	srv.ServeHTTP(wTool, httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(`{"arm_id":"arm-tool-bad","capability_tags":["x"],"tools":["shell_exec"]}`)))
	if wTool.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed tool, got %d", wTool.Code)
	}

	// 4. Valid mount with persistence & live dispatch
	payload := `{
		"arm_id": "arm-web-demo",
		"role_name": "Web Mounted Reviewer",
		"capability_tags": ["web-review"],
		"tools": ["read_file"],
		"agent_prompt": "# Web Agent Persona",
		"skill_name": "Web Review",
		"skill_prompt": "Review carefully.",
		"persist": true
	}`
	wMount := httptest.NewRecorder()
	srv.ServeHTTP(wMount, httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(payload)))
	if wMount.Code != http.StatusOK {
		t.Fatalf("expected 200 on mount, got %d: %s", wMount.Code, wMount.Body.String())
	}

	// Verify persisted files
	if _, err := os.Stat(filepath.Join(armsDir, "arm-web-demo", "arm.yaml")); err != nil {
		t.Errorf("expected persisted arm.yaml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(armsDir, "arm-web-demo", "AGENT.md")); err != nil {
		t.Errorf("expected persisted AGENT.md: %v", err)
	}

	// Dispatch task to newly mounted arm
	wDisp := httptest.NewRecorder()
	srv.ServeHTTP(wDisp, httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", strings.NewReader(`{"target_capability":"web-review","parameters":{"msg":"hello web arm"}}`)))
	if wDisp.Code != http.StatusOK {
		t.Fatalf("dispatch to mounted arm failed: %d %s", wDisp.Code, wDisp.Body.String())
	}
	var stepRes protocol.StepResult
	if err := json.Unmarshal(wDisp.Body.Bytes(), &stepRes); err != nil {
		t.Fatal(err)
	}
	if stepRes.Status != "SUCCESS" || !strings.Contains(stepRes.OutputMessage, "arm-web-demo") {
		t.Fatalf("unexpected dispatch result: %+v", stepRes)
	}

	// Unmount cleanly stops heartbeat goroutine
	wUnmount := httptest.NewRecorder()
	srv.ServeHTTP(wUnmount, httptest.NewRequest(http.MethodPost, "/api/v1/arms/unmount", strings.NewReader(`{"arm_id":"arm-web-demo"}`)))
	if wUnmount.Code != http.StatusOK {
		t.Fatalf("unmount failed: %d", wUnmount.Code)
	}
}

func TestChat_FrontierSemanticRoutingAndEmbeddedPath(t *testing.T) {
	// 1. Test embedded path extraction without spaces (e.g. "分析一下中文文档docs/PRD_CN.md")
	tmpDir := t.TempDir()
	docDir := filepath.Join(tmpDir, "docs")
	_ = os.MkdirAll(docDir, 0755)
	_ = os.WriteFile(filepath.Join(docDir, "PRD_CN.md"), []byte("# PRD"), 0644)
	origWD, _ := os.Getwd()
	_ = os.Chdir(tmpDir)
	defer func() { _ = os.Chdir(origWD) }()

	_, params := parseChatCommand("分析一下中文文档docs/PRD_CN.md", nil)
	if !strings.HasSuffix(filepath.ToSlash(fmt.Sprint(params["path"])), "docs/PRD_CN.md") {
		t.Fatalf("expected embedded path ending in docs/PRD_CN.md, got %v", params)
	}

	// 2. Test Frontier semantic routing when natural language is in Chinese
	frontierSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": `{"target_capability":"analyze-document","parameters":{"path":"docs/PRD_CN.md"}}`}},
			},
		})
	}))
	defer frontierSrv.Close()

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(8)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	_ = reg.RegisterArm(&protocol.ArmManifest{
		ArmID:          "arm-doc",
		RuntimeAdapter: "go-native-fsm",
		RoleName:       "Doc Distiller",
		CapabilityTags: []string{"analyze-document"},
		Endpoint:       "local://arm-doc",
		Telemetry:      protocol.ArmTelemetry{Status: "HEALTHY", LastHeartbeatUnix: time.Now().Unix()},
	})
	b.Subscribe("analyze-document", func(ctx context.Context, env *protocol.NervousEnvelope) (*protocol.StepResult, error) {
		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: "Routed path=" + fmt.Sprint(env.Parameters["path"]),
		}, nil
	})

	srv := NewHTTPServer(ServerConfig{}, b, reg, sub, costs)
	srv.SetFrontierClient(brain.NewFrontierClient(brain.FrontierClientConfig{
		BaseURL: frontierSrv.URL,
		Model:   "qwen3.5:4b",
	}))

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/chat", strings.NewReader(`{"message":"分析一下中文文档docs/PRD_CN.md"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("chat failed: %d %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["dispatched_capability"] != "analyze-document" {
		t.Fatalf("expected analyze-document, got %v", resp)
	}
	if !strings.Contains(filepath.ToSlash(fmt.Sprint(resp["reply"])), "docs/PRD_CN.md") {
		t.Fatalf("expected routed path in reply, got %v", resp["reply"])
	}
}

func TestRuntimeConfigAPI(t *testing.T) {
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(4)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	srv := NewHTTPServer(ServerConfig{}, b, reg, sub, costs)
	srv.SetRuntimeConfig(&config.Config{
		Profile: "local",
		ArmDiscovery: config.ArmDiscoveryConfig{
			Paths:          []string{"arms"},
			ScanIntervalMs: 10000,
		},
	})

	// GET /api/v1/config
	wGet := httptest.NewRecorder()
	srv.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if wGet.Code != http.StatusOK || !strings.Contains(wGet.Body.String(), `"paths":["arms"]`) {
		t.Fatalf("unexpected GET config response: %d %s", wGet.Code, wGet.Body.String())
	}

	// POST /api/v1/config
	body := `{"frontier":{"provider":"ollama","base_url":"http://localhost:11434","model":"qwen3.5:4b","api_key":"secret-test"},"arm_discovery":{"paths":["arms","custom_arms"],"scan_interval_ms":5000}}`
	wPost := httptest.NewRecorder()
	srv.ServeHTTP(wPost, httptest.NewRequest(http.MethodPost, "/api/v1/config", strings.NewReader(body)))
	if wPost.Code != http.StatusOK {
		t.Fatalf("POST config failed: %d %s", wPost.Code, wPost.Body.String())
	}

	wGet2 := httptest.NewRecorder()
	srv.ServeHTTP(wGet2, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if !strings.Contains(wGet2.Body.String(), `"custom_arms"`) || strings.Contains(wGet2.Body.String(), "secret-test") {
		t.Fatalf("expected updated paths and redacted api_key, got: %s", wGet2.Body.String())
	}
}

func TestEstimateTaskBudgetAndThinkingExtraction(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 6; i++ {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("doc%d.md", i)), []byte(strings.Repeat("word ", 500)), 0644)
	}
	budget, desc := estimateTaskBudget("analyze-document", map[string]any{"dir": dir})
	if budget <= 120*time.Second || !strings.Contains(desc, "6 files") {
		t.Fatalf("expected scaled budget >120s for 6 files, got %v (%s)", budget, desc)
	}

	stepRes := &protocol.StepResult{
		Status:        "SUCCESS",
		OutputMessage: "• [Notice: Local SLM Degraded] timeout\n• Actual takeaway 1",
		Metadata:      map[string]any{"worker_id": "arm-doc", "engine": "deterministic"},
	}
	thinking, reply, hasWarn := extractThinkingAndReply(stepRes, "analyze-document", desc, 2*time.Second)
	if !hasWarn || !strings.Contains(thinking, "Local SLM Degraded") {
		t.Fatalf("expected warning in thinking trace, got hasWarn=%v thinking=%q", hasWarn, thinking)
	}
	if strings.Contains(reply, "Local SLM Degraded") || !strings.Contains(reply, "Actual takeaway 1") {
		t.Fatalf("expected clean formal reply without notice clutter, got %q", reply)
	}
}

func TestModelsCRUDAndArmAdmissionKey(t *testing.T) {
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(8)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	srv := NewHTTPServer(ServerConfig{ArmAdmissionKey: "octpex-secret-key"}, b, reg, sub, costs)
	srv.SetRuntimeConfig(&config.Config{Profile: "local"})

	// 1. Add Brain LLM + Edge SLM via /api/v1/models
	wBrain := httptest.NewRecorder()
	srv.ServeHTTP(wBrain, httptest.NewRequest(http.MethodPost, "/api/v1/models", strings.NewReader(`{
		"id":"gpt-4o","tier":"brain","provider":"openai","model":"gpt-4o","base_url":"https://api.openai.com/v1","api_key":"sk-test","set_active":true
	}`)))
	if wBrain.Code != http.StatusOK {
		t.Fatalf("add brain model failed: %d %s", wBrain.Code, wBrain.Body.String())
	}

	wSLM := httptest.NewRecorder()
	srv.ServeHTTP(wSLM, httptest.NewRequest(http.MethodPost, "/api/v1/models", strings.NewReader(`{
		"id":"qwen3.5-4b","tier":"slm","provider":"ollama","model":"qwen3.5:4b","base_url":"http://localhost:11434","set_active":true
	}`)))
	if wSLM.Code != http.StatusOK {
		t.Fatalf("add slm model failed: %d %s", wSLM.Code, wSLM.Body.String())
	}

	wList := httptest.NewRecorder()
	srv.ServeHTTP(wList, httptest.NewRequest(http.MethodGet, "/api/v1/models", nil))
	if !strings.Contains(wList.Body.String(), `"gpt-4o"`) || !strings.Contains(wList.Body.String(), `"qwen3.5-4b"`) || strings.Contains(wList.Body.String(), "sk-test") {
		t.Fatalf("unexpected models list (or leaked key): %s", wList.Body.String())
	}

	// 2. Delete SLM model
	wDel := httptest.NewRecorder()
	srv.ServeHTTP(wDel, httptest.NewRequest(http.MethodDelete, "/api/v1/models?id=qwen3.5-4b&tier=slm", nil))
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete model failed: %d", wDel.Code)
	}

	// 3. Arm Admission Key enforcement: reject mount/register without valid key
	wNoKey := httptest.NewRecorder()
	srv.ServeHTTP(wNoKey, httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(`{"arm_id":"arm-unauth","capability_tags":["x"]}`)))
	if wNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admission key, got %d", wNoKey.Code)
	}

	wRegNoKey := httptest.NewRecorder()
	srv.ServeHTTP(wRegNoKey, httptest.NewRequest(http.MethodPost, "/api/v1/register", strings.NewReader(`{"arm_id":"arm-ext","capability_tags":["x"],"endpoint":"http://127.0.0.1:9999"}`)))
	if wRegNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /register without admission key, got %d", wRegNoKey.Code)
	}

	// 4. Valid admission key allows mount, list via GET /api/v1/arms, and unmount
	reqValid := httptest.NewRequest(http.MethodPost, "/api/v1/arms/mount", strings.NewReader(`{"arm_id":"arm-auth-ok","capability_tags":["cap-ok"]}`))
	reqValid.Header.Set("X-Octpex-Arm-Key", "octpex-secret-key")
	wValid := httptest.NewRecorder()
	srv.ServeHTTP(wValid, reqValid)
	if wValid.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid admission key, got %d %s", wValid.Code, wValid.Body.String())
	}

	wArms := httptest.NewRecorder()
	srv.ServeHTTP(wArms, httptest.NewRequest(http.MethodGet, "/api/v1/arms", nil))
	if !strings.Contains(wArms.Body.String(), `"arm-auth-ok"`) {
		t.Fatalf("expected arm-auth-ok in GET /api/v1/arms, got %s", wArms.Body.String())
	}
}

func TestModelConnectivityTestAndDiscover(t *testing.T) {
	mockProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/tags" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]string{{"name": "qwen3.5:4b"}, {"name": "qwen2.5:1.5b"}},
			})
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"role": "assistant", "content": "OK"}},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mockProvider.Close()

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(4)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	srv := NewHTTPServer(ServerConfig{}, b, reg, sub, costs)
	srv.SetRuntimeConfig(&config.Config{Profile: "local"})

	// 1. Discover models from Ollama-compatible /api/tags
	wDisc := httptest.NewRecorder()
	srv.ServeHTTP(wDisc, httptest.NewRequest(http.MethodPost, "/api/v1/models/discover", strings.NewReader(fmt.Sprintf(`{"provider":"ollama","base_url":%q}`, mockProvider.URL))))
	if wDisc.Code != http.StatusOK || !strings.Contains(wDisc.Body.String(), "qwen3.5:4b") {
		t.Fatalf("discover models failed: %d %s", wDisc.Code, wDisc.Body.String())
	}

	// 2. Test connectivity via "Hi" probe
	wTest := httptest.NewRecorder()
	srv.ServeHTTP(wTest, httptest.NewRequest(http.MethodPost, "/api/v1/models/test", strings.NewReader(fmt.Sprintf(`{"provider":"ollama","base_url":%q,"model":"qwen3.5:4b"}`, mockProvider.URL))))
	if wTest.Code != http.StatusOK || !strings.Contains(wTest.Body.String(), `"status":"OK"`) {
		t.Fatalf("test model failed: %d %s", wTest.Code, wTest.Body.String())
	}
}
