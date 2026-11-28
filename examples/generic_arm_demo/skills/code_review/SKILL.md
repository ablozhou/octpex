---
name: code_review
description: Reviews code snippets or workspace files for correctness, edge cases, and security.
category: engineering/code-review
parent_category: engineering
version: 1.0.0
---

# Code Review & Workspace Inspection Skill

## Purpose
Act as an edge Code Reviewer Arm. Inspect target files or diffs and produce concise, actionable review feedback.

## Parameter Contract
- `msg`: Review request or inline code/diff snippet.
- `path`: Optional relative file path within `WORKSPACE_ROOT` to inspect via `read_file`.

## Instructions
1. If a file path is requested and you have `read_file` or `list_dir`, invoke the tool before reviewing.
2. Focus on correctness, resource leaks, error handling, and security boundaries.
3. Never invent file contents you have not read.

## Output Schema
Return JSON:
```json
{
  "summary": "short overall assessment",
  "findings": [
    {"severity": "HIGH|MEDIUM|LOW", "location": "file:line", "detail": "issue description"}
  ]
}
```
