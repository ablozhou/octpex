# 多语言 Octo-Arms 示例（Node.js/TypeScript、Java、Rust）

[English](README.md)

Octpex 采用**协议优先、语言无关**的设计。任何支持 HTTP/JSON（`POST /api/v1/register`、`POST /api/v1/heartbeat`、`POST /api/v1/dispatch`）的语言，无需等待专属 SDK，都可以直接作为自治 Octo-Arm 接入系统。

以下三个示例均实现统一直观的 **`get_current_temperature`** 天气查询能力（与 `examples/weather_mcp_arm/server.py` 一致），且都自带标准 `arm.yaml`、`AGENT.md` 与 `skills/weather_query/SKILL.md`（启动注册时自动读取并上报 `system_prompt`），方便横向对比各语言接入方式：

| 示例目录 | Arm ID | 语言 | 入口文件 | 启动命令 |
| :--- | :--- | :--- | :--- | :--- |
| [nodejs_ts_arm/](nodejs_ts_arm/README_CN.md) | `arm-ts-weather` | TypeScript / Node.js | `arm.ts` / `arm.mjs` | `node examples/polyglot_arms/nodejs_ts_arm/arm.mjs 8082` |
| [java_jvm_arm/](java_jvm_arm/README_CN.md) | `arm-java-weather` | Java (JDK 11+) | `WeatherArm.java` | `java examples/polyglot_arms/java_jvm_arm/WeatherArm.java 8083` |
| [rust_edge_arm/](rust_edge_arm/README_CN.md) | `arm-rust-weather` | Rust | `src/main.rs` | `cargo run --manifest-path examples/polyglot_arms/rust_edge_arm/Cargo.toml -- 8084` |

## 快速验证

1. 启动 Octo-Brain：
   ```bash
   make run
   ```
2. 启动任意一个多语言腕足（端口分别为 `8082`、`8083`、`8084`）。如果大脑启用了准入密钥 `arm_admission_key`，请先设置环境变量 `OCTPEX_ARM_KEY=<key>`。
3. 通过大脑（`http://localhost:8080/api/v1/dispatch`）或 Web 控制台派发天气查询：
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Beijing","unit":"dual"}}'
   ```
