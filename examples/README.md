# Octpex Examples Index

[Chinese Version](README_CN.md)

This directory contains reference examples demonstrating Octpex's two execution tiers:
1. **Zero-Code Declarative Arms** (instantiated automatically via `pkg/system_arms/generic` from `arm.yaml` + `AGENT.md` + `SKILL.md` + `tools`/`mcp_servers`, or auto-discovered via `arm_discovery.paths`).
2. **Code / External / Kernel Examples** (for custom Go extensions, 0-token deterministic logic, third-party Python frameworks, external HTTP microservices, and kernel self-evolution).

---

## 1. Zero-Code Business Arm Examples

| Example | Summary | Assumptions / Prerequisites | Contents | Purpose | Entrypoint |
|---|---|---|---|---|---|
| [generic_arm_demo](generic_arm_demo/README.md) | Single zero-code Code Reviewer arm | Optional Ollama SLM (`qwen3.5:4b`) for live inference; works in deterministic mode without it | `AGENT.md`, `arm.yaml`, `skills/code_review/SKILL.md` | Demonstrate minimal `AGENT.md` + `SKILL.md` + built-in tools (`read_file`, `list_dir`) | Add to `arm_discovery.paths` or `configs/local.yaml` |
| [blog_publish_mesh](blog_publish_mesh/README.md) | 5-arm collaborative blog pipeline (`research-topic`, `plan-outline`, `draft-article`, `review-article`, `publish-article`) | Local Ollama or configured SLM profile; `./output/blog` writable for `write_file` | `blog_mesh.yaml`, `arms/{researcher,planner,writer,critic,publisher}/`, `k8s-job.yaml` | Show multi-arm role isolation and declarative mesh orchestration | `go run ./cmd/octpex run -config examples/blog_publish_mesh/blog_mesh.yaml` |
| [aiops_triage_mesh](aiops_triage_mesh/README.md) | 3-arm AIOps triage, patching, and verification mesh | Local Ollama or deterministic fallback | `triage_mesh.yaml`, `arms/{triage,patcher,verifier}/` | Show incident triage -> patch synthesis -> safety verification via pure config | `go run ./cmd/octpex run -config examples/aiops_triage_mesh/triage_mesh.yaml` |
| [local_quickstart](local_quickstart/README.md) | Minimal 2-arm standalone quickstart (`telemetry_filter`, `patch_synthesizer`) | Zero external cluster dependencies (in-memory bus, ring, substrate) | `quickstart_mesh.yaml`, `arms/{telemetry_filter,patch_synthesizer}/` | Fast single-node onboarding using declarative arms | `go run ./cmd/octpex run -config examples/local_quickstart/quickstart_mesh.yaml` |

---

## 2. Code Extension, External Service & Kernel Examples

| Example | Summary | Assumptions / Prerequisites | Contents | Purpose | Entrypoint |
|---|---|---|---|---|---|
| [custom_generic_extension](custom_generic_extension/main.go) | Extending `NewGenericArm` with Go `ExtraTools` and `VerifierFunc` | Go 1.24+ | `arm.yaml`, `skills/sla_audit/SKILL.md`, `main.go` | Show how to inject custom deterministic Go tools and Gate 2 validation when YAML is not enough | `go run ./examples/custom_generic_extension` |
| [weather_mcp_arm](weather_mcp_arm/README.md) | External Python HTTP/REST arm with autonomous registration | Python 3.10+; running Octpex Brain on `:8080` for live registration | `arm.yaml`, `skills/`, `server.py`, `weather_tool.py`, `geo_skill.py` | Show how external microservices self-register via `/api/v1/register` and `/api/v1/heartbeat` | `python examples/weather_mcp_arm/server.py 8081` |
| [aiops_log_drain](aiops_log_drain/README.md) | 0-token deterministic log deduplication & escalation demo | Python 3.10+ | `main.py`, `k8s-deployment.yaml` | Show high-frequency deterministic filtering without LLM cost | `python examples/aiops_log_drain/main.py` |
| [python_heterogeneous_mesh](python_heterogeneous_mesh/README.md) | Google ADK + Microsoft Agent Framework + LangGraph interoperability | Python 3.10+ (`bridge/python`) | `main.py` | Show wrapping third-party Python agent frameworks as Octpex arms | `python examples/python_heterogeneous_mesh/main.py` |
| [self_evolving_parser](self_evolving_parser/README.md) | Kernel-level Brain-to-Arm dynamic script synthesis | Go 1.24+; Docker daemon (for `DockerSandbox`) | `main.go` | Show runtime script synthesis, AbloEx AST/Docker sandboxing, and `DynamicMCPBox` registration | `go run ./examples/self_evolving_parser/main.go` |
| [polyglot_arms](polyglot_arms/README.md) | TypeScript/Node.js, Java, and Rust weather query HTTP arms | Node 18+, JDK 11+, or Rust toolchain (zero third-party deps) | `nodejs_ts_arm/`, `java_jvm_arm/`, `rust_edge_arm/` | Show protocol-first multi-language arms implementing `get_current_temperature` side-by-side | See [polyglot_arms/README.md](polyglot_arms/README.md) |
