# Octpex 示例总览（Examples Index）

[English](README.md)

本目录包含 Octpex 的两类核心示范：
1. **零代码声明式业务腕足**：完全通过 `arm.yaml` + `AGENT.md` + `SKILL.md` + `tools`/`mcp_servers` 声明，由通用腕足引擎（`pkg/system_arms/generic`）自动实例化，或由 `arm_discovery.paths` 定期扫描注入。
2. **代码扩展 / 外部服务 / 内核机制示例**：演示 Go 扩展点（`ExtraTools`/`Verifier`）、0-Token 纯确定性算法、第三方 Python 框架（ADK / Microsoft Agent Framework / LangGraph）、外部 HTTP 微服务自注册及内核自进化沙箱。

---

## 1. 零代码业务腕足示例（无 `.go` / `.py` 执行代码）

| 示例 | 简介 | 前提假设 | 目录内容 | 设计目的 | 运行入口 |
|---|---|---|---|---|---|
| [generic_arm_demo](generic_arm_demo/README_CN.md) | 单腕足代码审查示例 | 可选本地 Ollama（`qwen3.5:4b`）；无模型时走确定性兜底 | `AGENT.md`、`arm.yaml`、`skills/code_review/SKILL.md` | 展示最简 `AGENT.md` + `SKILL.md` + 内置安全工具（`read_file`、`list_dir`）注入 | 加入 `arm_discovery.paths` 或 `configs/local.yaml` |
| [blog_publish_mesh](blog_publish_mesh/README_CN.md) | 5 腕足协同博客生产流水线（调研/大纲/起草/质检/发布） | 本地 Ollama 或配置 SLM；`./output/blog` 可写 | `blog_mesh.yaml`、`arms/{researcher,planner,writer,critic,publisher}/`、`k8s-job.yaml` | 展示多腕足权限隔离、质检门禁与纯配置拓扑编排 | `go run ./cmd/octpex run -config examples/blog_publish_mesh/blog_mesh.yaml` |
| [aiops_triage_mesh](aiops_triage_mesh/README_CN.md) | 3 腕足 AIOps 告警分诊、补丁生成与安全校验拓扑 | 本地 Ollama 或确定性兜底 | `triage_mesh.yaml`、`arms/{triage,patcher,verifier}/` | 展示运维分诊 -> 补丁 -> 校验全流程零代码配置化 | `go run ./cmd/octpex run -config examples/aiops_triage_mesh/triage_mesh.yaml` |
| [local_quickstart](local_quickstart/README_CN.md) | 极简 2 腕足单机快速入门（日志提炼 + 补丁合成） | 零外部集群依赖（纯内存 Bus / Ring / Substrate） | `quickstart_mesh.yaml`、`arms/{telemetry_filter,patch_synthesizer}/` | 帮助开发者最快体验零代码多腕足单机拉起 | `go run ./cmd/octpex run -config examples/local_quickstart/quickstart_mesh.yaml` |

---

## 2. 代码扩展、外部服务与内核机制示例

| 示例 | 简介 | 前提假设 | 目录内容 | 设计目的 | 运行入口 |
|---|---|---|---|---|---|
| [custom_generic_extension](custom_generic_extension/main.go) | 基于 `NewGenericArm` 注入自定义 Go 工具与 Gate 2 校验器 | Go 1.24+ | `arm.yaml`、`skills/sla_audit/SKILL.md`、`main.go` | 展示 YAML 无法表达精确计算或复杂校验时，如何最小化扩展通用腕足 | `go run ./examples/custom_generic_extension` |
| [weather_mcp_arm](weather_mcp_arm/README_CN.md) | 独立 Python HTTP/REST 微服务腕足（带自治自注册） | Python 3.10+；需先启动 Octpex 中央大脑（`:8080`） | `arm.yaml`、`skills/`、`server.py`、`weather_tool.py`、`geo_skill.py` | 展示外部微服务如何通过 `/api/v1/register` 与 `/api/v1/heartbeat` 接入 | `python examples/weather_mcp_arm/server.py 8081` |
| [aiops_log_drain](aiops_log_drain/README_CN.md) | 0-Token 纯确定性日志去重与分级升级演示 | Python 3.10+ | `main.py`、`k8s-deployment.yaml` | 展示不经过大模型、微秒级确定性滤波与 FinOps 降本 | `python examples/aiops_log_drain/main.py` |
| [python_heterogeneous_mesh](python_heterogeneous_mesh/README_CN.md) | Google ADK + Microsoft Agent Framework + LangGraph 异构协同 | Python 3.10+（依赖 `bridge/python`） | `main.py` | 展示将第三方 Python 智能体框架封装为 Octpex 腕足并互操作 | `python examples/python_heterogeneous_mesh/main.py` |
| [self_evolving_parser](self_evolving_parser/README_CN.md) | 内核级“大脑教腕足”动态脚本合成与沙箱执行 | Go 1.24+；Docker 环境（用于 `DockerSandbox`） | `main.go` | 展示运行期脚本合成、AbloEx 安全扫描与 `DynamicMCPBox` 注册闭环 | `go run ./examples/self_evolving_parser/main.go` |
| [polyglot_arms](polyglot_arms/README_CN.md) | TypeScript/Node.js、Java 与 Rust 天气查询 HTTP 腕足 | Node 18+ / JDK 11+ / Rust 工具链（均零第三方依赖） | `nodejs_ts_arm/`、`java_jvm_arm/`、`rust_edge_arm/` | 用统一的 `get_current_temperature` 示例横向对比多语言协议接入 | 详见 [polyglot_arms/README_CN.md](polyglot_arms/README_CN.md) |
