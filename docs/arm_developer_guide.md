# Octo-Arm Developer Specification & Integration Guide

In the Octpex distributed cognitive multi-agent architecture, edge arms (Octo-Arms) are the primary execution units responsible for sensory perception, action execution, and localized SLM (Small Language Model) reflex loops.

To maintain unified governance across heterogeneous languages (Go, Python, TypeScript, Rust), Octpex enforces standardized arm contracts. System-level arm templates live in `pkg/system_arms/` (such as `pkg/system_arms/doc_distiller` and `pkg/system_arms/generic`), while user-uploaded arms live in configurable workspace paths (`arms/` by default). This guide leverages in-tree production examples (such as `pkg/system_arms/doc_distiller` and `examples/weather_mcp_arm`) to document arm architecture, capability contracts, and **Claude-compliant Skill specifications**.

---

## 1. Core Architecture and Contract Layers

A compliant Octo-Arm comprises four distinct layers:

```mermaid
graph TD
    ARM["Octo-Arm Entity Manifest (arm.yaml)"]
    CAPS["Capability Tags (Bus Routing Verbs)"]
    SKILLS["Skill Definitions (Claude-compliant SKILL.md)"]
    SLM["Local SLM Profile (Sidecar Reflex Engine)"]
    GATES["Escalation Gates (Three-Gate Defenses)"]

    ARM --> CAPS
    ARM --> SKILLS
    ARM --> SLM
    ARM --> GATES
```

### 1.1 Arm Metadata
Every arm declares its topological identity inside its `arm.yaml` manifest:
- **`id` (Globally Unique Instance ID)**: Unique address on the message bus and registry, formatted as `arm-<domain>-<role>` (e.g. `arm-doc-distiller`, `arm-weather-mcp`);
- **`role_name` (Human-Readable Role Name)**: Displayed on the web dashboard (`http://localhost:8080`) and topology tree, e.g. `Document Intelligence & Action Item Distillation Arm`;
- **`runtime_adapter` (Runtime Host Type)**: Specifies the arm's runtime driver:
  - `go-native-fsm`: Ultra-low latency in-process Go FSM (< 2ms response);
  - `python-rest`: Python daemon microservice;
  - `stdio-mcp` / `sse-mcp`: Standard Model Context Protocol (MCP) server adapter;
- **`hardware_tier` (Hardware Affinity)**: Minimum resource requirements (`TIER_0_CPU_EDGE`, `TIER_1_8GB`, `TIER_2_16GB`, `TIER_3_ENTERPRISE_GPU`);
- **`endpoint` (Communication Endpoint)**: In-process URL (e.g. `local://arm-doc-distiller`) or network endpoint (e.g. `http://weather-service:8081`).

### 1.2 Capability Tags (`capability_tags`)
Capability tags represent **routing verbs across the nervous bus**:
- Arms subscribe to NATS JetStream subjects matching `octpex.lateral.<capability>`; Octo-Brain routes incoming envelopes by matching `TargetCapability`;
- Naming convention: lowercase hyphenated or snake_case verb-noun phrases (e.g. `analyze-document`, `extract-action-items`, `get_current_temperature`, `process-logs`);
- Parameter contracts: declared via `required_parameters` and `optional_parameters`.

---

## 2. Claude-Compliant Skill Architecture

### 2.1 Specification Standard & Claude Citation
Skills provide semantic intent triggers, context engineering guidelines, and structured output constraints for both frontier models (Claude, GPT, Gemini) and edge SLMs (Qwen, Phi).

Octpex skills strictly adhere to the **Anthropic Claude Tool Use & Skill Specification Standards**:
- **Anthropic Official Documentation References**:
  - [Anthropic Tool Use / Skills Documentation](https://docs.anthropic.com/en/docs/build-with-claude/tool-use)
  - [Anthropic Prompt Engineering & System Instructions](https://docs.anthropic.com/en/docs/build-with-claude/prompt-engineering)
  - [Claude Code Skills Architecture Guidelines](https://docs.anthropic.com/en/docs/agents-and-tools/)

### 2.2 Directory Layout
Each arm maintains a `skills/` directory housing skill subdirectories and `SKILL.md` documents:
```text
pkg/system_arms/doc_distiller/
├── AGENT.md                                     # Arm persona & constraints
├── arm.yaml                                     # Arm manifest & capability declarations
├── distiller.go                                 # Native execution logic
└── skills/
    ├── document-summary/
    │   └── SKILL.md                             # Dual-mode (Single Document & Directory Index) summary skill
    └── doc_distillation_and_actions/
        └── SKILL.md                             # Legacy action item extraction skill
```

### 2.3 `SKILL.md` Schema (YAML Frontmatter + Structured Body)

Every `SKILL.md` must supply standard YAML Frontmatter followed by a four-section specification:

```markdown
---
name: doc_distillation_and_actions
description: Synthesizes structured executive summaries and extracts actionable checklist items from project documentation.
category: nlp/summarization
parent_category: nlp
version: 1.1.0
---

# Document Distillation & Action Item Extraction Skill

## Purpose
Defines the operational objective, triggering conditions, and scope boundaries.

## Parameter Contract
Enumerates parameters, type expectations, and CAS zero-copy pointers:
- `directory`: Target directory path to recursively analyze (e.g. ./docs, ./plan).
- `path`: Specific file path (e.g. docs/PRD.md, README.md).
- `url`: Web document URL to fetch and distill.
- `uri`: CAS substrate reference pointer (sub://<session_id>/<scope>/<artifact_id>).
- `text` / `content`: Direct text payload.

## Instructions / System Prompt
Context prompt instructions providing persona boundaries, reasoning guidelines, and few-shot examples for SLM and frontier inference.

## Output Schema
Deterministic JSON Schema enforcing structured outputs evaluated by Gate 2 verifiers.
```

---

## 3. Production Arm Manifest Example (`arm.yaml`)

Reference production manifest from [pkg/system_arms/doc_distiller/arm.yaml](file:///c:/Users/abloz/Documents/code/octpex/pkg/system_arms/doc_distiller/arm.yaml):

```yaml
# Octo-Arm Manifest & Local Ganglion Configuration
arm:
  id: "arm-doc-distiller"
  role_name: "Document Intelligence & Action Item Distillation Arm"
  runtime_adapter: "go-native-fsm"
  hardware_tier: "TIER_0_CPU_EDGE"
  endpoint: "local://arm-doc-distiller"

# Capabilities declared by this arm to register with Octo-Brain
capabilities:
  - name: "analyze-document"
    description: "Recursively scans target directory specifications or reads single files/URLs/texts to distill executive takeaways and deliverables."
    required_parameters: []
    optional_parameters:
      - "directory"
      - "path"
      - "url"
      - "uri"
      - "text"
      - "content"
  - name: "extract-action-items"
    description: "Extracts actionable deliverables, checklist tasks, and priority assignments from documentation."
    required_parameters: []
    optional_parameters:
      - "directory"
      - "path"
      - "url"
      - "uri"
      - "text"

# Local Ganglion SLM Configuration (Sidecar container or local daemon)
slm_profile:
  provider: "ollama"
  model: "qwen3.5:4b"
  endpoint: "http://localhost:11434"
  safe_context_limit: 8192
  temperature: 0.1

# Three-Gate Escalation Policy
escalation_gates:
  max_reflex_retries: 2
  min_system1_confidence: 0.70

# Claude-compliant Skills
skills:
  - id: "doc_distillation_and_actions"
    name: "Document Distillation & Action Item Extraction"
    category: "nlp/summarization"
    parent_category: "nlp"
    description: "Synthesizes structured executive summaries and extracts actionable checklist items from project documentation."
    file: "skills/doc_distillation_and_actions/SKILL.md"
```

---

## 4. Implementation Patterns

### 4.1 Go Native FSM Worker
For high-throughput, low-latency routines, implement a `New<ArmName>Arm` constructor:
```go
func NewDocumentDistillerArm(
    ctx context.Context,
    cfg Config,
    sub substrate.DataSubstrateSPI,
    costs *telemetry.FinOpsCollector,
) (*protocol.ArmManifest, bus.MessageHandler, error) {
    manifest, err := LoadArmManifest(cfg.ManifestPath)
    if err != nil {
        return nil, nil, err
    }

    arm := adapter.NewNativeFSMAdapter(sub)
    handler := func(stepCtx context.Context, env *protocol.NervousEnvelope, storage substrate.DataSubstrateSPI) (*protocol.StepResult, error) {
        // 1. Ingest sub:// CAS pointer for zero-copy transfer
        // 2. Perform edge SLM inference or L0 deterministic distillation
        // 3. Write structured report back to sub://
        return &protocol.StepResult{
            Status: "SUCCESS",
            OutputMessage: "Report content",
        }, nil
    }

    for _, capTag := range manifest.CapabilityTags {
        arm.RegisterHandler(capTag, handler)
    }
    return manifest, arm.ExecuteStep, nil
}
```

### 4.2 Python Daemon Worker
Using `bridge/python` or the `OctoArmDaemon` wrapper:
```python
from octpex.sdk import ArmConfig, SubstrateRef, NervousEnvelope
from octpex.sdk.daemon import OctoArmDaemon

daemon = OctoArmDaemon(
    arm_id="arm-weather-mcp",
    role_name="Weather Service",
    capabilities=["get_current_temperature"],
    port=8081,
    hub_url="http://127.0.0.1:8080",
    heartbeat_interval=5.0,
)

@daemon.handle("get_current_temperature")
def get_temperature(envelope: NervousEnvelope):
    location = envelope.parameters.get("location", "Beijing")
    return {
        "status": "SUCCESS",
        "output": f"Current temperature in {location}: 22 C",
    }

if __name__ == "__main__":
    daemon.run()
```

---

## 5. Lifecycle Management (Single-Tier Switch)

In production or local profiles, new arms are activated authoritatively via `arms_manager`:
1. **Enable in `configs/local.yaml` or `configs/cluster.yaml`**:
   ```yaml
   arms_manager:
     - arm-doc-distiller: true
     - arm-weather-mcp: true
     - my-custom-arm: true
   ```
2. **Define execution specs in `arms:`** (`driver`, `manifest_path`, `replicas`, `slm_profile`), with no redundant `enabled` switches;
3. Run `octpex run`, and the daemon mounts active arms and registers capabilities with the central Brain.

---

## 6. Generic Arm Mode (Zero Go Code)

Octpex supports **Generic Arms** driven completely by configuration (`arm.yaml` + `SKILL.md` + `mcp_servers` + `tools` + `env`), eliminating the need to write custom Go driver code for new capabilities:

1. **Create an `arm.yaml` and `skills/<skill_id>/SKILL.md`**:
   ```yaml
   arm:
     id: "arm-code-reviewer"
     role_name: "Code Review Arm"
     runtime_adapter: "slm-ganglion"
   capabilities:
     - name: "review-code"
       description: "Reviews code diffs for bugs and security issues."
   mcp_servers:
     - name: "git"
       command: ["uvx", "mcp-server-git", "--repository", "/workspace"]
   tools:
     - name: "read_file"
       enabled: true
   env:
     WORKSPACE_ROOT: "/workspace"
   skills:
     - id: "code_review"
       file: "skills/code_review/SKILL.md"
   ```
2. **Mount in `configs/local.yaml` (or `cluster.yaml`) using `driver: "generic"`**:
   ```yaml
   arms:
     arm-code-reviewer:
       driver: "generic"
       manifest_path: "arms/code_reviewer/arm.yaml"
       replicas: 1
       slm_profile: "qwen2.5-coder-1.5b"
   ```
`NewGenericArm` (`pkg/system_arms/generic/generic.go`) automatically loads optional root `AGENT.md` / `AGENTS.md` / `CLAUDE.md` persona instructions and `skills/*/SKILL.md` prompts, merges workload `mcp_servers`/`tools`/`env` overrides, registers enabled built-in tools (`read_file`, `write_file`, `list_dir`, `env_info` scoped by `WORKSPACE_ROOT`) and Stdio MCP server tools into `DynamicMCPBox`, publishes the `ToolSchema` to the Basal Nerve Ring, and runs a bounded ReAct tool-calling loop via the configured edge SLM (or deterministic fallback when `slm_profile: "none"`).

User-defined zero-code arms can be injected in two ways without modifying Go source code:
- **Multi-Path Periodic Discovery (`arm_discovery.paths`)**: place `arm.yaml`, optional `AGENT.md`, and `skills/*/SKILL.md` under `arms/<arm-id>/` (or any path listed in `arm_discovery.paths`). `MountConfiguredArms` scans all configured paths on startup and periodically every `arm_discovery.scan_interval_ms` to hot-mount newly uploaded arms.
- **Web UI Hot-Injection (`POST /api/v1/arms/mount`, `DELETE` / `POST /api/v1/arms/unmount`)**: click `+ Mount Generic Arm` in the dashboard (`http://localhost:8080`) to instantiate, register, and optionally persist a generic arm at runtime (enforces tool allowlists and blocks arbitrary `mcp_servers` commands unless `AllowWebMCP` is enabled).

See the runnable zero-Go-code demo in [examples/generic_arm_demo/](file:///c:/Users/abloz/Documents/code/octpex/examples/generic_arm_demo/main.go) and the pure declarative 5-arm topology in [examples/blog_publish_mesh/blog_mesh.yaml](file:///c:/Users/abloz/Documents/code/octpex/examples/blog_publish_mesh/blog_mesh.yaml).

### 6.1 Extending Generic Arm with Custom Go Logic (`ExtraTools` & `Verifier`)

When YAML configuration alone is insufficient (for example, proprietary binary protocols, exact deterministic calculations, or custom Gate 2 validation), extend `NewGenericArm` instead of rewriting an arm from scratch:
- `ExtraTools`: inject custom `tool.ToolSchema` + `tool.ToolHandlerFunc` bindings into `DynamicMCPBox`;
- `Verifier`: inject a custom `gates.VerifierFunc` to trigger Gate 2 SLM self-repair or Brain escalation on validation failure.

See [examples/custom_generic_extension/main.go](file:///c:/Users/abloz/Documents/code/octpex/examples/custom_generic_extension/main.go) for a complete runnable extension example.
