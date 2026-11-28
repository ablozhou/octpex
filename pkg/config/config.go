package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/goccy/go-yaml"
	"os"

	"time"
)

// Config represents the complete runtime configuration of Octpex.
type Config struct {
	Profile      string                       `json:"profile"`
	Brain        BrainConfig                  `json:"brain"`
	Ring         RingConfig                   `json:"ring"`
	Substrate    SubstrateConfig              `json:"substrate"`
	Bus          BusConfig                    `json:"bus"`
	Sandbox      SandboxConfig                `json:"sandbox"`
	LLMProviders map[string]LLMProviderConfig `json:"llm_providers,omitempty"`
	SLMCatalog   SLMCatalogConfig             `json:"slm_catalog,omitempty"`
	ArmsManager  ArmsManagerConfig            `json:"arms_manager,omitempty"`
	ArmDiscovery ArmDiscoveryConfig           `json:"arm_discovery,omitempty"`
	Arms         map[string]ArmWorkloadConfig `json:"arms,omitempty"`
}

// ArmDiscoveryConfig configures automatic multi-path scanning for user-uploaded arms.
type ArmDiscoveryConfig struct {
	Enabled        *bool    `json:"enabled,omitempty"`
	Paths          []string `json:"paths,omitempty"`            // Directories to scan (default: ["arms"])
	ScanIntervalMs int64    `json:"scan_interval_ms,omitempty"` // Periodic rescan interval in ms (0 = startup only)
}

// IsEnabled returns whether arm directory auto-discovery is active (default: true).
func (d ArmDiscoveryConfig) IsEnabled() bool {
	if d.Enabled != nil {
		return *d.Enabled
	}
	return true
}

// ArmsManagerConfig provides top-level orchestration controls for edge arms.
// Accepts:
// 1. List of key-value toggles:
//    arms_manager:
//      - arm-doc-distiller: true
//      - arm-log-processor: false
// 2. Map of key-value toggles:
//    arms_manager:
//      arm-doc-distiller: true
//      arm-log-processor: false
// If an arm is not explicitly listed, it defaults to true.
type ArmsManagerConfig struct {
	MasterEnabled *bool           `json:"enabled,omitempty"`
	Switches      map[string]bool `json:"switches,omitempty"`
}

func (a *ArmsManagerConfig) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if a.Switches == nil {
		a.Switches = make(map[string]bool)
	}

	// Format 1: List of maps (e.g. [{"arm-doc-distiller": true}, {"arm-log-processor": false}])
	var listItems []map[string]any
	if err := json.Unmarshal(data, &listItems); err == nil {
		for _, item := range listItems {
			for k, v := range item {
				if b, ok := v.(bool); ok {
					a.Switches[k] = b
				}
			}
		}
		return nil
	}

	// Format 2: Direct map (e.g. {"arm-doc-distiller": true, "arm-log-processor": false})
	var rawMap map[string]any
	if err := json.Unmarshal(data, &rawMap); err == nil {
		for k, v := range rawMap {
			if k == "enabled" {
				if b, ok := v.(bool); ok {
					a.MasterEnabled = &b
				}
				continue
			}
			if b, ok := v.(bool); ok {
				a.Switches[k] = b
			}
		}
		return nil
	}

	return nil
}

// LLMProviderConfig defines credentials and parameters for a frontier LLM provider.
type LLMProviderConfig struct {
	Provider    string  `json:"provider"` // "openai", "anthropic", "gemini", "deepseek", etc.
	BaseURL     string  `json:"base_url"`
	APIKeyEnv   string  `json:"api_key_env"`
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	Purpose     string  `json:"purpose"`
}

// SLMProfileConfig defines local small model parameters for edge ganglion sidecars.
type SLMProfileConfig struct {
	Engine       string         `json:"engine"` // "ollama", "llama.cpp", "vllm"
	Image        string         `json:"image"`
	BaseURL      string         `json:"base_url,omitempty"`
	Endpoint     string         `json:"endpoint,omitempty"`
	Host         string         `json:"host,omitempty"`
	Model        string         `json:"model"`
	Port         int            `json:"port"` // Default: 11434
	ContextLimit int            `json:"context_limit"`
	Resources    map[string]any `json:"resources,omitempty"`
	Purpose      string         `json:"purpose"`
}

// ResolveBaseURL determines the HTTP endpoint for this SLM profile from configuration.
func (p SLMProfileConfig) ResolveBaseURL() string {
	if p.BaseURL != "" {
		return p.BaseURL
	}
	if p.Endpoint != "" {
		return p.Endpoint
	}
	host := p.Host
	if host == "" {
		host = "localhost"
	}
	port := p.Port
	if port <= 0 {
		port = 11434
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

// SLMCatalogConfig manages the pool of local SLM profiles and sets the default fallback.
type SLMCatalogConfig struct {
	DefaultSLM string                      `json:"default_slm"`
	Profiles   map[string]SLMProfileConfig `json:"profiles"`
}

// MCPServerConfig declares an MCP server subprocess that an arm can spawn to access external tools.
type MCPServerConfig struct {
	Name    string            `json:"name"`
	Command []string          `json:"command"`           // e.g. ["npx", "-y", "@modelcontextprotocol/server-filesystem", "/workspace"]
	Env     map[string]string `json:"env,omitempty"`     // Extra environment variables injected into the MCP subprocess
	Args    []string          `json:"args,omitempty"`    // Additional CLI arguments appended after Command
	Timeout int               `json:"timeout,omitempty"` // Startup timeout in seconds (default: 10)
}

// ToolBindingConfig declares an in-process built-in tool that an arm can enable or disable.
type ToolBindingConfig struct {
	Name    string         `json:"name"`              // Tool identifier, e.g. "read_file", "shell_exec"
	Enabled *bool          `json:"enabled,omitempty"` // Explicit enable/disable toggle (default: true)
	Config  map[string]any `json:"config,omitempty"`  // Tool-specific configuration parameters
}

// IsEnabled returns whether the tool binding is active (defaults to true if omitted).
func (t ToolBindingConfig) IsEnabled() bool {
	if t.Enabled != nil {
		return *t.Enabled
	}
	return true
}

// ArmWorkloadConfig defines an edge Octo-Arm worker deployment in Kubernetes or local daemon.
type ArmWorkloadConfig struct {
	Enabled        *bool               `json:"enabled,omitempty"`
	Driver         string              `json:"driver,omitempty"`
	InstanceID     string              `json:"instance_id,omitempty"`
	ManifestPath   string              `json:"manifest_path,omitempty"`
	Replicas       int                 `json:"replicas"`
	WorkerImage    string              `json:"worker_image"`
	SLMProfile     string              `json:"slm_profile"` // e.g. "qwen2.5-coder-1.5b", empty for default_slm, or "none"
	CapabilityTags []string            `json:"capability_tags"`
	HardwareTier   string              `json:"hardware_tier"`
	Endpoint       string              `json:"endpoint"`
	MCPServers     []MCPServerConfig   `json:"mcp_servers,omitempty"`  // MCP server subprocesses to spawn
	Tools          []ToolBindingConfig `json:"tools,omitempty"`        // In-process tool bindings
	Env            map[string]string   `json:"env,omitempty"`          // Runtime environment variables injected into this arm
}

// IsDistributed returns true if any substrate, bus, or registry component is non-in-memory.
// Profile names (e.g. 'local', 'cluster', 'k8s') are human-readable labels; system distribution
// is determined by the underlying topology components configured.
func (c *Config) IsDistributed() bool {
	return (c.Ring.RegistryType != "" && c.Ring.RegistryType != "in_memory") ||
		(c.Bus.Type != "" && c.Bus.Type != "in_memory") ||
		(c.Substrate.Type != "" && c.Substrate.Type != "in_memory")
}

// IsEnabled checks whether this arm workload is active at Tier 2.
// If 'enabled' is explicitly specified (*a.Enabled), it takes that value.
// If omitted, the workload is active if replicas > 0 (replicas == 0 considered inactive).
func (a ArmWorkloadConfig) IsEnabled() bool {
	if a.Enabled != nil {
		return *a.Enabled
	}
	return a.Replicas > 0
}

func boolPtr(b bool) *bool {
	return &b
}

// IsArmActive evaluates whether an arm workload is active.
// With the unified single-tier switch architecture:
// arms_manager is the authoritative single switch controlling arm activation:
// - If master switch (arms_manager.enabled) is explicitly false, all arms evaluate to false.
// - If arms_manager lists switches (len(Switches) > 0), an arm is active if and only if
//   it is explicitly listed as true (whitelist semantics). Any unlisted arm defaults to false.
// - If arms_manager is omitted or empty, declared workloads default to active (using arm.IsEnabled() fallback).
// Workloads declared under arms: specify execution parameters without needing redundant enabled switches.
func (c *Config) IsArmActive(armName string) bool {
	// Master Switch override (if explicitly false, all arms disabled)
	if c.ArmsManager.MasterEnabled != nil && !*c.ArmsManager.MasterEnabled {
		return false
	}

	arm, exists := c.Arms[armName]
	if !exists {
		return false
	}

	// Single-tier switch: arms_manager is authoritative when configured
	if len(c.ArmsManager.Switches) > 0 {
		enabled, listed := c.ArmsManager.Switches[armName]
		return listed && enabled
	}

	// Fallback when arms_manager is omitted: default to active if arm is declared
	return arm.IsEnabled()
}

// ResolveSLMForArm returns the SLMProfileConfig assigned to a given arm workload.
// If the arm explicitly specifies an SLM profile, it resolves it from the catalog.
// If the arm specifies "none", it returns nil (pure Level 0 deterministic arm).
// If the arm leaves slm_profile empty, it automatically falls back to default_slm.
func (c *Config) ResolveSLMForArm(armName string) (*SLMProfileConfig, error) {
	arm, exists := c.Arms[armName]
	if !exists {
		// Arm not declared by name; return default SLM if catalog exists
		if c.SLMCatalog.DefaultSLM != "" {
			if prof, ok := c.SLMCatalog.Profiles[c.SLMCatalog.DefaultSLM]; ok {
				return &prof, nil
			}
		}
		return nil, nil
	}

	if arm.SLMProfile == "none" {
		return nil, nil
	}

	targetProfile := arm.SLMProfile
	if targetProfile == "" {
		targetProfile = c.SLMCatalog.DefaultSLM
	}

	if targetProfile == "" {
		return nil, nil
	}

	prof, ok := c.SLMCatalog.Profiles[targetProfile]
	if !ok {
		return nil, fmt.Errorf("arm %q references unknown SLM profile %q in slm_catalog", armName, targetProfile)
	}

	if prof.Port <= 0 {
		prof.Port = 11434
	}
	return &prof, nil
}

type BrainConfig struct {
	MaxParallelTasks          int           `json:"max_parallel_tasks"`
	EscalationTimeoutMs       time.Duration `json:"escalation_timeout_ms"`
	FrontierProvider          string        `json:"frontier_provider"`
	FrontierBaseURL           string        `json:"frontier_base_url"`
	FrontierModel             string        `json:"frontier_model"`
	FrontierAPIKeyEnv         string        `json:"frontier_api_key_env"`
	FrontierTemperature       float64       `json:"frontier_temperature"`
	DefaultFallbackCapability string        `json:"default_fallback_capability,omitempty"`
}

type RingConfig struct {
	RegistryType    string        `json:"registry_type"` // "in_memory" or "etcd"
	HeartbeatTTL    time.Duration `json:"heartbeat_ttl"`
	SweepInterval   time.Duration `json:"sweep_interval"`
	Endpoints       []string      `json:"endpoints"`
	LeaseTTLSeconds int           `json:"lease_ttl_seconds"`
}

type SubstrateConfig struct {
	Type       string        `json:"type"` // "in_memory" or "redis"
	DefaultTTL time.Duration `json:"default_ttl"`
	Endpoint   string        `json:"endpoint"`
	KeyPrefix  string        `json:"key_prefix"`
}

type BusConfig struct {
	Type            string `json:"type"` // "in_memory" or "nats_jetstream"
	BufferSize      int    `json:"buffer_size"`
	URL             string `json:"url"`
	QueueGroup      string `json:"queue_group"`
	VerticalSubject string `json:"vertical_subject"`
	LateralSubject  string `json:"lateral_subject"`
}

type SandboxConfig struct {
	Provider        string        `json:"provider"` // "abloex"
	MemoryLimitMB   int           `json:"memory_limit_mb"`
	Timeout         time.Duration `json:"timeout"`
	NetworkIsolated bool          `json:"network_isolated"`
}

// DefaultLocalConfig returns standalone developer defaults.
func DefaultLocalConfig() *Config {
	return &Config{
		Profile: "local",
		Brain: BrainConfig{
			MaxParallelTasks:    4,
			EscalationTimeoutMs: 10 * time.Second,
		},
		Ring: RingConfig{
			RegistryType:  "in_memory",
			HeartbeatTTL:  5 * time.Second,
			SweepInterval: 2 * time.Second,
		},
		Substrate: SubstrateConfig{
			Type:       "in_memory",
			DefaultTTL: 1 * time.Hour,
			KeyPrefix:  "octpex:sub",
		},
		Bus: BusConfig{
			Type:            "in_memory",
			BufferSize:      512,
			VerticalSubject: "octpex.vertical.dispatch",
			LateralSubject:  "octpex.lateral.handoff",
		},
		Sandbox: SandboxConfig{
			Provider:        "abloex",
			MemoryLimitMB:   256,
			Timeout:         5 * time.Second,
			NetworkIsolated: true,
		},
		ArmsManager: ArmsManagerConfig{
			Switches: make(map[string]bool),
		},
		ArmDiscovery: ArmDiscoveryConfig{
			Paths:          []string{"arms"},
			ScanIntervalMs: 10000,
		},
	}
}

// DefaultClusterConfig returns enterprise distributed cluster defaults.
func DefaultClusterConfig() *Config {
	return &Config{
		Profile: "cluster",
		Brain: BrainConfig{
			MaxParallelTasks:    32,
			EscalationTimeoutMs: 30 * time.Second,
		},
		Ring: RingConfig{
			RegistryType:    "etcd",
			Endpoints:       []string{"http://etcd-cluster:2379"},
			LeaseTTLSeconds: 5,
			SweepInterval:   2 * time.Second,
		},
		Substrate: SubstrateConfig{
			Type:       "redis",
			Endpoint:   "redis-cluster:6379",
			KeyPrefix:  "octpex:sub",
			DefaultTTL: 24 * time.Hour,
		},
		Bus: BusConfig{
			Type:            "nats_jetstream",
			BufferSize:      4096,
			URL:             "nats://nats-cluster:4222",
			QueueGroup:      "arm-workers",
			VerticalSubject: "octpex.vertical.dispatch",
			LateralSubject:  "octpex.lateral.handoff",
		},
		Sandbox: SandboxConfig{
			Provider:        "abloex",
			MemoryLimitMB:   512,
			Timeout:         10 * time.Second,
			NetworkIsolated: true,
		},
		ArmsManager: ArmsManagerConfig{
			Switches: make(map[string]bool),
		},
		ArmDiscovery: ArmDiscoveryConfig{
			Paths:          []string{"arms"},
			ScanIntervalMs: 10000,
		},
	}
}

// LoadConfig accepts the shipped nested YAML and the original flat configuration.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	var header struct{ Profile string }
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, err
	}
	cfg := DefaultLocalConfig()
	if header.Profile == "cluster" {
		cfg = DefaultClusterConfig()
	}
	if header.Profile != "" {
		cfg.Profile = header.Profile
	}
	var file struct {
		Profile          string
		MaxParallelTasks *int   `json:"max_parallel_tasks"`
		MemoryLimit      *int   `json:"memory_limit_mb"`
		Timeout          *int64 `json:"timeout_ms"`
		Brain            struct {
			BrainConfig
			Orchestrator struct {
				MaxParallelTasks  *int   `json:"max_parallel_tasks"`
				EscalationTimeout *int64 `json:"escalation_timeout_ms"`
			}
			Frontier struct {
				Provider, Model string
				BaseURL         string `json:"base_url"`
				APIKeyEnv       string `json:"api_key_env"`
				Temperature     *float64
			}
		}
		Ring struct {
			RingConfig
			Heartbeat *int64 `json:"heartbeat_ttl_ms"`
			Sweep     *int64 `json:"sweep_interval_ms"`
		}
		Substrate struct {
			SubstrateConfig
			TTL *int64 `json:"default_ttl_ms"`
		}
		Bus     BusConfig
		Sandbox struct {
			SandboxConfig
			Milliseconds *int64 `json:"timeout_ms"`
		}
		LLMProviders map[string]LLMProviderConfig `json:"llm_providers"`
		SLMCatalog   *SLMCatalogConfig            `json:"slm_catalog"`
		ArmsManager  *ArmsManagerConfig           `json:"arms_manager"`
		ArmDiscovery *ArmDiscoveryConfig          `json:"arm_discovery"`
		Arms         map[string]ArmWorkloadConfig `json:"arms"`
	}
	file.Brain.BrainConfig = cfg.Brain
	file.Brain.EscalationTimeoutMs /= time.Millisecond
	file.Ring.RingConfig = cfg.Ring
	file.Substrate.SubstrateConfig = cfg.Substrate
	file.Bus = cfg.Bus
	file.Sandbox.SandboxConfig = cfg.Sandbox
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	cfg.Brain = file.Brain.BrainConfig
	cfg.Brain.EscalationTimeoutMs *= time.Millisecond
	if file.MaxParallelTasks != nil {
		cfg.Brain.MaxParallelTasks = *file.MaxParallelTasks
	}
	orch := file.Brain.Orchestrator
	if orch.MaxParallelTasks != nil {
		cfg.Brain.MaxParallelTasks = *orch.MaxParallelTasks
	}
	if orch.EscalationTimeout != nil {
		cfg.Brain.EscalationTimeoutMs = time.Duration(*orch.EscalationTimeout) * time.Millisecond
	}
	frontier := file.Brain.Frontier
	if frontier.Provider != "" {
		cfg.Brain.FrontierProvider = frontier.Provider
	}
	if frontier.Model != "" {
		cfg.Brain.FrontierModel = frontier.Model
	}
	if frontier.BaseURL != "" {
		cfg.Brain.FrontierBaseURL = frontier.BaseURL
	}
	if frontier.APIKeyEnv != "" {
		cfg.Brain.FrontierAPIKeyEnv = frontier.APIKeyEnv
	}
	if frontier.Temperature != nil {
		cfg.Brain.FrontierTemperature = *frontier.Temperature
	}
	cfg.Ring, cfg.Substrate, cfg.Bus, cfg.Sandbox = file.Ring.RingConfig, file.Substrate.SubstrateConfig, file.Bus, file.Sandbox.SandboxConfig
	if file.Ring.Heartbeat != nil {
		cfg.Ring.HeartbeatTTL = time.Duration(*file.Ring.Heartbeat) * time.Millisecond
	}
	if file.Ring.Sweep != nil {
		cfg.Ring.SweepInterval = time.Duration(*file.Ring.Sweep) * time.Millisecond
	}
	if file.Substrate.TTL != nil {
		cfg.Substrate.DefaultTTL = time.Duration(*file.Substrate.TTL) * time.Millisecond
	}
	if file.MemoryLimit != nil {
		cfg.Sandbox.MemoryLimitMB = *file.MemoryLimit
	}
	if file.Timeout != nil {
		cfg.Sandbox.Timeout = time.Duration(*file.Timeout) * time.Millisecond
	}
	if file.Sandbox.Milliseconds != nil {
		cfg.Sandbox.Timeout = time.Duration(*file.Sandbox.Milliseconds) * time.Millisecond
	}
	if file.LLMProviders != nil {
		cfg.LLMProviders = file.LLMProviders
	}
	if file.SLMCatalog != nil {
		cfg.SLMCatalog = *file.SLMCatalog
	}
	if file.ArmsManager != nil {
		cfg.ArmsManager = *file.ArmsManager
	}
	if file.ArmDiscovery != nil {
		cfg.ArmDiscovery = *file.ArmDiscovery
	}
	if file.Arms != nil {
		cfg.Arms = file.Arms
	}
	if cfg.Bus.BufferSize <= 0 || cfg.Sandbox.MemoryLimitMB <= 0 || cfg.Sandbox.Timeout <= 0 || cfg.Substrate.DefaultTTL <= 0 || cfg.Brain.EscalationTimeoutMs <= 0 {
		return nil, fmt.Errorf("invalid buffer size, quota or timeout in %s", path)
	}
	if cfg.Profile == "local" && cfg.Ring.HeartbeatTTL < time.Second {
		return nil, fmt.Errorf("heartbeat TTL must be at least one second")
	}
	return cfg, nil
}
