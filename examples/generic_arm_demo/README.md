# Generic Arm Demo (Zero-Code Declarative Arm)

[Chinese Version](README_CN.md)

This directory is a pure declarative Generic Arm (`AGENT.md` + `arm.yaml` + `skills/code_review/SKILL.md`) with **zero Go/Python code**.

## How to Inject

Add `"examples"` or copy this folder into `arms/arm-code-reviewer/` (or configure `arm_discovery.paths` in `configs/local.yaml`):

```yaml
arm_discovery:
  enabled: true
  paths:
    - "arms"
    - "examples/generic_arm_demo"
```

Or mount explicitly in `configs/local.yaml`:
```yaml
arms:
  arm-code-reviewer:
    driver: "generic"
    manifest_path: "examples/generic_arm_demo/arm.yaml"
    replicas: 1
```
