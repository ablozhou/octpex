---
name: doc_distillation_and_actions
description: Synthesizes structured executive summaries and extracts actionable checklist items from project documentation.
category: nlp/summarization
parent_category: nlp
version: 1.1.0
---

# Document Distillation & Action Item Extraction Skill

## Purpose
This skill performs semantic summarization and deliverable extraction on files, directory trees, web URLs, or direct meeting notes.

## Parameter Contract
- `directory`: Target directory path to recursively analyze (e.g. `./docs`, `./plan`).
- `path`: Specific file path (e.g. `docs/PRD.md`, `README.md`).
- `url`: Web document URL to fetch and distill.
- `text` / `content`: Direct text payload.

## Output Schema
Returns a structured `DocumentAnalysisReport` containing:
- `executive_summary`: Concise takeaways synthesized by edge SLM (or L0 fallback).
- `action_items`: Checklist items tagged with source file, priority, and assignee.
