# TypeScript / Node.js Weather Arm (`arm-ts-weather`)

[中文文档](README_CN.md)

Demonstrates how a TypeScript/Node.js service acts as an autonomous Octo-Arm, loads `arm.yaml`, `AGENT.md`, and `skills/weather_query/SKILL.md`, self-registers with Octo-Brain, and handles `get_current_temperature` dispatches.

## Prerequisites
- Node.js 18+ (built-in `fetch` and `node:http`; zero runtime npm dependencies required)

## How to Run

1. Start Octo-Brain (from repo root):
   ```bash
   make run
   ```
2. Start this TypeScript/Node.js Arm (port `8082`):
   ```bash
   node examples/polyglot_arms/nodejs_ts_arm/arm.mjs 8082
   ```
   *(Optional: to compile `arm.ts` with TypeScript first: `cd examples/polyglot_arms/nodejs_ts_arm && npm install && npm run build`)*
3. Dispatch a weather query via Octo-Brain:
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Beijing","unit":"dual"}}'
   ```
