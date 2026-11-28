package docdistiller

import (
	"context"
	"encoding/json"
	"octpex/pkg/protocol"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentDistillerArm(t *testing.T) {
	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())

	cfg := Config{
		ArmID:  "test-distiller",
		Engine: "deterministic",
	}

	manifest, handler, err := NewDocumentDistillerArm(ctx, cfg, sub, costs)
	if err != nil {
		t.Fatalf("failed to create distiller arm: %v", err)
	}

	if manifest.ArmID != "test-distiller" {
		t.Errorf("expected ArmID 'test-distiller', got '%s'", manifest.ArmID)
	}
	if !manifest.HasCapability("analyze-document") {
		t.Errorf("manifest missing 'analyze-document'")
	}

	rawDoc := `# Product Roadmap
## Q1 Deliverables
We need to deliver the v1 API gateway.
- [ ] Deploy gateway to staging
TODO: Review database migrations
`
	env := protocol.NewEnvelope("env-1", "tr-1", "sess-1", protocol.PlaneVertical, protocol.MsgTaskDispatch, "test")
	env.TargetCapability = "analyze-document"
	env.Parameters = map[string]any{
		"text": rawDoc,
	}

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("handler failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	if !strings.Contains(res.OutputMessage, "Executive Summary") {
		t.Errorf("output missing Executive Summary: %s", res.OutputMessage)
	}
	if !strings.Contains(res.OutputMessage, "Deploy gateway to staging") {
		t.Errorf("output missing action item: %s", res.OutputMessage)
	}

	// Verify CAS artifact
	data, _, err := sub.GetArtifact(ctx, res.SubstrateRefs[0].URI)
	if err != nil {
		t.Fatalf("failed to get artifact: %v", err)
	}
	var rep DocumentAnalysisReport
	if err := json.Unmarshal(data, &rep); err != nil {
		t.Fatalf("failed to unmarshal report: %v", err)
	}
	if len(rep.ActionItems) != 2 {
		t.Errorf("expected 2 action items, got %d", len(rep.ActionItems))
	}

	// Test 2: Document with UTF-8 BOM and SLM offline advisory notice
	cfgAuto := Config{
		ArmID:  "test-distiller-auto",
		Engine: "auto",
	}
	_, autoHandler, err := NewDocumentDistillerArm(ctx, cfgAuto, sub, costs)
	if err != nil {
		t.Fatalf("failed to create auto distiller arm: %v", err)
	}

	bomDoc := "\xef\xbb\xbf# Strategy Overview\n\n## 1. Vision\nThis document describes the engineering methodology.\n"
	env2 := protocol.NewEnvelope("env-2", "tr-2", "sess-2", protocol.PlaneVertical, protocol.MsgTaskDispatch, "test")
	env2.TargetCapability = "analyze-document"
	env2.Parameters = map[string]any{
		"text": bomDoc,
	}
	res2, err := autoHandler(ctx, env2)
	if err != nil {
		t.Fatalf("handler failed on BOM doc: %v", err)
	}
	if !strings.Contains(res2.OutputMessage, "Strategy Overview") {
		t.Errorf("title not extracted correctly: %s", res2.OutputMessage)
	}
	if !strings.Contains(res2.OutputMessage, "Notice: Local SLM Offline") {
		t.Errorf("missing SLM offline notice: %s", res2.OutputMessage)
	}

	// Test 3: Document ingested via sub:// CAS substrate URI
	subDocURI := "sub://sess-cas-test/docs/architecture.md"
	subDocContent := []byte("# Distributed Architecture\n## System Overview\nOctpex uses CAS substrate for zero-copy data transfer.\nTODO: Complete federation routing tests\n")
	_, err = sub.PutArtifact(ctx, subDocURI, 0, subDocContent, 0)
	if err != nil {
		t.Fatalf("failed to put artifact into substrate: %v", err)
	}

	env3 := protocol.NewEnvelope("env-3", "tr-3", "sess-3", protocol.PlaneVertical, protocol.MsgTaskDispatch, "test")
	env3.TargetCapability = "analyze-document"
	env3.Parameters = map[string]any{
		"uri": subDocURI,
	}

	res3, err := handler(ctx, env3)
	if err != nil {
		t.Fatalf("handler failed on sub:// URI: %v", err)
	}
	if res3.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res3.Status)
	}
	if !strings.Contains(res3.OutputMessage, "Distributed Architecture") {
		t.Errorf("expected output to contain title from substrate artifact: %s", res3.OutputMessage)
	}
	if !strings.Contains(res3.OutputMessage, "Complete federation routing tests") {
		t.Errorf("expected output to extract action item from substrate artifact: %s", res3.OutputMessage)
	}
	if res3.Metadata["source_type"] != "substrate" {
		t.Errorf("expected source_type 'substrate', got %v", res3.Metadata["source_type"])
	}

	// Test 4: Dynamic stat classification for extensionless files and directories
	tmpDir := t.TempDir()
	extlessPath := filepath.Join(tmpDir, "NOTICE")
	_ = os.WriteFile(extlessPath, []byte("# Open Source Notice\nImportant legal terms.\nTODO: Update license attribution\n"), 0644)

	// Ingesting extensionless file passed via directory parameter (handler automatically resolves as file)
	env4 := protocol.NewEnvelope("env-4", "tr-4", "sess-4", protocol.PlaneVertical, protocol.MsgTaskDispatch, "test")
	env4.TargetCapability = "analyze-document"
	env4.Parameters = map[string]any{
		"directory": extlessPath,
	}

	res4, err := handler(ctx, env4)
	if err != nil {
		t.Fatalf("handler failed on extensionless file: %v", err)
	}
	if res4.Metadata["source_type"] != "file" {
		t.Errorf("expected source_type 'file' for extensionless file, got %v", res4.Metadata["source_type"])
	}
	if !strings.Contains(res4.OutputMessage, "Open Source Notice") {
		t.Errorf("expected output to contain content from extensionless file: %s", res4.OutputMessage)
	}
}
