# Rust Weather Arm (`arm-rust-weather`)

[中文文档](README_CN.md)

Demonstrates how a native Rust service acts as an autonomous Octo-Arm using only `std` (`TcpListener`, `TcpStream`, `fs`), loading `AGENT.md` and `skills/weather_query/SKILL.md` and self-registering with Octo-Brain.

## Prerequisites
- Rust toolchain (`cargo` / `rustc`, zero external crates required)

## How to Run

1. Start Octo-Brain (from repo root):
   ```bash
   make run
   ```
2. Start this Rust Arm (port `8084`):
   ```bash
   cargo run --manifest-path examples/polyglot_arms/rust_edge_arm/Cargo.toml -- 8084
   ```
3. Dispatch a weather query via Octo-Brain:
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Paris","unit":"dual"}}'
   ```
