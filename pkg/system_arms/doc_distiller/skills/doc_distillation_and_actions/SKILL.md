---
name: doc_distillation_and_actions
description: Synthesizes structured executive summaries and extracts actionable checklist items from project documentation.
category: nlp/summarization
parent_category: nlp
version: 1.1.0
---

# Document Distillation & Action Item Extraction Skill

## Purpose
Help users quickly understand **what a document is** and **what main content it covers** across files, directory trees, web URLs, or direct notes (plus optional action items when explicitly present).

## Parameter Contract
- `directory`: Target directory path to recursively analyze (e.g. `./docs`, `./plan`).
- `path`: Specific file path (e.g. `docs/PRD.md`, `README.md`).
- `url`: Web document URL to fetch and distill.
- `text` / `content`: Direct text payload.

## Output Schema
Returns a structured `DocumentAnalysisReport` containing:
- `executive_summary`: Concise takeaways synthesized by edge SLM (or L0 fallback).
- `action_items`: Checklist items tagged with source file, priority, and assignee.

## Instructions
1. **Strict Language Consistency**:
   - Always output 100% in the exact same primary language as the input document.
   - If the source document is written in Chinese, every bullet in `executive_summary` and every `task` in `action_items` MUST be in Chinese (never mix English and Chinese).
   - If the source document is written in English, output 100% in English.
2. **Adaptive, Natural Summarization (`executive_summary`)**:
   - Adapt your summary style naturally to the specific document type and content (e.g., PRD, design spec, meeting notes, guide, changelog, or config) rather than forcing a rigid template.
   - Help the reader quickly grasp what the document is and its most important substance in 3 to 5 concise, high-signal bullets.
3. **Optional Action Items (`action_items`)**:
   - `action_items` is NOT mandatory. Leave `action_items` as `[]` unless the document explicitly states concrete engineering tasks, TODOs, milestones, or blocking next steps.
   - Do NOT convert general PRD feature descriptions or system capabilities into action items.
   - When genuine action items exist, extract at most 2 per chunk and keep each `task` under 20 words (or 35 Chinese characters).
