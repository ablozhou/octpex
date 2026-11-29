<p align="center">
  <img src="docs/imgs/logo-text.png" alt="Octpex" width="240">
</p>

<p align="center">
  <strong>仿生分布式认知拓扑与自我进化的端云协同智能体底座</strong><br>
  <em>Biomimetic Distributed Cognitive Topology & Self-Evolving Edge-Cloud Agent Fabric</em>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue.svg" alt="License"></a>
  <a href="README.md"><img src="https://img.shields.io/badge/Language-English-blue.svg" alt="English Readme"></a>
  <a href="docs/PRD_CN.md"><img src="https://img.shields.io/badge/PRD-中文版-brightgreen.svg" alt="PRD CN"></a>
  <a href="docs/ARCHITECTURE_CN.md"><img src="https://img.shields.io/badge/架构规范-中文版-orange.svg" alt="Architecture CN"></a>
  <a href="docs/k8s_multi_agent_guide_cn.md"><img src="https://img.shields.io/badge/Kubernetes-从零到一指引-purple.svg" alt="K8s Guide"></a>
</p>

---

## 目录

1. [项目愿景与仿生拓扑](#项目愿景与仿生拓扑)
2. [与主流多 Agent 框架对比](#与主流多-agent-框架对比)
3. [5 分钟极速上手](#5-分钟极速上手)
4. [核心架构与能力概览](#核心架构与能力概览)
5. [文档索引](#文档索引)
6. [开源许可证](#开源许可证)

---

## 项目愿景与仿生拓扑

**Octpex** 是一个基于 Go 构建的领域无关**分布式认知调度底座与运行时（Distributed Cognitive Fabric & Scheduling Runtime）**，旨在解决生产级多智能体系统的核心痛点：把所有常规任务都交给昂贵的云端前沿大模型，在成本与延迟上都不可持续。

受头足类生物（章鱼）神经结构启发——章鱼三分之二的神经元分布在八条腕足中而非大脑——Octpex 将智能体认知划分为三层：

* **Octo-Brain（中枢大脑）：** 由云端前沿大模型（Gemini、GPT、Claude 等）驱动，专注于全局规划、复杂推理、跨节点仲裁与技能蒸馏。
* **Basal Nerve Ring（腕足根部神经环）：** 分布式控制与协同记忆总线，负责动态能力发现、引用传递式共享数据基质（`sub://`）与节点间横向通信。
* **Octo-Arms（边缘腕足）：** 搭载本地小模型（SLM，0.5B-4B，通过 Ollama/vLLM 运行）与私有数据区的边缘工作节点，通过亚秒级局部反射循环就地消化 70%-85% 的常规任务。

| 核心痛点 | 传统中心化 Agent 架构 | Octpex 仿生破局之道 |
| :--- | :--- | :--- |
| **Token 成本爆炸** | 文档解析、格式转换、重试等常规步骤全调云端大模型。 | **边缘分流：** 腕足本地小模型以近乎零边际成本就地消化高频任务。 |
| **端到端延迟过高** | 多轮公网 API 往返导致单次流程耗时 5-30 秒。 | **局部反射与横向总线：** 亚秒级局部自愈与腕足间直连交接，减少中枢往返。 |
| **小模型盲目自信** | 小模型自评置信度不可靠，容易静默产生幻觉。 | **零信任三道门禁漏斗：** 用客观结构、置信度与语义门禁强制把控升级边界。 |
| **框架孤岛与工具僵化** | 不同 SDK 构建的 Agent 割裂，无法沉淀共享能力。 | **异构网格与动态 MCP：** 纳管 Go、Python 及第三方框架 Agent，大脑经验反哺腕足。 |

---

## 与主流多 Agent 框架对比

Octpex **不是**又一个单机/单进程 Agent 编排 SDK，而是定位为**端云协同的分布式神经系统**——它可以把主流框架编写的 Agent 直接作为 Octo-Arm 接入并统一调度。

| 对比维度 | Octpex | LangGraph | CrewAI | Microsoft Agent Framework (AutoGen) | Google ADK / OpenAI Agents SDK | Temporal |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **核心定位** | 端云协同分布式认知调度底座与运行时（Go + Python SDK） | 有状态图工作流编排 SDK（Python / JS） | 角色分工式多智能体编排 SDK（Python） | 多智能体对话与企业工作流框架（.NET / Python） | 面向各自生态的 Agent 开发与交接 SDK | 基于事件溯源的持久化分布式工作流引擎 |
| **端云分层协同** | 原生 **中央大脑（云端 LLM）+ 边缘腕足（本地 SLM）** 分层架构 | 单层节点调用 LLM（需自行编码路由） | 单层 Agent 调用 LLM | 单层 Agent 调用 LLM | 以云端大模型为核心 | 通用 Worker/Activity 模型（无内置 SLM/LLM 分层） |
| **升级与风控机制** | 内置 **零信任三道门禁升级漏斗**（不信任 SLM 自评） | 需手动编写条件边 | 需手动编排 Manager / 委派逻辑 | 需手动配置终止条件与发言选择 | 需手动编写 Handoff / Guardrails | 重试策略与定时器（无语义/置信度门禁） |
| **跨层自进化** | 支持 **大脑教腕足** 技能蒸馏与动态 MCP 工具合成 | 静态图定义 | 静态团队与任务定义 | 静态 Agent 定义 | 静态工具与 Agent 定义 | 确定性代码工作流（无技能蒸馏） |
| **上下文与数据传递** | 两级存储：腕足私有数据区 + `sub://` CAS 零拷贝指针 | 节点间传递完整 State 字典 | 任务间传递上下文文本 | 群聊消息广播 / 历史记录 | 交接时传递对话历史 | 事件历史载荷（受体积限制） |
| **多框架生态互通** | 原生支持 **LangGraph、CrewAI、MS Agent Framework、Google ADK、Temporal、MCP** | LangChain 生态 | Python / LangChain 工具 | 微软 / Semantic Kernel 生态 | Google / OpenAI 生态 | 多语言 SDK（Go、Python、TS、Java） |
| **部署形态** | 单一纯静态 Go 二进制（单机）、跨物理机/边缘节点分布式部署，或 Kubernetes Helm 集群 | Python/Node 应用服务 | Python 进程 / CrewAI Enterprise | Python / .NET 服务 | Python / Cloud Run / Agent Engine | Temporal Server + 数据库集群 + Workers |

> **互补而非互斥：** 你可以保留现有的 LangGraph、CrewAI、Google ADK 或 Microsoft Agent Framework 智能体，通过 `bridge/python/octpex/adapters/` 将其挂载为 Octo-Arm；也可以将 **Temporal** 接入 `GlobalOrchestratorSPI`，为 Octo-Brain 的长周期关键业务流提供持久化保障。

---

## 5 分钟极速上手

### 1. 编译并启动中央大脑

```bash
make build
make run
```

浏览器打开 **`http://localhost:8080`** 即可进入 Web 控制台（支持自然语言对话、实时拓扑视图、大模型/小模型与腕足增删改查、连通性测试及运行时配置）。`octpex run` 启动时默认挂载常驻的**文档摘要与精炼腕足（`arm-doc-distiller`）**，开箱即可分析单文档或目录索引。

### 2. 派发任务（Web 控制台或 REST API）

```bash
# 单文档模式（分析指定文件）或目录索引模式（传入 "directory": "docs"）
curl -X POST http://localhost:8080/api/v1/dispatch \
  -H "Content-Type: application/json" \
  -d '{
    "target_capability": "analyze-document",
    "parameters": { "path": "docs/PRD_CN.md" }
  }'
```

### 3. 挂载外部腕足（可选）

```bash
python examples/weather_mcp_arm/server.py 8081
```

外部腕足启动后会自动向中央大脑（`http://127.0.0.1:8080/api/v1/register`）发起自治注册并定时发送心跳。更多实战案例（AIOps 故障分诊、博客发布协作、声明式通用腕足、Python 多框架集成）请参阅 [examples/README_CN.md](examples/README_CN.md)。

---

## 核心架构与能力概览

```mermaid
%%{init: {
  "themeVariables": {
    "background": "transparent",
    "mainBkg": "transparent",
    "subGraphBkg": "transparent",
    "clusterBkg": "transparent",
    "edgeLabelBackground": "transparent"
  },
  "themeCSS": ".edgeLabel, .edgeLabel span, .edgeLabel div { background-color: transparent !important; } .edgeLabel rect { fill: transparent !important; opacity: 0 !important; }"
}}%%
flowchart TD
    classDef default fill:none;

    %% 1. OCTO-BRAIN (章鱼大脑 / 中央皮层: 纯单向横排)
    subgraph BRAIN["OCTO-BRAIN (章鱼大脑 / 中央皮层)"]
        direction LR
        B_ORCH["全局编排器 (Global Orchestrator)"] --> B_CORE["前沿大模型 (战略仲裁与复杂决策)"] --> B_FINOPS["FinOps 成本分析与动态 MCP 蒸馏器"]
    end

    %% 2. BASAL NERVE RING (基底神经环: 横向环状底座)
    subgraph RING["BASAL NERVE RING (基底神经环 / 共享底座)"]
        direction LR
        RING_REG["能力与寻址注册表 (NATS KV / etcd)"] --> RING_SUB["共享数据底座 (sub:// + CAS 租约)"] --> RING_BOX["动态 MCP 盒子 (共享工具注册表)"]
    end

    %% 垂直神经总线连接大脑外框与神经环外框
    BRAIN <==>|"垂直神经总线 (gRPC / NATS JetStream)"| RING

    %% 3. OCTO-ARMS (横向展开的腕足网格: 3 支独立实框腕足并列横排)
    subgraph ARMS_LAYER["OCTO-ARMS MESH (横向展开的腕足网格)"]
        direction LR

        %% 左侧腕足 1: 遥测数据蒸馏腕足
        subgraph ARM1["Octo-Arm 1: 遥测数据蒸馏腕足"]
            direction TB
            A1_CORE["适配器与局部小模型 0.5B (日志过滤压缩)"]
            A1_PRIV["神经节私有存储 (原始日志与私有向量库)"]
            A1_TOOL["吸盘 / 工具 SPI (Prometheus & Loki MCP)"]
            A1_CORE --> A1_PRIV --> A1_TOOL
        end

        %% 中间腕足 2: 补丁合成与修复腕足
        subgraph ARM2["Octo-Arm 2: 补丁合成与修复腕足"]
            direction TB
            A2_CORE["适配器与局部小模型 3B (代码重构与单测)"]
            A2_PRIV["神经节私有存储 (配置 AST 与 Few-Shot 样本)"]
            A2_TOOL["吸盘 / 工具 SPI (Git 提交与编译沙箱 MCP)"]
            A2_CORE --> A2_PRIV --> A2_TOOL
        end

        %% 右侧腕足 3: 安全合规审计腕足 (代表分布式腕足群 3..8)
        subgraph ARM3["Octo-Arm 3: 安全合规审计腕足 (腕足 3..8)"]
            direction TB
            A3_CORE["适配器与局部小模型 1.5B (规则安全门禁)"]
            A3_PRIV["神经节私有存储 (CVE 规则库与 RBAC 策略)"]
            A3_TOOL["吸盘 / 工具 SPI (Falco & 云合规 MCP)"]
            A3_CORE --> A3_PRIV --> A3_TOOL
        end
    end

    %% 从神经环下发 3 条专用神经主干连线至腕足网格 (在容器层级分流 3 条通道，保护内部 direction LR 横排不被破坏)
    RING ==>|"神经主干 1"| ARMS_LAYER
    RING ==>|"神经主干 2 (sub:// 底座总线)"| ARMS_LAYER
    RING ==>|"神经主干 3"| ARMS_LAYER

    %% 4. 外部环境与吸盘交互 (底部目标: 纯单向横排)
    subgraph ENV["外部环境 (感知与操作交互目标)"]
        direction LR
        ENV_OBS["可观测性系统 (指标、链路与日志)"] --> ENV_DEV["研发交付环境 (Git 与执行沙箱)"] --> ENV_SEC["运行时安全 (K8s API 与 Falco 审计)"]
    end

    %% 腕足网格直连外部环境外框
    ARMS_LAYER -->|"感知与吸盘执行交互"| ENV

    style BRAIN fill:none;
    style RING fill:none;
    style ARMS_LAYER fill:none,stroke-dasharray: 4 4;
    style ARM1 fill:none,stroke-width:1.5px;
    style ARM2 fill:none,stroke-width:1.5px;
    style ARM3 fill:none,stroke-width:1.5px;
    style ENV fill:none;
```

详细原理、协议定义与工程规范已拆分至专项技术文档：

* **零信任三道门禁升级漏斗：** 通过结构化 Schema 校验（Gate 1）、客观 SLM 置信度/困惑度阈值（Gate 2）和语义偏移仲裁（Gate 3）保障边缘执行可靠性，详见 [系统架构规范（第 3 章）](docs/ARCHITECTURE_CN.md#3-核心子系统与分布式机制)。
* **跨层自进化与动态 MCP：** 升级到大脑解决的疑难任务会自动蒸馏为标准化技能或动态 MCP 工具并下发给腕足复用，详见 [系统架构规范（第 3 章）](docs/ARCHITECTURE_CN.md#3-核心子系统与分布式机制)。
* **核心 SPI 契约与声明式通用腕足：** 提供标准 `Bus`、`Registry`、`DataSubstrate` 与 `InferenceAdapter` 接口，支持零代码通过 `arm.yaml` + `AGENT.md` + `SKILL.md` 声明扩展腕足，详见 [腕足开发指南](docs/arm_developer_guide_cn.md) 与 [开发者指南](docs/developer_guide_cn.md)。
* **安全治理与单机/分布式物理部署：** 支持零依赖单机模式（单个纯静态二进制即可运行）、**跨多台物理机/边缘设备的分布式物理部署**（大脑与多个腕足分别部署在不同主机上，通过 HTTP/gRPC/NATS 自治注册、准入密钥与 mTLS 安全通信），以及 Kubernetes Helm HPA 集群部署，详见 [部署运维指南](docs/deployment_guide_cn.md) 与 [K8s 多 Agent 实战指引](docs/k8s_multi_agent_guide_cn.md)。

---

## 文档索引

* [系统架构规范 (中文版)](docs/ARCHITECTURE_CN.md)（[English](docs/ARCHITECTURE.md)）
* [产品需求文档 PRD (中文版)](docs/PRD_CN.md)（[English](docs/PRD.md)）
* [开发者与生态集成指南 (中文版)](docs/developer_guide_cn.md)（[English](docs/developer_guide.md)）
* [腕足开发指南 (中文版)](docs/arm_developer_guide_cn.md)（[English](docs/arm_developer_guide.md)）
* [部署运维指南 (中文版)](docs/deployment_guide_cn.md)（[English](docs/deployment_guide.md)）
* [Kubernetes 多 Agent 从零到一指引 (中文版)](docs/k8s_multi_agent_guide_cn.md)（[English](docs/k8s_multi_agent_guide.md)）
* [可运行示例目录 (中文版)](examples/README_CN.md)（[English](examples/README.md)）

---

## 开源许可证

本项目基于 [Apache License 2.0](LICENSE) 协议开源。
