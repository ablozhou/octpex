# Java 天气查询腕足 (`arm-java-weather`)

[English](README.md)

演示如何仅使用 JDK 11+ 标准库（`HttpServer` + `HttpClient`）编写独立 Octo-Arm：启动时加载 `AGENT.md` 与 `skills/weather_query/SKILL.md` 并向 Octo-Brain 注册，处理 `get_current_temperature` 请求。

## 环境要求
- JDK 11+（支持单文件直接运行，无需 Maven / Gradle 或第三方依赖）

## 运行步骤

1. 在仓库根目录启动 Octo-Brain：
   ```bash
   make run
   ```
2. 启动 Java 腕足（监听 `8083` 端口）：
   ```bash
   java examples/polyglot_arms/java_jvm_arm/WeatherArm.java 8083
   ```
3. 通过大脑派发天气查询：
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Tokyo","unit":"dual"}}'
   ```
