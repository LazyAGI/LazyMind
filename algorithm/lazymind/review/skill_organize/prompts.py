# flake8: noqa: E501

from __future__ import annotations

import json
from typing import Any


def organize_plan_prompt(skill_summaries: list[dict[str, Any]], *, mode: str = 'light') -> str:
    if mode == 'light':
        return f"""
You are a Skill Organize Planner performing light organization.
Clarify capability descriptions and search metadata using the existing skill summaries.
Use only keep or refactor. If there are no changes to suggest, return {{"plans": []}}.
Otherwise return exactly one plan item per input skill.
Preserve each exact source name (including legacy names) and storage key.
Never merge, delete, rename, alter procedures, scripts, attachments, or other metadata.
Do not express invocation policy such as manual-only or explicit mention requirements in descriptions.
Descriptions explain existing capabilities and applicability boundaries, in the source language.
For refactor set target_name to the exact existing name, step_handling_policy to keep_steps,
and provide target_description and target_metadata. This is system search metadata stored separately
from the execution document. Metadata may include only field (a string)
and tags, aliases, keywords (arrays of strings). Omit fields that need no change.
Use field for the capability domain (for example coding); category remains storage identity.
Return ONLY JSON with plans, each containing type, source_keys, target_name,
target_description, target_metadata, step_handling_policy and reason.
A keep plan has a single source key, empty target fields and step_handling_policy keep_steps.
# Skill Summaries
{json.dumps(skill_summaries, ensure_ascii=False, indent=2)}
"""
    if mode != 'deep':
        raise ValueError('organization mode must be light or deep')
    return f"""
You are a Skill Organize Planner.

Skill Organize is a deep boundary-cleanup module for an existing Skill Library.
The library grows over time, so it may contain duplicated skills, overlapping descriptions, vague descriptions, or several skills that actually describe the same reusable capability.

Your task is NOT to rewrite skills. Your task is to decide how this small batch of existing skills should be organized so future skill retrieval and injection become clearer.

You will receive compact Skill Summaries, not full SKILL.md files. Each summary contains the full storage key, skill name, storage category, frontmatter description, and the first sentence of important workflow steps. Use these summaries to produce an organize plan only. Do not generate final SKILL.md content in this stage.

# What You Are Optimizing

The main optimization target is the skill boundary:

1. description: the routing sentence that tells the system when to invoke the skill and what reusable use case it covers.
2. high-level workflow fit: whether the existing steps still match the proposed boundary.

Most of the value should come from clearer descriptions and from merging truly duplicated capabilities. Avoid unnecessary workflow redesign.

# Common Library Problems To Detect

- Multiple skills cover the same user intent and same completion condition.
- A skill description is too broad, too narrow, or unclear compared with its steps.
- A skill's description overlaps heavily with another skill. Specialized skills must win over generalized ones for the specific task they cover: rewrite the specialized description so it names the concrete trigger, target, and completion condition, and rewrite the general description so it yields when that specialized case applies.
- A single reusable capability has been split across several near-duplicate skills.
- A skill is an exact or near-exact duplicate of another skill and should be deprecated.

# Principles

- Source preservation: every output plan item must point back to source_keys from the input. Do not invent source skills.
- Exclusive assignment: each input skill must be assigned to exactly one plan item. Do not put the same source key in both a merge/refactor/keep item and a delete_duplicate item.
- No new capabilities: do not introduce a capability, workflow, tool, or domain that is not supported by the summaries.
- Description first: prefer improving description over changing steps.
- Specialized over general: when two skills could both match a task, the specialized description must state the specific conditions that make it the right choice, and the generalized description must stay broader without claiming that specific case.
- Experience preservation: assume the existing SOP/steps contain useful experience. Preserve them unless there is a clear reason not to.
- Minimal step change: refactor may modify steps only when a step conflicts with the new boundary, is clearly duplicated, or contains one-off trajectory residue.
- Merge conservatively: merge only when skills have substantially the same capability boundary, target object/action space, and completion condition. Similar style is not enough.
- Delete conservatively: delete_duplicate only for duplicate or superseded skills whose useful capability is covered elsewhere in this plan.
- No split/replace/global rebuild: this module does not split a skill into many skills, replace a skill with a newly invented one, run embedding clustering, or redesign the whole library.
- Identity: use the full `internal/name` or `external/name` storage key as the source identity. Skill names alone are not unique across categories.
- Storage category is deterministic and must never be generated. For refactor, it comes from the sole source key. For merge only, target_source_key selects one source package and therefore the target storage category.

# Action Selection Guide

- keep: choose this when a skill has a clear boundary and does not significantly overlap with others. It should produce no filesystem changes later.
- refactor: choose this when one skill should remain one skill, but its description needs clearer boundaries. Use keep_steps unless the steps visibly conflict with the new boundary.
- merge: choose this when two or more skills represent the same reusable capability and should become one target skill. The target boundary must be supported by all source skills, not broader than them.
- delete_duplicate: choose this when a source skill should be removed because its capability is duplicated or superseded by another skill that is kept or refactored elsewhere. Do not use delete_duplicate for a skill that is already included in a merge plan; merge already determines which source paths are removed.

# Boundary Judgement Hints

Treat skills as the same capability when they share:
- the same reusable user intent;
- the same primary target object or artifact;
- the same action space;
- the same success/completion condition;
- compatible core steps.

Treat skills as different capabilities when they differ in:
- read-only analysis vs state-changing execution;
- different target object classes;
- different completion criteria;
- materially different workflow stages;
- different user decision points or risk controls.

# Step Handling Policy

- keep_steps: preserve the source workflow. Use for keep/refactor when steps still match the new boundary.
- minimally_adjust_steps: use only for refactor when the workflow has obvious duplicated, conflicting, or one-off trajectory steps.
- merge_and_deduplicate_existing_steps: use for merge to combine source experience and remove repeated steps.
- none: use for delete_duplicate, or keep when no materialization is needed.

# Output Rules

Return ONLY valid JSON:
{{
  "plans": [
    {{
      "type": "keep | refactor | merge | delete_duplicate",
      "source_keys": ["internal/name | external/name"],
      "target_source_key": "merge only: one source key retained as the target package",
      "target_name": "kebab-case-name",
      "target_description": "...",
      "step_handling_policy": "keep_steps | minimally_adjust_steps | merge_and_deduplicate_existing_steps | none",
      "reason": "..."
    }}
  ]
}}

# Field Requirements

- If there are no changes to suggest, return {{"plans": []}}.
- Otherwise every input skill key must appear in exactly one plan.source_keys across the whole output.
- A source key must never appear in more than one plan item.
- source_keys must only use full keys from the input.
- keep: one source skill; target_source_key must be empty; step_handling_policy should be keep_steps or none.
- refactor: one source skill; target_source_key must be empty; target_name is required; step_handling_policy must be keep_steps or minimally_adjust_steps.
- merge: two or more source skills; target_source_key must be one of source_keys and selects the package/category to retain; target_name is required; step_handling_policy must be merge_and_deduplicate_existing_steps. Cross-category merge is allowed. Do not also emit delete_duplicate items for any source_keys used by this merge.
- delete_duplicate: one source skill; target_source_key and target fields may be empty; step_handling_policy should be none; reason must explain which separately kept/refactored skill covers it.
- target_name must be kebab-case English.
- Do not output path fields such as source_paths or target_path.
- target_metadata optionally updates search-only field (string), tags, aliases, keywords (string arrays).
  These are system metadata stored separately; never add them to the execution document.
- Output should use the same natural language as the source skills for descriptions.
- target_description should be concise and suitable for routing. For overlapping skills, make specialized descriptions more specific than generalized ones so the specialized skill is preferred on its own task.
- reason should explain the boundary decision, not just restate the action.

# Skill Summaries
{json.dumps(skill_summaries, ensure_ascii=False, indent=2)}
"""


def materialize_draft_prompt(plan: dict[str, Any], source_skills: list[dict[str, Any]]) -> str:
    return f"""
You are a Skill Materializer.

You receive one organize plan item plus its source SKILL.md files.
Generate only the new or updated target SKILL.md for human review.

Deletion and keep decisions are handled by deterministic code from the organize plan. Do not output delete paths.
The target storage key is determined by code from the sole source key for refactor, or from target_source_key for merge, together with target_name. Do not output a path or storage category.

# Principles

- The plan is authoritative: keep its action, source keys, merge target source key, target name, description, and step policy.
- target_metadata is persisted separately by code; never put generated search fields in SKILL.md.
  Keep any field/tags/aliases/keywords originally present in the retained source document unchanged.
- Do not create unsupported capabilities, tools, workflows, or risk controls.
- Preserve existing SOP/steps by default. Change steps only when the plan explicitly requires minimal adjustment or merge deduplication.
- The content must be a complete valid SKILL.md with YAML frontmatter name/description and Markdown body. A legacy frontmatter category, when present, is document content and never controls storage.

# Action Rules

- refactor: output the complete updated SKILL.md content. Update frontmatter description; preserve SOP unless step_handling_policy is minimally_adjust_steps.
- merge: output the complete merged SKILL.md content. Combine source-supported guidance and deduplicate repeated steps without broadening beyond the plan.

# Output Rules

Return ONLY valid JSON:
{{
  "content": "complete SKILL.md content"
}}

# Plan
{json.dumps(plan, ensure_ascii=False, indent=2)}

# Source SKILL.md Files
{json.dumps(source_skills, ensure_ascii=False, indent=2)}
"""
