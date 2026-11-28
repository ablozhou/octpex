---
name: sla_audit
description: Computes deterministic SLA headroom via calc_sla_headroom and produces a verified JSON audit report.
category: ops/reliability
parent_category: ops
version: 1.0.0
---

# SLA Error Budget Audit Skill

## Purpose
Evaluate service P99 latency against target SLA thresholds. Always use the `calc_sla_headroom` custom Go tool for exact arithmetic rather than guessing.

## Output Schema
Return strict JSON containing `status` (`"PASS"` or `"BREACH"`) and `headroom_ms` (number):
```json
{
  "status": "PASS",
  "headroom_ms": 50
}
```
