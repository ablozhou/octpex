package generic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"octpex/pkg/adapter"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/gates"
	"octpex/pkg/mcp"
	"octpex/pkg/protocol"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"octpex/pkg/tool"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// MCPClientFactory creates an mcp.Client for a configured MCPServerConfig.
// Defaults to mcp.NewStdioMCPClient when nil.
type MCPClientFactory func(cfg config.MCPServerConfig) mcp.Client

// ExtraToolBinding allows Go extensions to inject custom domain tools into a Generic Arm
// while still reusing arm.yaml, AGENT.md, SKILL.md, DynamicMCPBox, and the SLM ReAct loop.
type ExtraToolBinding struct {
	Schema  *tool.ToolSchema
	Handler tool.ToolHandlerFunc
}

// GenericArmConfig holds the full parameters needed to construct a generic arm from arm.yaml + workload config.
type GenericArmConfig struct {
	ArmID            string
	ManifestPath     string // path to arm.yaml (may be empty to use defaults)
	WorkloadCfg      config.ArmWorkloadConfig
	SLMProfile       *config.SLMProfileConfig
	TTL              time.Duration
	MCPClientFactory MCPClientFactory
	ExtraTools       []ExtraToolBinding       // Optional Go-native domain tools
	Verifier         gates.VerifierFunc       // Optional Gate 2 verifier for SLM output self-repair
	AgentPrompt      string                   // Optional top-level AGENT.md persona/instructions override
	SkillPrompts     []protocol.SkillManifest // Optional inline skills (e.g. injected via Web UI)
}

// GenericArmYAML extends the base arm manifest declaration with MCP, tools, and env support.
type GenericArmYAML struct {
	Arm struct {
		ID             string `json:"id"`
		RoleName       string `json:"role_name"`
		RuntimeAdapter string `json:"runtime_adapter"`
		HardwareTier   string `json:"hardware_tier"`
		Endpoint       string `json:"endpoint"`
	} `json:"arm"`
	Capabilities []struct {
		Name               string   `json:"name"`
		Description        string   `json:"description"`
		RequiredParameters []string `json:"required_parameters"`
		OptionalParameters []string `json:"optional_parameters"`
	} `json:"capabilities"`
	SLMProfile struct {
		Provider         string  `json:"provider"`
		Model            string  `json:"model"`
		Endpoint         string  `json:"endpoint"`
		SafeContextLimit int     `json:"safe_context_limit"`
		Temperature      float64 `json:"temperature"`
	} `json:"slm_profile"`
	EscalationGates struct {
		MaxReflexRetries     int     `json:"max_reflex_retries"`
		MinSystem1Confidence float64 `json:"min_system1_confidence"`
	} `json:"escalation_gates"`
	Skills []struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Category       string `json:"category"`
		ParentCategory string `json:"parent_category"`
		Description    string `json:"description"`
		File           string `json:"file"`
	} `json:"skills"`
	MCPServers []config.MCPServerConfig   `json:"mcp_servers"`
	Tools      []config.ToolBindingConfig `json:"tools"`
	Env        map[string]string          `json:"env"`
}

// LoadGenericArmYAML parses an arm.yaml file, trying the given path, then auto-discovering,
// and returns the extended generic manifest declaration.
func LoadGenericArmYAML(manifestPath string) (*GenericArmYAML, error) {
	var data []byte
	var err error

	if manifestPath != "" {
		data, err = os.ReadFile(manifestPath)
		if err != nil {
			return nil, fmt.Errorf("read arm manifest %s: %w", manifestPath, err)
		}
	} else {
		candidates := []string{"arm.yaml", "arm.yml", "arm.json"}
		for _, cand := range candidates {
			if _, statErr := os.Stat(cand); statErr == nil {
				data, _ = os.ReadFile(cand)
				break
			}
		}
	}
	if len(data) == 0 {
		return nil, nil
	}

	jsonData, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("decode arm manifest: %w", err)
	}

	var parsed GenericArmYAML
	if err := json.Unmarshal(jsonData, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal arm manifest: %w", err)
	}
	return &parsed, nil
}

// loadSkillPrompts reads SKILL.md files declared in arm.yaml and returns assembled skill manifests.
func loadSkillPrompts(manifestDir string, yamlSkills []struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Category       string `json:"category"`
	ParentCategory string `json:"parent_category"`
	Description    string `json:"description"`
	File           string `json:"file"`
}) []protocol.SkillManifest {
	skills := make([]protocol.SkillManifest, 0, len(yamlSkills))
	for _, sk := range yamlSkills {
		instructions := sk.Description
		if sk.File != "" {
			// Resolve relative to the manifest directory
			skillPath := sk.File
			if !filepath.IsAbs(skillPath) && manifestDir != "" {
				skillPath = filepath.Join(manifestDir, skillPath)
			}
			if content, readErr := os.ReadFile(skillPath); readErr == nil {
				instructions = string(content)
			}
		}
		skills = append(skills, protocol.SkillManifest{
			ID:             sk.ID,
			Name:           sk.Name,
			Category:       sk.Category,
			ParentCategory: sk.ParentCategory,
			Description:    sk.Description,
			SystemPrompt:   instructions,
			Version:        "1.0.0",
		})
	}
	return skills
}

// mergeEnv combines arm.yaml env with workload config env. Workload config takes precedence.
func mergeEnv(yamlEnv, workloadEnv map[string]string) map[string]string {
	merged := make(map[string]string)
	for k, v := range yamlEnv {
		merged[k] = v
	}
	for k, v := range workloadEnv {
		merged[k] = v
	}
	return merged
}

// mergeMCPServers combines arm.yaml MCP servers with workload config MCP servers.
// Workload config entries with the same name override arm.yaml entries.
func mergeMCPServers(yamlServers, workloadServers []config.MCPServerConfig) []config.MCPServerConfig {
	seen := make(map[string]int)
	merged := make([]config.MCPServerConfig, len(yamlServers))
	copy(merged, yamlServers)
	for i, s := range merged {
		seen[s.Name] = i
	}
	for _, s := range workloadServers {
		if idx, ok := seen[s.Name]; ok {
			merged[idx] = s
		} else {
			merged = append(merged, s)
		}
	}
	return merged
}

// mergeTools combines arm.yaml tools with workload config tools.
// Workload config entries with the same name override arm.yaml entries.
func mergeTools(yamlTools, workloadTools []config.ToolBindingConfig) []config.ToolBindingConfig {
	seen := make(map[string]int)
	merged := make([]config.ToolBindingConfig, len(yamlTools))
	copy(merged, yamlTools)
	for i, t := range merged {
		seen[t.Name] = i
	}
	for _, t := range workloadTools {
		if idx, ok := seen[t.Name]; ok {
			merged[idx] = t
		} else {
			merged = append(merged, t)
		}
	}
	return merged
}

// buildToolSchema generates a JSON schema for all enabled tools and MCP servers,
// suitable for embedding in ArmManifest.ToolSchema.
func buildToolSchema(tools []config.ToolBindingConfig, mcpServers []config.MCPServerConfig, extraTools []ExtraToolBinding) map[string]any {
	schema := make(map[string]any)
	enabledTools := make([]map[string]any, 0)
	for _, t := range tools {
		if t.IsEnabled() {
			entry := map[string]any{"name": t.Name, "type": "builtin"}
			if t.Config != nil {
				entry["config"] = t.Config
			}
			enabledTools = append(enabledTools, entry)
		}
	}
	for _, et := range extraTools {
		if et.Schema != nil {
			enabledTools = append(enabledTools, map[string]any{
				"name":        et.Schema.Name,
				"type":        "custom",
				"description": et.Schema.Description,
			})
		}
	}
	for _, m := range mcpServers {
		entry := map[string]any{
			"name":    m.Name,
			"type":    "mcp",
			"command": m.Command,
		}
		enabledTools = append(enabledTools, entry)
	}
	if len(enabledTools) > 0 {
		schema["tools"] = enabledTools
	}
	return schema
}

// NewGenericArm constructs a fully initialized generic arm from arm.yaml declarations and workload config.
// The arm supports three execution modes:
//   - Deterministic (TIER_0): when slm_profile is "none" and no MCP servers, uses NativeFSMAdapter
//   - SLM Reflex (TIER_1/2): when SLM profile is configured, uses NativeFSMAdapter with SLM-driven handler
//   - MCP Agent (TIER_1/2): when MCP servers are declared, tools are injected into the execution context
//
// All modes read capabilities, skills (SKILL.md), tools, MCP servers, and env from arm.yaml
// merged with the workload config from configs/<profile>.yaml.
func NewGenericArm(ctx context.Context, cfg GenericArmConfig, sub substrate.DataSubstrateSPI, costs *telemetry.FinOpsCollector) (*protocol.ArmManifest, bus.MessageHandler, error) {
	// 1. Load arm.yaml manifest (may be nil if no manifest exists)
	armYAML, _ := LoadGenericArmYAML(cfg.ManifestPath)
	if armYAML == nil {
		armYAML = &GenericArmYAML{}
	}

	// 2. Resolve arm identity
	armID := cfg.ArmID
	if armID == "" {
		armID = armYAML.Arm.ID
	}
	if armID == "" {
		return nil, nil, errors.New("generic_arm: arm_id is required (set in arm.yaml or workload config)")
	}

	roleName := armYAML.Arm.RoleName
	if roleName == "" {
		roleName = "Generic Arm Worker"
	}

	runtimeAdapter := armYAML.Arm.RuntimeAdapter
	if runtimeAdapter == "" {
		runtimeAdapter = "go-native-fsm"
	}

	hardwareTier := armYAML.Arm.HardwareTier
	if hardwareTier == "" {
		hardwareTier = cfg.WorkloadCfg.HardwareTier
	}

	endpoint := armYAML.Arm.Endpoint
	if endpoint == "" {
		if cfg.WorkloadCfg.Endpoint != "" {
			endpoint = cfg.WorkloadCfg.Endpoint
		} else {
			endpoint = "local://" + armID
		}
	}

	// 3. Resolve capability tags (arm.yaml capabilities + workload override)
	capTags := make([]string, 0)
	for _, c := range armYAML.Capabilities {
		if c.Name != "" {
			capTags = append(capTags, c.Name)
		}
	}
	if len(cfg.WorkloadCfg.CapabilityTags) > 0 {
		// Workload config tags override if explicitly set
		capTags = cfg.WorkloadCfg.CapabilityTags
	}
	if len(capTags) == 0 {
		return nil, nil, fmt.Errorf("generic_arm %s: at least one capability tag is required", armID)
	}

	// 4. Load AGENT.md (top-level arm persona) and skills from SKILL.md files
	manifestDir := ""
	if cfg.ManifestPath != "" {
		manifestDir = filepath.Dir(cfg.ManifestPath)
	}
	agentPrompt := strings.TrimSpace(cfg.AgentPrompt)
	if agentPrompt == "" && manifestDir != "" {
		agentPrompt = loadAgentDocument(manifestDir)
	}
	skills := loadSkillPrompts(manifestDir, armYAML.Skills)
	if len(cfg.SkillPrompts) > 0 {
		skills = append(skills, cfg.SkillPrompts...)
	}

	// 5. Merge MCP servers, tools, and env from arm.yaml and workload config
	mcpServers := mergeMCPServers(armYAML.MCPServers, cfg.WorkloadCfg.MCPServers)
	tools := mergeTools(armYAML.Tools, cfg.WorkloadCfg.Tools)
	env := mergeEnv(armYAML.Env, cfg.WorkloadCfg.Env)

	// 6. Build tool schema for manifest
	toolSchema := buildToolSchema(tools, mcpServers, cfg.ExtraTools)

	// 7. Resolve SLM profile
	var slmProfile protocol.SLMProfile
	if cfg.SLMProfile != nil {
		slmProfile = protocol.SLMProfile{
			Provider:         cfg.SLMProfile.Engine,
			Model:            cfg.SLMProfile.Model,
			SafeContextLimit: cfg.SLMProfile.ContextLimit,
		}
	} else if armYAML.SLMProfile.Model != "" {
		slmProfile = protocol.SLMProfile{
			Provider:         armYAML.SLMProfile.Provider,
			Model:            armYAML.SLMProfile.Model,
			SafeContextLimit: armYAML.SLMProfile.SafeContextLimit,
			Temperature:      float32(armYAML.SLMProfile.Temperature),
		}
	}

	// 8. Resolve escalation gates
	gates := protocol.DefaultEscalationGates()
	if armYAML.EscalationGates.MaxReflexRetries > 0 {
		gates.MaxReflexRetries = armYAML.EscalationGates.MaxReflexRetries
	}
	if armYAML.EscalationGates.MinSystem1Confidence > 0 {
		gates.MinSystem1Confidence = float32(armYAML.EscalationGates.MinSystem1Confidence)
	}

	// 9. Build the ArmManifest
	manifest := &protocol.ArmManifest{
		ArmID:           armID,
		RuntimeAdapter:  runtimeAdapter,
		RoleName:        roleName,
		CapabilityTags:  capTags,
		Skills:          skills,
		ToolSchema:      toolSchema,
		Endpoint:        endpoint,
		HardwareTier:    hardwareTier,
		SLMProfile:      slmProfile,
		EscalationGates: gates,
	}
	manifest.Telemetry.Status = "HEALTHY"
	manifest.TouchHeartbeat()

	// 10. Initialize DynamicMCPBox with built-in tools, custom Go ExtraTools, and declared MCP servers
	toolBox := tool.NewDynamicMCPBox()
	registerBuiltinTools(toolBox, tools, env)
	for _, et := range cfg.ExtraTools {
		if et.Schema != nil && et.Handler != nil {
			toolBox.RegisterTool(et.Schema, et.Handler)
		}
	}
	mcpErrors := attachMCPServers(ctx, toolBox, mcpServers, cfg.MCPClientFactory)

	// 11. Build the NativeFSM adapter and register a generic handler per capability
	arm := adapter.NewNativeFSMAdapter(sub)
	if err := arm.Init(ctx, manifest); err != nil {
		return nil, nil, err
	}

	// Build the system prompt: AGENT.md (if present) + SKILL.md prompts + available tool schemas
	var systemPromptParts []string
	if agentPrompt != "" {
		systemPromptParts = append(systemPromptParts, agentPrompt)
	}
	for _, sk := range skills {
		if sk.SystemPrompt != "" {
			systemPromptParts = append(systemPromptParts, sk.SystemPrompt)
		}
	}
	if toolPrompt := formatToolBoxPrompt(toolBox); toolPrompt != "" {
		systemPromptParts = append(systemPromptParts, toolPrompt)
	}
	systemPrompt := strings.Join(systemPromptParts, "\n\n---\n\n")

	// Build capability descriptions for routing metadata
	capDescriptions := make(map[string]string)
	for _, c := range armYAML.Capabilities {
		if c.Name != "" && c.Description != "" {
			capDescriptions[c.Name] = c.Description
		}
	}

	ttl := cfg.TTL
	if ttl == 0 {
		ttl = time.Hour
	}

	// The generic handler:
	// - Extracts parameters from NervousEnvelope
	// - Builds a prompt from system prompt + user input
	// - If SLM is available, runs a bounded ReAct tool-call loop against DynamicMCPBox (built-in + MCP tools)
	// - If no SLM, provides a structured metadata-rich response based on the declared capabilities
	// - Records telemetry and persists results to CAS substrate
	handler := func(stepCtx context.Context, envMsg *protocol.NervousEnvelope, storage substrate.DataSubstrateSPI) (*protocol.StepResult, error) {
		started := time.Now()
		params := envMsg.Parameters
		if params == nil {
			params = make(map[string]any)
		}

		// Extract the user prompt from parameters
		prompt, _ := params["prompt"].(string)
		if prompt == "" {
			prompt, _ = params["msg"].(string)
		}
		if prompt == "" {
			prompt, _ = params["text"].(string)
		}
		if prompt == "" {
			prompt, _ = params["content"].(string)
		}

		// Read from substrate if references exist
		if prompt == "" && len(envMsg.SubstrateRefs) > 0 {
			if storage != nil {
				data, _, err := storage.GetArtifact(stepCtx, envMsg.SubstrateRefs[0].URI)
				if err == nil {
					prompt = string(data)
				}
			}
		}

		// Build execution metadata
		meta := map[string]any{
			"trace_id":      envMsg.TraceID,
			"worker_id":     armID,
			"capability":    envMsg.TargetCapability,
			"generic_arm":   true,
			"skills_loaded": len(skills),
		}
		if len(mcpErrors) > 0 {
			meta["mcp_init_warnings"] = mcpErrors
		}

		if len(mcpServers) > 0 {
			mcpNames := make([]string, 0, len(mcpServers))
			for _, m := range mcpServers {
				mcpNames = append(mcpNames, m.Name)
			}
			meta["mcp_servers"] = mcpNames
		}

		enabledToolNames := make([]string, 0)
		for _, t := range tools {
			if t.IsEnabled() {
				enabledToolNames = append(enabledToolNames, t.Name)
			}
		}
		if len(enabledToolNames) > 0 {
			meta["tools"] = enabledToolNames
		}

		if len(env) > 0 {
			envKeys := make([]string, 0, len(env))
			for k := range env {
				envKeys = append(envKeys, k)
			}
			meta["env_keys"] = envKeys
		}

		capDesc := capDescriptions[envMsg.TargetCapability]
		if capDesc == "" {
			capDesc = envMsg.TargetCapability
		}

		// SLM execution path: if SLM profile is configured, run ReAct tool-call loop
		slmBaseURL := ""
		slmModel := ""
		if cfg.SLMProfile != nil {
			slmBaseURL = cfg.SLMProfile.ResolveBaseURL()
			slmModel = cfg.SLMProfile.Model
		} else if armYAML.SLMProfile.Endpoint != "" {
			slmBaseURL = armYAML.SLMProfile.Endpoint
			slmModel = armYAML.SLMProfile.Model
		}

		if slmBaseURL != "" && slmModel != "" {
			ollamaClient := adapter.NewOllamaClient(adapter.OllamaClientConfig{
				BaseURL: slmBaseURL,
				Model:   slmModel,
				Timeout: 30 * time.Second,
			})

			finalOutput, invokedTools, slmErr := runGenericSLMLoop(stepCtx, ollamaClient, toolBox, cfg.Verifier, systemPrompt, envMsg.TargetCapability, capDesc, params, prompt)
			if len(invokedTools) > 0 {
				meta["tools_invoked"] = invokedTools
			}
			if errors.Is(slmErr, errGate2Escalation) {
				meta["resolution_tier"] = "GATE2_ESCALATION"
				costs.RecordTask(telemetry.TaskRecord{
					TraceID:   envMsg.TraceID,
					ArmID:     armID,
					Level:     "BRAIN",
					Escalated: true,
					Duration:  time.Since(started),
				})
				return &protocol.StepResult{
					Status:        "ESCALATED",
					OutputMessage: fmt.Sprintf("gate 2 verifier failed: %v", slmErr),
					Metadata:      meta,
				}, nil
			}

			if slmErr == nil && strings.TrimSpace(finalOutput) != "" {
				// SLM succeeded: persist result
				resultBytes := []byte(finalOutput)
				uri := "sub://" + url.PathEscape(envMsg.SessionID) + "/generic-arm/" + url.PathEscape(envMsg.EnvelopeID) + ".json"
				version, putErr := storage.PutArtifact(stepCtx, uri, 0, resultBytes, ttl)
				if errors.Is(putErr, substrate.ErrCASConflict) {
					_, v, readErr := storage.GetArtifact(stepCtx, uri)
					if readErr != nil {
						return nil, readErr
					}
					version = v
				} else if putErr != nil {
					return nil, putErr
				}

				meta["resolution_tier"] = "TIER_1_SLM_GANGLION"
				meta["slm_model"] = slmModel

				costs.RecordTask(telemetry.TaskRecord{
					TraceID:  envMsg.TraceID,
					ArmID:    armID,
					Level:    "L1_SLM_GANGLION",
					Duration: time.Since(started),
				})

				return &protocol.StepResult{
					Status:        "SUCCESS",
					OutputMessage: finalOutput,
					SubstrateRefs: []protocol.SubstrateRef{{
						URI:         uri,
						Version:     version,
						ContentType: "application/json",
						ByteSize:    int64(len(resultBytes)),
					}},
					Metadata: meta,
				}, nil
			}
			// SLM failed: fall through to deterministic path
			meta["slm_error"] = "SLM unavailable or returned empty response"
		}

		// Deterministic execution path: build a structured response from declared metadata
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("=== Generic Arm [%s] Execution Report ===\n", armID))
		sb.WriteString(fmt.Sprintf("Capability: %s\n", envMsg.TargetCapability))
		if capDesc != envMsg.TargetCapability {
			sb.WriteString(fmt.Sprintf("Description: %s\n", capDesc))
		}
		sb.WriteString(fmt.Sprintf("Skills Loaded: %d\n", len(skills)))
		if len(mcpServers) > 0 {
			sb.WriteString(fmt.Sprintf("MCP Servers Available: %d\n", len(mcpServers)))
		}
		if len(enabledToolNames) > 0 {
			sb.WriteString(fmt.Sprintf("Tools Available: %s\n", strings.Join(enabledToolNames, ", ")))
		}
		if prompt != "" {
			sb.WriteString(fmt.Sprintf("\nInput Received: %d characters\n", len(prompt)))
		}
		sb.WriteString("\n[Status] Arm initialized and operational. Awaiting SLM sidecar for full inference capability.\n")

		resultBytes := []byte(sb.String())
		uri := "sub://" + url.PathEscape(envMsg.SessionID) + "/generic-arm/" + url.PathEscape(envMsg.EnvelopeID)
		version, putErr := storage.PutArtifact(stepCtx, uri, 0, resultBytes, ttl)
		if errors.Is(putErr, substrate.ErrCASConflict) {
			_, v, readErr := storage.GetArtifact(stepCtx, uri)
			if readErr != nil {
				return nil, readErr
			}
			version = v
		} else if putErr != nil {
			return nil, putErr
		}

		meta["resolution_tier"] = "TIER_0_DETERMINISTIC"
		costs.RecordTask(telemetry.TaskRecord{
			TraceID:  envMsg.TraceID,
			ArmID:    armID,
			Level:    "L0_DETERMINISTIC",
			Duration: time.Since(started),
		})

		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: sb.String(),
			SubstrateRefs: []protocol.SubstrateRef{{
				URI:         uri,
				Version:     version,
				ContentType: "text/plain",
				ByteSize:    int64(len(resultBytes)),
			}},
			Metadata: meta,
		}, nil
	}

	for _, capTag := range manifest.CapabilityTags {
		arm.RegisterHandler(capTag, handler)
	}

	return manifest, arm.ExecuteStep, nil
}

// registerBuiltinTools populates DynamicMCPBox with enabled built-in tools scoped by env.
func registerBuiltinTools(box *tool.DynamicMCPBox, tools []config.ToolBindingConfig, env map[string]string) {
	workspaceRoot := env["WORKSPACE_ROOT"]
	if workspaceRoot == "" {
		workspaceRoot = "."
	}

	resolveScopedPath := func(rel string) (string, error) {
		absRoot, err := filepath.Abs(workspaceRoot)
		if err != nil {
			return "", err
		}
		target := rel
		if !filepath.IsAbs(target) {
			target = filepath.Join(absRoot, target)
		}
		absTarget, err := filepath.Abs(target)
		if err != nil {
			return "", err
		}
		relCheck, err := filepath.Rel(absRoot, absTarget)
		if err != nil || strings.HasPrefix(relCheck, "..") {
			return "", fmt.Errorf("path %q escapes workspace root %q", rel, workspaceRoot)
		}
		return absTarget, nil
	}

	for _, t := range tools {
		if !t.IsEnabled() {
			continue
		}
		switch t.Name {
		case "read_file":
			box.RegisterTool(&tool.ToolSchema{
				Name:        "read_file",
				Description: "Reads the UTF-8 contents of a file inside the configured WORKSPACE_ROOT.",
				Parameters: map[string]any{
					"path": "relative or workspace-scoped file path",
				},
			}, func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
				p, _ := params["path"].(string)
				if p == "" {
					return &tool.ToolResult{ToolName: "read_file", Success: false, Error: "missing 'path' parameter"}, nil
				}
				safePath, err := resolveScopedPath(p)
				if err != nil {
					return &tool.ToolResult{ToolName: "read_file", Success: false, Error: err.Error()}, nil
				}
				data, err := os.ReadFile(safePath)
				if err != nil {
					return &tool.ToolResult{ToolName: "read_file", Success: false, Error: err.Error()}, nil
				}
				content := string(data)
				if len(content) > 16384 {
					content = content[:16384] + "\n...[truncated]"
				}
				return &tool.ToolResult{ToolName: "read_file", Success: true, Output: content}, nil
			})

		case "list_dir":
			box.RegisterTool(&tool.ToolSchema{
				Name:        "list_dir",
				Description: "Lists files and subdirectories inside the configured WORKSPACE_ROOT.",
				Parameters: map[string]any{
					"dir": "relative directory path (default '.')",
				},
			}, func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
				d, _ := params["dir"].(string)
				if d == "" {
					d = "."
				}
				safeDir, err := resolveScopedPath(d)
				if err != nil {
					return &tool.ToolResult{ToolName: "list_dir", Success: false, Error: err.Error()}, nil
				}
				entries, err := os.ReadDir(safeDir)
				if err != nil {
					return &tool.ToolResult{ToolName: "list_dir", Success: false, Error: err.Error()}, nil
				}
				var names []string
				for _, e := range entries {
					suffix := ""
					if e.IsDir() {
						suffix = "/"
					}
					names = append(names, e.Name()+suffix)
				}
				return &tool.ToolResult{ToolName: "list_dir", Success: true, Output: strings.Join(names, "\n")}, nil
			})

		case "env_info":
			box.RegisterTool(&tool.ToolSchema{
				Name:        "env_info",
				Description: "Returns non-secret environment variables configured for this arm.",
				Parameters:  map[string]any{},
			}, func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
				b, _ := json.Marshal(env)
				return &tool.ToolResult{ToolName: "env_info", Success: true, Output: string(b)}, nil
			})

		case "write_file":
			box.RegisterTool(&tool.ToolSchema{
				Name:        "write_file",
				Description: "Writes UTF-8 content to a file inside the configured WORKSPACE_ROOT.",
				Parameters: map[string]any{
					"path":    "relative or workspace-scoped output file path",
					"content": "UTF-8 file content to write",
				},
			}, func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
				p, _ := params["path"].(string)
				content, _ := params["content"].(string)
				if p == "" {
					return &tool.ToolResult{ToolName: "write_file", Success: false, Error: "missing 'path' parameter"}, nil
				}
				safePath, err := resolveScopedPath(p)
				if err != nil {
					return &tool.ToolResult{ToolName: "write_file", Success: false, Error: err.Error()}, nil
				}
				if err := os.MkdirAll(filepath.Dir(safePath), 0755); err != nil {
					return &tool.ToolResult{ToolName: "write_file", Success: false, Error: err.Error()}, nil
				}
				if err := os.WriteFile(safePath, []byte(content), 0644); err != nil {
					return &tool.ToolResult{ToolName: "write_file", Success: false, Error: err.Error()}, nil
				}
				return &tool.ToolResult{
					ToolName: "write_file",
					Success:  true,
					Output:   fmt.Sprintf("wrote %d bytes to %s", len(content), p),
				}, nil
			})
		}
	}
}

// attachMCPServers connects to declared MCP servers and registers their tools into DynamicMCPBox.
// Failures are recorded as non-fatal warnings so offline/declarative runs still initialize cleanly.
func attachMCPServers(ctx context.Context, box *tool.DynamicMCPBox, servers []config.MCPServerConfig, factory MCPClientFactory) []string {
	var warnings []string
	for _, srv := range servers {
		if len(srv.Command) == 0 {
			warnings = append(warnings, fmt.Sprintf("mcp server %q has empty command", srv.Name))
			continue
		}
		var client mcp.Client
		if factory != nil {
			client = factory(srv)
		} else {
			args := append([]string{}, srv.Command[1:]...)
			args = append(args, srv.Args...)
			client = mcp.NewStdioMCPClient(srv.Command[0], args...)
		}
		timeout := 10 * time.Second
		if srv.Timeout > 0 {
			timeout = time.Duration(srv.Timeout) * time.Second
		}
		initCtx, cancel := context.WithTimeout(ctx, timeout)
		if err := client.Initialize(initCtx); err != nil {
			cancel()
			_ = client.Close()
			warnings = append(warnings, fmt.Sprintf("mcp %q init failed: %v", srv.Name, err))
			continue
		}
		if err := box.RegisterMCPServer(initCtx, client); err != nil {
			cancel()
			_ = client.Close()
			warnings = append(warnings, fmt.Sprintf("mcp %q list tools failed: %v", srv.Name, err))
			continue
		}
		cancel()
	}
	return warnings
}

func formatToolBoxPrompt(box *tool.DynamicMCPBox) string {
	tools := box.ListTools()
	if len(tools) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Available Tools\n")
	sb.WriteString("If you need to invoke a tool before answering, reply ONLY with a JSON object:\n")
	sb.WriteString(`{"tool": "<tool_name>", "arguments": {<params>}}` + "\n\n")
	for _, t := range tools {
		paramsJSON, _ := json.Marshal(t.Parameters)
		sb.WriteString(fmt.Sprintf("- `%s`: %s (params: %s)\n", t.Name, t.Description, string(paramsJSON)))
	}
	return sb.String()
}

type slmToolCall struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
}

var errGate2Escalation = errors.New("gate 2 verification exhausted")

func runGenericSLMLoop(ctx context.Context, client *adapter.OllamaClient, box *tool.DynamicMCPBox, verifier gates.VerifierFunc, systemPrompt, capName, capDesc string, params map[string]any, prompt string) (string, []string, error) {
	const maxSteps = 4
	var history strings.Builder
	history.WriteString(fmt.Sprintf("Capability: %s\nDescription: %s\n\nParameters: %v\n\nInput:\n%s", capName, capDesc, params, prompt))

	var invoked []string
	var lastVerifyErr error
	for step := 0; step < maxSteps; step++ {
		userPrompt := history.String()
		if len(userPrompt) > 8000 {
			userPrompt = userPrompt[len(userPrompt)-8000:]
		}
		genCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
		resp, err := client.Generate(genCtx, userPrompt, systemPrompt, true)
		cancel()
		if err != nil {
			return "", invoked, err
		}
		if resp == nil || strings.TrimSpace(resp.Response) == "" {
			return "", invoked, errors.New("empty SLM response")
		}

		trimmed := strings.TrimSpace(resp.Response)
		var tc slmToolCall
		if json.Unmarshal([]byte(trimmed), &tc) == nil && tc.Tool != "" {
			if _, inspectErr := box.InspectTool(ctx, tc.Tool); inspectErr == nil {
				invoked = append(invoked, tc.Tool)
				toolRes, callErr := box.InvokeTool(ctx, tc.Tool, tc.Arguments)
				var obs string
				if callErr != nil {
					obs = fmt.Sprintf("Tool error: %v", callErr)
				} else if !toolRes.Success {
					obs = fmt.Sprintf("Tool failed: %s", toolRes.Error)
				} else {
					obs = toolRes.Output
				}
				history.WriteString(fmt.Sprintf("\n\n[Tool Call: %s]\n[Tool Observation]:\n%s\n\nNow provide your final response.", tc.Tool, obs))
				continue
			}
		}

		if verifier != nil {
			if vErr := verifier(ctx, []byte(trimmed)); vErr != nil {
				lastVerifyErr = vErr
				history.WriteString(fmt.Sprintf("\n\n[Gate 2 Critique]: Your previous output failed validation (%v). Fix it and return a valid response.", vErr))
				continue
			}
		}
		return trimmed, invoked, nil
	}
	if lastVerifyErr != nil {
		return "", invoked, fmt.Errorf("%w: %v", errGate2Escalation, lastVerifyErr)
	}
	return "", invoked, errors.New("exceeded maximum tool-call iterations")
}

// loadAgentDocument auto-discovers AGENT.md, AGENTS.md, or CLAUDE.md in the arm directory.
func loadAgentDocument(manifestDir string) string {
	for _, name := range []string{"AGENT.md", "AGENTS.md", "CLAUDE.md"} {
		if data, err := os.ReadFile(filepath.Join(manifestDir, name)); err == nil {
			if trimmed := strings.TrimSpace(string(data)); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}
