# TypeScript / Node.js 天气查询腕足 (`arm-ts-weather`)

[English](README.md)

演示如何用 TypeScript / Node.js 编写独立 Octo-Arm：启动时自动加载 `arm.yaml`、`AGENT.md` 与 `skills/weather_query/SKILL.md` 并向 Octo-Brain 注册，接收并处理 `get_current_temperature` 任务。

## 环境要求
- Node.js 18+（使用内置 `fetch` 与 `node:http`，零第三方运行时依赖）

## 运行步骤

1. 在仓库根目录启动 Octo-Brain：
   ```bash
   make run
   ```
2. 启动 Node.js 腕足（监听 `8082` 端口）：
   ```bash
   node examples/polyglot_arms/nodejs_ts_arm/arm.mjs 8082
   ```
   *（可选：如需用 TypeScript 编译 `arm.ts`，可执行 `cd examples/polyglot_arms/nodejs_ts_arm && npm install && npm run build`）*
3. 通过大脑派发天气查询：
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Beijing","unit":"dual"}}'
   ```
