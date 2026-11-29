# Octo-Arm 腕足开发者规范与接入指南

在 Octpex 仿生多智能体协同架构中，边缘腕足（Octo-Arms）是直接承担感知、操作执行以及本地小模型（SLM）反射自愈的核心执行单元。

为了实现多语言生态（Go、Python、TypeScript、Rust）的统一接入与治理，Octpex 制定了标准化的腕足契约规范。系统内置腕足与通用模板位于 `pkg/system_arms/`（如 `pkg/system_arms/doc_distiller` 与 `pkg/system_arms/generic`），用户上传的零代码腕足位于可配置的工作区目录（默认 `arms/`）。本文档基于内置的生产级实战示例（如 `pkg/system_arms/doc_distiller` 与 `examples/weather_mcp_arm`），系统阐述腕足的架构契约、能力声明、以及**完全符合 Anthropic Claude 规范的 Skill 技能定义体系**。

---

## 1. 核心概念与契约分层

一个标准且合规的 Octo-Arm 包含三个核心层次：

```mermaid
graph TD
    ARM["Octo-Arm 实体清单 (arm.yaml)"]
    CAPS["能力标签 Capabilities (总线路由动词)"]
    SKILLS["技能定义 Skills (遵循 Claude 规范的 SKILL.md)"]
    SLM["本地小模型配置 SLM Profile (侧车反射模型)"]
    GATES["门禁防护 Escalation Gates (三道防线)"]

    ARM --> CAPS
    ARM --> SKILLS
    ARM --> SLM
    ARM --> GATES
```

### 1.1 基础元数据（Arm Metadata）
每个腕足在声明清单（`arm.yaml`）中定义其唯一拓扑标识：
- **`id`（全局唯一实例 ID）**：在消息总线和注册表中寻址的唯一身份，建议命名格式为 `arm-<domain>-<role>`，例如 `arm-doc-distiller`、`arm-weather-mcp`；
- **`role_name`（人类可读岗位名称）**：直观展示在 Web 看板（`http://localhost:8080`）与中枢拓扑视图中的角色描述，例如 `Document Intelligence & Action Item Distillation Arm`；
- **`runtime_adapter`（运行时适配器）**：指定该腕足的宿主驱动类型，常用值：
  - `go-native-fsm`：基于 Go 内核原生的超低延迟状态机执行器（< 2ms 响应）；
  - `python-rest`：基于 Python REST/Daemon 通信的微服务适配器；
  - `stdio-mcp` / `sse-mcp`：挂载标准 Model Context Protocol（MCP）服务的通用适配器；
- **`hardware_tier`（硬件分级亲和性）**：标注该腕足执行所需的最低硬件要求（`TIER_0_CPU_EDGE`、`TIER_1_8GB`、`TIER_2_16GB`、`TIER_3_ENTERPRISE_GPU`），调度器据此进行节点亲和性调度；
- **`endpoint`（通信寻址端点）**：进程内端点（如 `local://arm-doc-distiller`）或远程网络服务端点（如 `http://weather-service:8081`）。

### 1.2 能力标签（Capabilities / `capability_tags`）
能力标签是**消息总线上的路由动词契约**：
- 职责：每个 Arm 向 NATS 消息总线订阅对应的主题 `octpex.lateral.<capability>`；中枢大脑（Octo-Brain）亦根据 `TargetCapability` 将信封分发给匹配的 Arm；
- 命名约束：采用小写动宾短语或连字符命名，如 `analyze-document`、`extract-action-items`、`get_current_temperature`、`process-logs`；
- 参数契约：每个 Capability 支持声明 `required_parameters` 与 `optional_parameters`。

---

## 2. 遵循 Anthropic Claude 规范的 Skill 体系

### 2.1 规范背景与 Claude 文档出处
在智能体生态中，技能（Skill）用于给大模型（Frontier LLM）和小模型（SLM）提供高精度的意图触发说明、上下文工程指令与输出结构约束。

Octpex 的技能体系严格遵循 **Anthropic 官方定义的 Claude System Prompts 与 Tool Use / Skills 规范标准**：
- **Anthropic 官方参考文档**：
  - [Anthropic Tool Use / Skills Documentation](https://docs.anthropic.com/en/docs/build-with-claude/tool-use)
  - [Anthropic Prompt Engineering & System Instructions](https://docs.anthropic.com/en/docs/build-with-claude/prompt-engineering)
  - [Claude Code Skills Architecture Specification](https://docs.anthropic.com/en/docs/agents-and-tools/)

### 2.2 目录组织规范
每个 Arm 根目录下建立 `skills/` 目录，按技能 ID 设立独立子目录并编写 `SKILL.md`：
```text
pkg/system_arms/doc_distiller/
├── AGENT.md                                     # 腕足角色总纲与约束
├── arm.yaml                                     # 腕足拓扑与能力清单
├── distiller.go                                 # 执行业务代码
└── skills/
    ├── document-summary/
    │   └── SKILL.md                             # 双模式（单文档摘要 & 目录索引）技能文档
    └── doc_distillation_and_actions/
        └── SKILL.md                             # 遵循 Claude 规范的标准技能描述
```

### 2.3 `SKILL.md` 格式规范（YAML Frontmatter + 标准正文）

`SKILL.md` 必须包含符合标准的 YAML Frontmatter 元数据头以及四段式规范正文：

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
明确阐述该技能的目标、适用边界与触发场景。

## Parameter Contract
详细描述技能接收的动态参数、类型要求以及零拷贝数据基质指针：
- `directory`: Target directory path to recursively analyze (e.g. ./docs, ./plan).
- `path`: Specific file path (e.g. docs/PRD.md, README.md).
- `url`: Web document URL to fetch and distill.
- `uri`: CAS substrate reference pointer (sub://<session_id>/<scope>/<artifact_id>).
- `text` / `content`: Direct text payload.

## Instructions / System Prompt
提供给小模型（SLM）或前沿推理模型的角色设定与Few-Shot范例，明确推理边界与防幻觉指令。

## Output Schema
给出严格的输出约束（JSON Schema），供 Gate 2 门禁执行确定性校验。
```

---

## 3. 完整生产级声明范例 (`arm.yaml`)

以下为内置常驻文档精炼腕足的生产配置（[pkg/system_arms/doc_distiller/arm.yaml](file:///c:/Users/abloz/Documents/code/octpex/pkg/system_arms/doc_distiller/arm.yaml)）：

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

## 4. 腕足实现与接入规范

### 4.1 Go 原生腕足（Go Native FSM）
对于极高性能要求的腕足，直接实现 `New<ArmName>Arm` 构造函数，注册 Handler 并绑定到总线：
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
        // 1. 优先提取 sub:// CAS 指针，实现跨节点零拷贝
        // 2. 本地小模型或确定性提取
        // 3. 产物写回 sub://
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

### 4.2 Python / 外部微服务腕足（Python REST）
利用 `bridge/python` 或原生 REST，启动守护进程后向中枢发起自治自注册：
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
    # 执行业务逻辑
    return {
        "status": "SUCCESS",
        "output": f"Current temperature in {location}: 22 C",
    }

if __name__ == "__main__":
    daemon.run()
```

---

## 5. 生命周期管理（一级集中管控）

在生产或本地部署时，新开发的腕足在配置中统一由一级 `arms_manager` 管控：
1. **在 `configs/local.yaml` 或 `configs/cluster.yaml` 中登记生效开关**：
   ```yaml
   arms_manager:
     - arm-doc-distiller: true
     - arm-weather-mcp: true
     - my-custom-arm: true
   ```
2. **在 `arms:` 中声明工作负载技术规格**（`driver`、`manifest_path`、`replicas`、`slm_profile`），无需冗余配置 `enabled` 开关；
3. 启动 `octpex run`，系统自动加载生效清单并由中枢大脑接入全局路由。

---

## 6. 通用腕足模式（零 Go 代码接入）

Octpex 支持完全由配置驱动的**通用腕足（Generic Arm）**，只需编写 `arm.yaml` + `SKILL.md` 并声明所需的 `mcp_servers`、`tools` 与 `env`，即可直接挂载运行，无需新增任何 Go 驱动代码：

1. **编写 `arm.yaml` 与 `skills/<skill_id>/SKILL.md`**：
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
2. **在 `configs/local.yaml`（或 `cluster.yaml`）中使用 `driver: "generic"` 挂载**：
   ```yaml
   arms:
     arm-code-reviewer:
       driver: "generic"
       manifest_path: "arms/code_reviewer/arm.yaml"
       replicas: 1
       slm_profile: "qwen2.5-coder-1.5b"
   ```
`NewGenericArm`（`pkg/system_arms/generic/generic.go`）会自动读取腕足根目录可选的 `AGENT.md` / `AGENTS.md` / `CLAUDE.md` 角色总纲与 `skills/*/SKILL.md` 技能提示词、合并工作负载级别的 `mcp_servers` / `tools` / `env` 覆盖项，将启用的内置工具（`read_file`、`write_file`、`list_dir`、`env_info`，受 `WORKSPACE_ROOT` 沙箱约束）与 Stdio MCP 服务工具统一注册到 `DynamicMCPBox`，向基底神经环发布 `ToolSchema`，并通过端侧 SLM 执行多轮 ReAct 工具调用循环（在 `slm_profile: "none"` 或离线时自动降级为确定性兜底报告）。

用户自定义的零代码腕足支持两种无侵入注入方式（无需修改 Go 源码）：
- **多路径定期扫描发现（`arm_discovery.paths`）**：在 `arms/<arm-id>/`（或 `arm_discovery.paths` 配置的任意多个路径）下放入 `arm.yaml`、可选 `AGENT.md` 与 `skills/*/SKILL.md`，系统在启动时及每隔 `arm_discovery.scan_interval_ms` 自动扫描并热挂载新上传的腕足；
- **前台 Web UI 热注入（`POST /api/v1/arms/mount`、`POST /api/v1/arms/unmount`）**：在控制台（`http://localhost:8080`）点击 `+ Mount Generic Arm` 即可在线填写并热挂载通用腕足（可选持久化到 `arms/<arm-id>/`；后端强制校验内置工具白名单，默认禁止通过前端注入任意 `mcp_servers` 命令）。

完整可运行的零代码腕足示例请参阅 [examples/generic_arm_demo/](file:///c:/Users/abloz/Documents/code/octpex/examples/generic_arm_demo/main.go)，以及纯配置驱动的 5 腕足协同拓扑 [examples/blog_publish_mesh/blog_mesh.yaml](file:///c:/Users/abloz/Documents/code/octpex/examples/blog_publish_mesh/blog_mesh.yaml)。

### 6.1 基于通用腕足扩展自定义 Go 逻辑（`ExtraTools` 与 `Verifier`）

当纯 YAML 配置无法满足需求（例如私有二进制协议、精确确定性计算、或自定义 Gate 2 校验规则）时，无需从头编写完整腕足，只需基于 `NewGenericArm` 注入扩展点即可：
- `ExtraTools`：向通用腕足的 `DynamicMCPBox` 注入自定义 Go 工具（`tool.ToolSchema` + `tool.ToolHandlerFunc`）；
- `Verifier`：注入自定义 `gates.VerifierFunc`，在 SLM 输出不满足领域规则时触发 Gate 2 自动自愈或上报中枢。

完整示例请参阅 [examples/custom_generic_extension/main.go](file:///c:/Users/abloz/Documents/code/octpex/examples/custom_generic_extension/main.go)。
