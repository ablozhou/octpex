package generic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"octpex/pkg/config"
	"octpex/pkg/mcp"
	"octpex/pkg/protocol"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"octpex/pkg/tool"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewGenericArm_DeterministicAndMerge(t *testing.T) {
	tmpDir := t.TempDir()

	// Write a Claude-compliant SKILL.md
	skillDir := filepath.Join(tmpDir, "skills", "code_review")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\nname: code_review\ndescription: Reviews diffs\n---\n# Code Review Skill\nCheck for bugs."
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0644); err != nil {
		t.Fatal(err)
	}

	// Write arm.yaml with capabilities, mcp_servers, tools, env, skills
	armYAML := `
arm:
  id: "arm-code-reviewer"
  role_name: "Code Review Arm"
  runtime_adapter: "slm-ganglion"
  hardware_tier: "TIER_1_SLM_EDGE"
capabilities:
  - name: "review-code"
    description: "Reviews code diffs for bugs and security issues."
mcp_servers:
  - name: "git"
    command: ["uvx", "mcp-server-git"]
tools:
  - name: "read_file"
    enabled: true
  - name: "shell_exec"
    enabled: false
env:
  WORKSPACE_ROOT: "/default/ws"
  LOG_LEVEL: "info"
skills:
  - id: "code_review"
    name: "Code Review"
    category: "dev/review"
    description: "Reviews diffs"
    file: "skills/code_review/SKILL.md"
`
	manifestPath := filepath.Join(tmpDir, "arm.yaml")
	if err := os.WriteFile(manifestPath, []byte(armYAML), 0644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())

	enabledTrue := true
	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ArmID:        "arm-code-reviewer-1",
		ManifestPath: manifestPath,
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver: "generic",
			Env: map[string]string{
				"WORKSPACE_ROOT": "/override/ws",
			},
			Tools: []config.ToolBindingConfig{
				{Name: "grep_search", Enabled: &enabledTrue},
			},
			MCPServers: []config.MCPServerConfig{
				{Name: "filesystem", Command: []string{"npx", "-y", "server-fs"}},
			},
		},
		TTL: time.Minute,
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm failed: %v", err)
	}

	if manifest.ArmID != "arm-code-reviewer-1" {
		t.Errorf("expected ArmID arm-code-reviewer-1, got %s", manifest.ArmID)
	}
	if len(manifest.CapabilityTags) != 1 || manifest.CapabilityTags[0] != "review-code" {
		t.Errorf("unexpected capability tags: %+v", manifest.CapabilityTags)
	}
	if len(manifest.Skills) != 1 || !strings.Contains(manifest.Skills[0].SystemPrompt, "Code Review Skill") {
		t.Errorf("expected SKILL.md prompt to be loaded, got: %+v", manifest.Skills)
	}
	toolsSlice, ok := manifest.ToolSchema["tools"].([]map[string]any)
	if !ok || len(toolsSlice) != 4 {
		// 2 enabled builtin tools (read_file, grep_search; shell_exec disabled) + 2 mcp servers (git, filesystem) = 4
		t.Errorf("expected 4 enabled tool/mcp entries in ToolSchema, got %+v", manifest.ToolSchema)
	}

	// Execute deterministic step
	env := protocol.NewEnvelope("env-1", "tr-1", "sess-1", protocol.PlaneVertical, protocol.MsgTaskDispatch, "octo-brain")
	env.TargetCapability = "review-code"
	env.Parameters["msg"] = "diff --git a/main.go b/main.go"

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("ExecuteStep failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	if res.Metadata["resolution_tier"] != "TIER_0_DETERMINISTIC" {
		t.Errorf("expected TIER_0_DETERMINISTIC, got %v", res.Metadata["resolution_tier"])
	}
	if !strings.Contains(res.OutputMessage, "Tools Available: read_file, grep_search") {
		t.Errorf("unexpected output message: %s", res.OutputMessage)
	}
	if len(res.SubstrateRefs) != 1 {
		t.Errorf("expected 1 substrate ref, got %d", len(res.SubstrateRefs))
	}
}

func TestNewGenericArm_SLMExecution(t *testing.T) {
	// Mock Ollama server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/generate" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":    "qwen2.5:1.5b",
				"response": `{"summary":"looks clean","issues":[]}`,
				"done":     true,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())

	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ArmID: "arm-slm-generic",
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver:         "generic",
			CapabilityTags: []string{"summarize-text"},
		},
		SLMProfile: &config.SLMProfileConfig{
			Engine:  "ollama",
			Model:   "qwen2.5:1.5b",
			BaseURL: srv.URL,
		},
		TTL: time.Minute,
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm SLM failed: %v", err)
	}

	env := protocol.NewEnvelope("env-2", "tr-2", "sess-2", protocol.PlaneVertical, protocol.MsgTaskDispatch, "octo-brain")
	env.TargetCapability = manifest.CapabilityTags[0]
	env.Parameters["msg"] = "Please summarize this text."

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("ExecuteStep failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	if res.Metadata["resolution_tier"] != "TIER_1_SLM_GANGLION" {
		t.Errorf("expected TIER_1_SLM_GANGLION, got %v", res.Metadata["resolution_tier"])
	}
	if !strings.Contains(res.OutputMessage, "looks clean") {
		t.Errorf("expected SLM output, got %s", res.OutputMessage)
	}
}

func TestNewGenericArm_ValidationErrors(t *testing.T) {
	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())

	if _, _, err := NewGenericArm(ctx, GenericArmConfig{}, sub, costs); err == nil {
		t.Error("expected error when arm_id is missing")
	}
	if _, _, err := NewGenericArm(ctx, GenericArmConfig{ArmID: "arm-no-caps"}, sub, costs); err == nil {
		t.Error("expected error when capability_tags are missing")
	}
}

type mockMCPClient struct {
	tools []mcp.Tool
	calls map[string]string
}

func (m *mockMCPClient) Initialize(ctx context.Context) error { return nil }
func (m *mockMCPClient) ListTools(ctx context.Context) ([]mcp.Tool, error) {
	return m.tools, nil
}
func (m *mockMCPClient) CallTool(ctx context.Context, name string, args map[string]interface{}) (*mcp.CallToolResult, error) {
	out := m.calls[name]
	return &mcp.CallToolResult{
		Content: []struct {
			Type string `json:"type"`
			Text string `json:"text,omitempty"`
		}{{Type: "text", Text: out}},
	}, nil
}
func (m *mockMCPClient) Close() error { return nil }

func TestNewGenericArm_ToolCallAndMCPLoop(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "sample.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			http.NotFound(w, r)
			return
		}
		step++
		var reply string
		switch step {
		case 1:
			reply = `{"tool":"read_file","arguments":{"path":"sample.go"}}`
		case 2:
			reply = `{"tool":"git_status","arguments":{}}`
		default:
			reply = `{"review":"sample.go is valid and working tree is clean"}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":    "qwen2.5-coder:1.5b",
			"response": reply,
			"done":     true,
		})
	}))
	defer srv.Close()

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	enabledTrue := true

	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ArmID: "arm-tool-loop",
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver:         "generic",
			CapabilityTags: []string{"review-code"},
			Tools: []config.ToolBindingConfig{
				{Name: "read_file", Enabled: &enabledTrue},
			},
			MCPServers: []config.MCPServerConfig{
				{Name: "git", Command: []string{"mock-git-mcp"}},
			},
			Env: map[string]string{
				"WORKSPACE_ROOT": wsDir,
			},
		},
		SLMProfile: &config.SLMProfileConfig{
			Engine:  "ollama",
			Model:   "qwen2.5-coder:1.5b",
			BaseURL: srv.URL,
		},
		MCPClientFactory: func(cfg config.MCPServerConfig) mcp.Client {
			return &mockMCPClient{
				tools: []mcp.Tool{{Name: "git_status", Description: "Shows git status"}},
				calls: map[string]string{"git_status": "clean"},
			}
		},
		TTL: time.Minute,
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm failed: %v", err)
	}

	env := protocol.NewEnvelope("env-loop", "tr-loop", "sess-loop", protocol.PlaneVertical, protocol.MsgTaskDispatch, "octo-brain")
	env.TargetCapability = manifest.CapabilityTags[0]
	env.Parameters["msg"] = "Review sample.go and check git status"

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("ExecuteStep failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	if !strings.Contains(res.OutputMessage, "working tree is clean") {
		t.Errorf("unexpected final output: %s", res.OutputMessage)
	}
	invoked, _ := res.Metadata["tools_invoked"].([]string)
	if len(invoked) != 2 || invoked[0] != "read_file" || invoked[1] != "git_status" {
		t.Errorf("expected tools_invoked [read_file git_status], got %v", res.Metadata["tools_invoked"])
	}
}

func TestNewGenericArm_WriteFileTool(t *testing.T) {
	wsDir := t.TempDir()
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			http.NotFound(w, r)
			return
		}
		step++
		reply := `{"status":"published"}`
		if step == 1 {
			reply = `{"tool":"write_file","arguments":{"path":"post.md","content":"# Hello\nBody"}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":    "qwen3.5:4b",
			"response": reply,
			"done":     true,
		})
	}))
	defer srv.Close()

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	enabledTrue := true

	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ArmID: "arm-publisher-test",
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver:         "generic",
			CapabilityTags: []string{"publish-article"},
			Tools:          []config.ToolBindingConfig{{Name: "write_file", Enabled: &enabledTrue}},
			Env:            map[string]string{"WORKSPACE_ROOT": wsDir},
		},
		SLMProfile: &config.SLMProfileConfig{
			Engine:  "ollama",
			Model:   "qwen3.5:4b",
			BaseURL: srv.URL,
		},
		TTL: time.Minute,
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm write_file failed: %v", err)
	}

	env := protocol.NewEnvelope("env-wf", "tr-wf", "sess-wf", protocol.PlaneVertical, protocol.MsgTaskDispatch, "octo-brain")
	env.TargetCapability = manifest.CapabilityTags[0]
	env.Parameters["msg"] = "Publish post.md"

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("ExecuteStep failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS, got %s", res.Status)
	}
	data, err := os.ReadFile(filepath.Join(wsDir, "post.md"))
	if err != nil || string(data) != "# Hello\nBody" {
		t.Fatalf("expected post.md written in workspace, got %q err=%v", string(data), err)
	}
}

func TestNewGenericArm_ExtraToolsAndVerifier(t *testing.T) {
	step := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			http.NotFound(w, r)
			return
		}
		step++
		var reply string
		switch step {
		case 1:
			reply = `{"tool":"calc_headroom","arguments":{"p99":180,"target":250}}`
		case 2:
			// Intentionally invalid output to trigger Gate 2 Verifier critique
			reply = `{"status":"UNKNOWN"}`
		default:
			reply = `{"status":"PASS","headroom_ms":70}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":    "qwen3.5:4b",
			"response": reply,
			"done":     true,
		})
	}))
	defer srv.Close()

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())

	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ArmID: "arm-ext-test",
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver:         "generic",
			CapabilityTags: []string{"audit-sla"},
		},
		SLMProfile: &config.SLMProfileConfig{
			Engine:  "ollama",
			Model:   "qwen3.5:4b",
			BaseURL: srv.URL,
		},
		ExtraTools: []ExtraToolBinding{
			{
				Schema: &tool.ToolSchema{Name: "calc_headroom", Description: "Compute SLA headroom"},
				Handler: func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
					return &tool.ToolResult{ToolName: "calc_headroom", Success: true, Output: `{"headroom_ms":70}`}, nil
				},
			},
		},
		Verifier: func(ctx context.Context, output []byte) error {
			var m map[string]any
			if err := json.Unmarshal(output, &m); err != nil {
				return err
			}
			if m["status"] != "PASS" && m["status"] != "BREACH" {
				return os.ErrInvalid
			}
			return nil
		},
		TTL: time.Minute,
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm extension failed: %v", err)
	}

	env := protocol.NewEnvelope("env-ext", "tr-ext", "sess-ext", protocol.PlaneVertical, protocol.MsgTaskDispatch, "octo-brain")
	env.TargetCapability = manifest.CapabilityTags[0]
	env.Parameters["msg"] = "Audit SLA"

	res, err := handler(ctx, env)
	if err != nil {
		t.Fatalf("ExecuteStep failed: %v", err)
	}
	if res.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS after Gate 2 self-repair, got %s", res.Status)
	}
	if !strings.Contains(res.OutputMessage, `"headroom_ms":70`) {
		t.Errorf("unexpected output: %s", res.OutputMessage)
	}
}

func TestNewGenericArm_LoadsAgentMD(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "AGENT.md"), []byte("# Global Arm Persona\nAlways answer in strict JSON."), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "arm.yaml"), []byte(`
arm:
  id: "arm-agent-md"
  role_name: "Agent MD Test Arm"
capabilities:
  - name: "test-cap"
    description: "Tests AGENT.md loading"
`), 0644); err != nil {
		t.Fatal(err)
	}

	var capturedSystem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		capturedSystem, _ = body["system"].(string)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"response": `{"ok":true}`, "done": true})
	}))
	defer srv.Close()

	ctx := context.Background()
	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	manifest, handler, err := NewGenericArm(ctx, GenericArmConfig{
		ManifestPath: filepath.Join(tmpDir, "arm.yaml"),
		SLMProfile:   &config.SLMProfileConfig{Engine: "ollama", Model: "qwen3.5:4b", BaseURL: srv.URL},
	}, sub, costs)
	if err != nil {
		t.Fatalf("NewGenericArm failed: %v", err)
	}

	env := protocol.NewEnvelope("e-agent", "t-agent", "s-agent", protocol.PlaneVertical, protocol.MsgTaskDispatch, "brain")
	env.TargetCapability = manifest.CapabilityTags[0]
	env.Parameters["msg"] = "hello"
	if _, err := handler(ctx, env); err != nil {
		t.Fatalf("handler failed: %v", err)
	}
	if !strings.Contains(capturedSystem, "Global Arm Persona") {
		t.Errorf("expected AGENT.md content in system prompt, got %q", capturedSystem)
	}
}
