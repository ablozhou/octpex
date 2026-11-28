---
name: blog_critique
description: Scores article drafts and returns actionable revision feedback.
category: content/review
parent_category: content
version: 1.0.0
---

# Blog Quality Critic Skill

## Purpose
Verify technical depth, structure, and mandatory domain concepts in a draft article.

## Output Schema
Return strict JSON:
```json
{
  "approved": true,
  "score": 95,
  "feedback": "string"
}
```
