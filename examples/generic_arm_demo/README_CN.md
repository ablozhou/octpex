# 通用腕足示例（零代码声明式腕足）

[English](README.md)

本目录演示一个**完全零 Go/Python 代码**的通用腕足（`AGENT.md` + `arm.yaml` + `skills/code_review/SKILL.md`）。

## 注入方式

将本目录复制到 `arms/arm-code-reviewer/`，或在 `configs/local.yaml` 的 `arm_discovery.paths` 中配置扫描路径，或在 `arms:` 下直接挂载：

```yaml
arms:
  arm-code-reviewer:
    driver: "generic"
    manifest_path: "examples/generic_arm_demo/arm.yaml"
    replicas: 1
```
