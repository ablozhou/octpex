---
name: weather_query_rust
description: Queries current temperature and weather conditions for a city in Celsius, Fahrenheit, or Dual mode.
category: utility/weather
parent_category: utility
version: 1.0.0
---

# Weather Query Skill

## Purpose
Provide fast, consistent city weather lookups over the Octpex `get_current_temperature` capability.

## Parameters
- `location`: Target city name (e.g. `Beijing`, `Tokyo`, `Paris`, `Sydney`).
- `unit`: Temperature unit (`c`, `f`, or `dual`).
