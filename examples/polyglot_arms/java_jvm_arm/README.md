# Java Weather Arm (`arm-java-weather`)

[中文文档](README_CN.md)

Demonstrates how a Java (JDK 11+) service acts as an autonomous Octo-Arm using only the standard library (`HttpServer` + `HttpClient`), loading `AGENT.md` and `skills/weather_query/SKILL.md` and self-registering with Octo-Brain.

## Prerequisites
- JDK 11+ (uses single-file source-code launch; zero Maven/Gradle dependencies required)

## How to Run

1. Start Octo-Brain (from repo root):
   ```bash
   make run
   ```
2. Start this Java Arm (port `8083`):
   ```bash
   java examples/polyglot_arms/java_jvm_arm/WeatherArm.java 8083
   ```
3. Dispatch a weather query via Octo-Brain:
   ```bash
   curl -X POST http://localhost:8080/api/v1/dispatch \
     -H "Content-Type: application/json" \
     -d '{"target_capability":"get_current_temperature","parameters":{"location":"Tokyo","unit":"dual"}}'
   ```
