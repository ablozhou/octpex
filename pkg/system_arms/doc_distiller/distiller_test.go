package docdistiller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"octpex/pkg/protocol"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

	// Test 2: Document with UTF-8 BOM and SLM offline advisory notice (using unreachable BaseURL)
	cfgAuto := Config{
		ArmID:   "test-distiller-auto",
		Engine:  "auto",
		BaseURL: "http://127.0.0.1:1",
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
	if !strings.Contains(res2.OutputMessage, "Notice: Local SLM Degraded") {
		t.Errorf("missing SLM degraded notice: %s", res2.OutputMessage)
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

func TestCleanSLMJSON(t *testing.T) {
	raw := "<think>reasoning here</think>\n```json\n{\"executive_summary\":[\"ok\"]}\n```"
	got := cleanSLMJSON(raw)
	want := `{"executive_summary":["ok"]}`
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestChunkDocumentText_UTF8Safe(t *testing.T) {
	line := strings.Repeat("中文文档测试行", 10) // 70 runes
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	chunks := chunkDocumentText(sb.String(), 200)
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if len([]rune(c)) > 200 {
			t.Errorf("chunk %d exceeded maxRunes: %d", i, len([]rune(c)))
		}
	}
}

func TestExecuteAnalysis_LargeFileChunkedAndDirectoryMapReduce(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":    "qwen3.5:4b",
			"response": fmt.Sprintf(`{"executive_summary":["summary %d"],"action_items":[{"task":"task %d","priority":"HIGH"}]}`, calls, calls),
			"done":     true,
		})
	}))
	defer srv.Close()

	// 1. Large file (> slmChunkMaxRunes) -> triggers chunking + reduce
	largeText := strings.Repeat("# Section\nThis is a long line of documentation for chunked Map-Reduce.\n", 120)
	cfg := Config{ArmID: "t-chunk", Engine: "ollama", Model: "qwen3.5:4b", BaseURL: srv.URL, Timeout: 5 * time.Second}
	rep, eng := executeAnalysis(context.Background(), cfg, "large.md", "file", largeText)
	if eng != "slm" || len(rep.ExecutiveSummary) == 0 || len(rep.ActionItems) < 2 {
		t.Fatalf("expected chunked SLM Map-Reduce result, got eng=%s rep=%+v", eng, rep)
	}

	// 2. Directory with 2 files -> processes each file separately
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.md"), []byte("# Doc A\nTODO: fix A"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "b.md"), []byte("# Doc B\nTODO: fix B"), 0644)
	beforeCalls := calls
	repDir, engDir := executeAnalysis(context.Background(), cfg, dir, "directory", "")
	if engDir != "slm" || calls-beforeCalls < 2 {
		t.Fatalf("expected >=2 per-file SLM calls, got eng=%s calls=%d", engDir, calls-beforeCalls)
	}
	if len(repDir.ActionItems) != 2 {
		t.Fatalf("expected 2 tagged action items from directory, got %+v", repDir.ActionItems)
	}
	if len(repDir.DirectoryIndex) != 2 {
		t.Fatalf("expected 2 directory index entries, got %+v", repDir.DirectoryIndex)
	}
}
