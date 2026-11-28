package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/protocol"
	"octpex/pkg/ring"
	"octpex/pkg/server"
	"octpex/pkg/substrate"
	docdistiller "octpex/pkg/system_arms/doc_distiller"
	"octpex/pkg/telemetry"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTelemetryHTTPWorkflow(t *testing.T) {
	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(2)
	defer b.Close()
	registry := ring.NewCapabilityRegistry(time.Minute)
	m, handle, err := telemetryWorker(ctx, "worker-1", sub, time.Hour, costs)
	if err != nil {
		t.Fatal(err)
	}
	if err = registry.RegisterArm(m); err != nil {
		t.Fatal(err)
	}
	b.Subscribe("distill-telemetry", handle)
	srv := server.NewHTTPServer(server.ServerConfig{}, b, registry, sub, costs)
	dispatch := func(body string) protocol.StepResult {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatalf("dispatch: %d %s", w.Code, w.Body.String())
		}
		var result protocol.StepResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	body := `{"envelope_id":"e","trace_id":"tr","session_id":"s","target_capability":"distill-telemetry","parameters":{"log":"WARN x\nWARN x\nOK"}}`
	for i := 0; i < 2; i++ {
		r := dispatch(body)
		if r.Status != "SUCCESS" || len(r.SubstrateRefs) != 1 || r.Metadata["trace_id"] != "tr" {
			t.Fatalf("bad reply %+v", r)
		}
		data, v, err := sub.GetArtifact(ctx, r.SubstrateRefs[0].URI)
		if err != nil || string(data) != "WARN x\nOK" || v != 1 {
			t.Fatalf("artifact %q v%d: %v", data, v, err)
		}
	}
	esc := dispatch(`{"target_capability":"distill-telemetry"}`)
	if esc.Status != "ESCALATED" || esc.Metadata["arbitration"].(map[string]any)["decision"] != "ABORT" {
		t.Fatalf("missing arbitration: %+v", esc)
	}
	summary := costs.GenerateSummary(1500)
	if summary.TotalTasks != 2 || summary.EdgeResolvedTasks != 1 || summary.EscalatedTasks != 1 || summary.EstimatedTokensSaved != 1500 {
		t.Fatalf("summary %+v", summary)
	}
	if len(registry.ListHealthyArms()) != 1 {
		t.Fatal("worker offline")
	}
}

func TestDocumentDistillerWorker(t *testing.T) {
	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(4)
	defer b.Close()
	registry := ring.NewCapabilityRegistry(time.Minute)

	m, handle, err := docdistiller.NewDocumentDistillerArm(ctx, docdistiller.Config{
		ArmID:  "arm-doc-distiller",
		Engine: "deterministic",
		TTL:    time.Hour,
	}, sub, costs)
	if err != nil {
		t.Fatalf("failed to initialize document distiller: %v", err)
	}
	if err = registry.RegisterArm(m); err != nil {
		t.Fatalf("failed to register arm: %v", err)
	}
	for _, capTag := range m.CapabilityTags {
		b.Subscribe(capTag, handle)
	}

	srv := server.NewHTTPServer(server.ServerConfig{}, b, registry, sub, costs)

	// Test 1: Direct text analysis with action items
	rawDoc := `# Project Alpha Launch
## Overview
This document describes the launch checklist.
- [ ] Deploy new API gateway to staging
TODO: Review database migration scripts with DBA
Normal background text without action.`

	reqBody := map[string]any{
		"envelope_id":       "env-doc-1",
		"trace_id":          "tr-doc-1",
		"session_id":        "sess-doc",
		"target_capability": "analyze-document",
		"parameters": map[string]any{
			"text": rawDoc,
		},
	}
	reqBytes, _ := json.Marshal(reqBody)

	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", bytes.NewReader(reqBytes)))
	if w.Code != 200 {
		t.Fatalf("dispatch failed: %d %s", w.Code, w.Body.String())
	}

	var res protocol.StepResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	if len(res.SubstrateRefs) != 1 {
		t.Fatalf("expected 1 substrate ref, got %d", len(res.SubstrateRefs))
	}
	if !strings.Contains(res.OutputMessage, "Executive Summary") {
		t.Errorf("output missing Executive Summary: %s", res.OutputMessage)
	}
	if !strings.Contains(res.OutputMessage, "Deploy new API gateway") {
		t.Errorf("output missing extracted action item: %s", res.OutputMessage)
	}

	// Verify CAS substrate content
	data, _, err := sub.GetArtifact(ctx, res.SubstrateRefs[0].URI)
	if err != nil {
		t.Fatalf("failed to retrieve artifact: %v", err)
	}
	var report DocumentAnalysisReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("failed to parse artifact report: %v", err)
	}
	if len(report.ActionItems) != 2 {
		t.Errorf("expected 2 action items, got %d", len(report.ActionItems))
	}

	// Test 2: Directory distillation (using local docs directory)
	dirReqBody := map[string]any{
		"envelope_id":       "env-doc-dir",
		"trace_id":          "tr-doc-dir",
		"session_id":        "sess-doc",
		"target_capability": "analyze-document",
		"parameters": map[string]any{
			"directory": "../../docs",
		},
	}
	dirReqBytes, _ := json.Marshal(dirReqBody)

	wDir := httptest.NewRecorder()
	srv.ServeHTTP(wDir, httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", bytes.NewReader(dirReqBytes)))
	if wDir.Code != 200 {
		t.Fatalf("directory dispatch failed: %d %s", wDir.Code, wDir.Body.String())
	}

	var resDir protocol.StepResult
	if err := json.Unmarshal(wDir.Body.Bytes(), &resDir); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if resDir.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", resDir.Status)
	}
	if !strings.Contains(resDir.OutputMessage, "Executive Summary") {
		t.Errorf("output missing Executive Summary: %s", resDir.OutputMessage)
	}
	if strings.Contains(resDir.OutputMessage, "Directory Documentation Summary:") {
		t.Errorf("output should not contain raw file marker Directory Documentation Summary: %s", resDir.OutputMessage)
	}

	// Test 3: Analyze code_generation_strategy_cn.md with BOM
	fileReqBody := map[string]any{
		"envelope_id":       "env-doc-file",
		"trace_id":          "tr-doc-file",
		"session_id":        "sess-doc",
		"target_capability": "analyze-document",
		"parameters": map[string]any{
			"path": "../../.docs/code_generation_strategy_cn.md",
		},
	}
	fileReqBytes, _ := json.Marshal(fileReqBody)
	wFile := httptest.NewRecorder()
	srv.ServeHTTP(wFile, httptest.NewRequest(http.MethodPost, "/api/v1/dispatch", bytes.NewReader(fileReqBytes)))
	if wFile.Code != 200 {
		t.Fatalf("file dispatch failed: %d %s", wFile.Code, wFile.Body.String())
	}
	var resFile protocol.StepResult
	_ = json.Unmarshal(wFile.Body.Bytes(), &resFile)
	if resFile.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", resFile.Status)
	}
	if !strings.Contains(resFile.OutputMessage, "Local SLM") {
		if !strings.Contains(resFile.OutputMessage, "Document Title:") || strings.Contains(resFile.OutputMessage, "Document Title: code_generation_strategy_cn.md") {
			t.Errorf("title with BOM not extracted properly: %s", resFile.OutputMessage)
		}
	}
}

func boolPtr(b bool) *bool {
	return &b
}

func TestMountConfiguredArmsDynamic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{
		Profile: "local",
		Ring: config.RingConfig{
			HeartbeatTTL: 5 * time.Second,
		},
		Substrate: config.SubstrateConfig{
			DefaultTTL: time.Hour,
		},
		SLMCatalog: config.SLMCatalogConfig{
			DefaultSLM: "qwen3.5-4b",
			Profiles: map[string]config.SLMProfileConfig{
				"qwen3.5-4b": {
					Engine: "ollama",
					Model:  "qwen3.5:4b",
					Port:   11434,
				},
			},
		},
		ArmsManager: config.ArmsManagerConfig{
			Switches: map[string]bool{
				"custom-doc-arm":   true,
				"disabled-log-arm": false,
			},
		},
		Arms: map[string]config.ArmWorkloadConfig{
			"custom-doc-arm": {
				Driver:     "doc_distiller",
				Replicas:   1,
				SLMProfile: "qwen3.5-4b",
			},
			"disabled-log-arm": {
				Driver:     "log_processor",
				Replicas:   1,
				SLMProfile: "none",
			},
		},
	}

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(4)
	defer b.Close()
	registry := ring.NewCapabilityRegistry(time.Minute)

	if err := MountConfiguredArms(ctx, cfg, sub, b, registry, costs); err != nil {
		t.Fatalf("MountConfiguredArms failed: %v", err)
	}

	healthy := registry.ListHealthyArms()
	if len(healthy) != 1 {
		t.Fatalf("expected exactly 1 healthy arm, got %d", len(healthy))
	}
	if healthy[0].ArmID != "custom-doc-arm" {
		t.Errorf("expected ArmID custom-doc-arm, got %s", healthy[0].ArmID)
	}
	if len(healthy[0].Skills) == 0 {
		t.Errorf("expected self-describing skills to be registered, got none")
	}
	if healthy[0].Skills[0].ID != "doc_distillation_and_actions" {
		t.Errorf("expected skill doc_distillation_and_actions, got %s", healthy[0].Skills[0].ID)
	}
}

func TestMountGenericArmDynamic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{
		Profile: "local",
		Ring: config.RingConfig{
			HeartbeatTTL: 5 * time.Second,
		},
		Substrate: config.SubstrateConfig{
			DefaultTTL: time.Hour,
		},
		ArmsManager: config.ArmsManagerConfig{
			Switches: map[string]bool{
				"generic-review-arm": true,
			},
		},
		Arms: map[string]config.ArmWorkloadConfig{
			"generic-review-arm": {
				Driver:         "generic",
				Replicas:       1,
				SLMProfile:     "none",
				CapabilityTags: []string{"review-code"},
				Tools: []config.ToolBindingConfig{
					{Name: "read_file", Enabled: boolPtr(true)},
				},
				Env: map[string]string{
					"WORKSPACE": "/repo",
				},
			},
		},
	}

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(4)
	defer b.Close()
	registry := ring.NewCapabilityRegistry(time.Minute)

	if err := MountConfiguredArms(ctx, cfg, sub, b, registry, costs); err != nil {
		t.Fatalf("MountConfiguredArms generic failed: %v", err)
	}

	healthy := registry.ListHealthyArms()
	if len(healthy) != 1 {
		t.Fatalf("expected 1 healthy generic arm, got %d", len(healthy))
	}
	if healthy[0].ArmID != "generic-review-arm" {
		t.Errorf("expected ArmID generic-review-arm, got %s", healthy[0].ArmID)
	}
	if !healthy[0].HasCapability("review-code") {
		t.Errorf("expected capability review-code on generic arm")
	}
}

func TestMountBlogPublishMeshDeclarative(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg, err := config.LoadConfig("../../examples/blog_publish_mesh/blog_mesh.yaml")
	if err != nil {
		t.Fatalf("LoadConfig blog_mesh.yaml failed: %v", err)
	}
	// Resolve relative manifest paths against repo root for test
	for name, w := range cfg.Arms {
		w.ManifestPath = "../../" + w.ManifestPath
		cfg.Arms[name] = w
	}

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(16)
	defer b.Close()
	registry := ring.NewCapabilityRegistry(time.Minute)

	if err := MountConfiguredArms(ctx, cfg, sub, b, registry, costs); err != nil {
		t.Fatalf("MountConfiguredArms blog_mesh failed: %v", err)
	}

	healthy := registry.ListHealthyArms()
	if len(healthy) != 5 {
		t.Fatalf("expected 5 healthy declarative arms, got %d", len(healthy))
	}
}

func TestDiscoverWorkspaceArms(t *testing.T) {
	armsRoot := t.TempDir()
	armDir := armsRoot + "/arm-custom-ws"
	if err := os.MkdirAll(armDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(armDir+"/arm.yaml", []byte("arm:\n  id: arm-custom-ws\ncapabilities:\n  - name: ws-cap\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{}
	discoverWorkspaceArms(armsRoot, cfg)
	w, ok := cfg.Arms["arm-custom-ws"]
	if !ok {
		t.Fatalf("expected arm-custom-ws to be auto-discovered")
	}
	if w.Driver != "generic" {
		t.Errorf("expected generic driver, got %s", w.Driver)
	}
}

func TestArmDiscoveryMultiPathAndPeriodic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dirA := t.TempDir()
	dirB := t.TempDir()

	// Seed initial arm in dirA before startup
	if err := os.MkdirAll(dirA+"/arm-a", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dirA+"/arm-a/arm.yaml", []byte("arm:\n  id: arm-a\ncapabilities:\n  - name: cap-a\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Profile:   "local",
		Ring:      config.RingConfig{HeartbeatTTL: 5 * time.Second},
		Substrate: config.SubstrateConfig{DefaultTTL: time.Hour},
		ArmDiscovery: config.ArmDiscoveryConfig{
			Paths:          []string{dirA, dirB},
			ScanIntervalMs: 50,
		},
	}

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(8)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	if err := MountConfiguredArms(ctx, cfg, sub, b, reg, costs); err != nil {
		t.Fatalf("MountConfiguredArms failed: %v", err)
	}
	if len(reg.ListHealthyArms()) != 1 {
		t.Fatalf("expected 1 initial arm, got %d", len(reg.ListHealthyArms()))
	}

	// Simulate user uploading a new arm into dirB while running
	if err := os.MkdirAll(dirB+"/arm-b", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dirB+"/arm-b/arm.yaml", []byte("arm:\n  id: arm-b\ncapabilities:\n  - name: cap-b\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Wait up to 1s for periodic scanner to hot-mount arm-b
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(reg.ListHealthyArms()) == 2 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("expected periodic scanner to mount arm-b from second path, got %d arms", len(reg.ListHealthyArms()))
}

func TestMountDeclarativeExampleMeshes(t *testing.T) {
	cases := []struct {
		name     string
		cfgPath  string
		wantArms int
	}{
		{"aiops_triage_mesh", "../../examples/aiops_triage_mesh/triage_mesh.yaml", 3},
		{"local_quickstart", "../../examples/local_quickstart/quickstart_mesh.yaml", 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			cfg, err := config.LoadConfig(tc.cfgPath)
			if err != nil {
				t.Fatalf("LoadConfig %s failed: %v", tc.cfgPath, err)
			}
			for name, w := range cfg.Arms {
				w.ManifestPath = "../../" + w.ManifestPath
				cfg.Arms[name] = w
			}

			sub := substrate.NewInMemorySubstrate()
			costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
			b := bus.NewLocalNervousBus(16)
			defer b.Close()
			reg := ring.NewCapabilityRegistry(time.Minute)

			if err := MountConfiguredArms(ctx, cfg, sub, b, reg, costs); err != nil {
				t.Fatalf("MountConfiguredArms %s failed: %v", tc.name, err)
			}
			if got := len(reg.ListHealthyArms()); got != tc.wantArms {
				t.Fatalf("expected %d healthy arms for %s, got %d", tc.wantArms, tc.name, got)
			}
		})
	}
}
