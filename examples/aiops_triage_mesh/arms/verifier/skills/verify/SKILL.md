---
name: patch_verify
description: Validates proposed config patches before rollout.
category: aiops/verification
parent_category: aiops
version: 1.0.0
---

# Remediation Safety Verification Skill

## Purpose
Inspect proposed configuration changes for risk, syntax validity, and blast radius. Return `{"approved": true|false, "reason": "..."}`.
