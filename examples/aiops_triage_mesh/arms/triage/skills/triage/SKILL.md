---
name: telemetry_triage
description: Classifies production alerts and outputs structured incident JSON.
category: aiops/triage
parent_category: aiops
version: 1.0.0
---

# Telemetry Alert Triage Skill

## Purpose
Analyze incoming service alerts or error logs and extract `incident_id`, `service`, `severity`, and `root_cause_hint` in strict JSON.
