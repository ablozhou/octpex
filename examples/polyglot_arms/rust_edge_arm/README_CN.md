# Rust 天气查询腕足 (`arm-rust-weather`)

[English](README.md)

演示如何仅使用 Rust 标准库（`TcpListener`、`TcpStream`、`fs`）编写独立 Octo-Arm：启动时读取 `AGENT.md` 与 `skills/weather_query/SKILL.md` 并向 Octo-Brain 注册，处理 `get_current_temperature` 请求。

## 环境要求
- Rust 工具链（`cargo` / `rustc`，零第三方 crate 依赖）

## 运行步骤

1. 在仓库根目录启动 Octo-Brain：
   ```bash
   make run
   ```
2. 启动 Rust 腕足（监听 `8084` 端口）：
   ```bash
   cargo run --manifest-path examples/polyglot_arms/rust_edge_arm/Cargo.toml -- 8084
   ```
3. 通过大脑派发天气查询：
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Paris","unit":"dual"}}'
   ```
