# Polyglot Octo-Arms (Node.js/TypeScript, Java, Rust)

[中文文档](README_CN.md)

Octpex is **protocol-first and language-agnostic**. Any language that speaks HTTP/JSON (`POST /api/v1/register`, `POST /api/v1/heartbeat`, `POST /api/v1/dispatch`) can run as an autonomous Octo-Arm without waiting for a dedicated SDK.

All three examples implement the exact same intuitive **`get_current_temperature`** capability (matching `examples/weather_mcp_arm/server.py`) so you can compare how each language integrates side-by-side:

| Example | Arm ID | Language | Entrypoint | Run Command |
| :--- | :--- | :--- | :--- | :--- |
| [nodejs_ts_arm/](nodejs_ts_arm/) | `arm-ts-weather` | TypeScript / Node.js | `arm.ts` / `arm.mjs` | `node examples/polyglot_arms/nodejs_ts_arm/arm.mjs 8082` |
| [java_jvm_arm/](java_jvm_arm/) | `arm-java-weather` | Java (JDK 11+) | `WeatherArm.java` | `java examples/polyglot_arms/java_jvm_arm/WeatherArm.java 8083` |
| [rust_edge_arm/](rust_edge_arm/) | `arm-rust-weather` | Rust | `src/main.rs` | `cargo run --manifest-path examples/polyglot_arms/rust_edge_arm/Cargo.toml -- 8084` |

## Quick Verification

1. Start Octo-Brain:
   ```bash
   make run
   ```
2. Start any polyglot arm above (`8082`, `8083`, or `8084`). If `arm_admission_key` is enabled on the Brain, pass `OCTPEX_ARM_KEY=<key>`.
3. Dispatch a weather query via Octo-Brain (`http://localhost:8080/api/v1/dispatch`) or the Web UI:
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Beijing","unit":"dual"}}'
   ```
