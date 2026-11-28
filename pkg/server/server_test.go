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
	"octpex/pkg/bus"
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
