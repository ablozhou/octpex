---
name: blog_research
description: Extracts structured key points and technical facts for a given topic.
category: content/research
parent_category: content
version: 1.0.0
---

# Blog Research Skill

## Purpose
Gather concise, accurate technical facts and architectural pillars for the requested topic.

## Output Schema
Return strict JSON:
```json
{
  "topic": "string",
  "keywords": ["string"],
  "key_points": ["string"]
}
```
