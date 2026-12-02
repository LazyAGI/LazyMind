# Technical explainer v2

The reader's `生成技术讲解-v2` action selects `document_context.technical_explainer = harness_v2`. Core persists the structured brief for replay and applies the same knowledge-level default as the reader and Python contract.

The harness calls the configured chat model with one output tool per fresh stage. It saves evidence, a timed outline, individual pages, review issues, versions and browser reports. Authors receive the ordered page plan and bounded adjacent narration. Reviews and local repairs use the same context to check repeated examples, transitions and missing process dependencies. Validated structured content reaches the component compiler. Failed and cancelled runs retain their checkpoints. An owner can resume an interrupted run or derive a revision of a named page. Revisions recheck concept and evidence dependents. A dependent page is edited only for a located review issue within the revision scope. Unrelated pages retain their original contents; revision-changes.json lists the scope and the pages actually changed.

Runs are stored beneath the existing owner-protected upload namespace `tmp/users/{owner}/technical-explainer-v2/{run_id}`. Briefs and references follow the application's upload authorization and retention policies. Credentials are excluded from artifacts. The HTML appendix contains run and page identifiers for revisions.

New runs hold an operating-system execution lock until completion, cancellation or failure. After a process crash or restart, an owner can resume the saved checkpoints when that lock is no longer held; the interrupted parent is recorded as failed before creating a new attempt. Active runs cannot be reclaimed. Older running records without the execution-lease marker remain ineligible for recovery because their process ownership cannot be verified safely.

## Browser requirement

Install the algorithm requirements, then provision Chromium using `python -m playwright install chromium` and its operating-system dependencies. Alternatively set `LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE` to an existing Chromium-compatible executable. The process needs permission to launch that browser.

The runtime verifier opens each compiled page and step at 1440×900 and 1280×900 desktop viewports with network access blocked. It checks console errors, text visibility, overflow, highlights, navigation and supporting controls, and saves PNG screenshots. Browser unavailability leaves a failed, recoverable run. Runtime checks are deterministic. Screenshots are available for human visual review, and model content review does not establish educational effectiveness.

`LAZYMIND_EXPLAINER_BROWSER_TIMEOUT_SECONDS` bounds browser validation. `LAZYMIND_EXPLAINER_REPAIR_ROUNDS` selects zero to two local correction rounds (default two). The harness allows at most 64 stage attempts, with a 180-second timeout per attempt. `LAZYMIND_EXPLAINER_MODEL_TIMEOUT_SECONDS` sets the elapsed model-stage budget (default 3600 seconds, clamped to 60–7200); longer talks still share this finite budget. Truncation and missing structured submissions are saved as failed attempts. Spoken duration is an estimate.

## Requests

New runs provide `explainer_brief` with topic, purpose, duration, takeaways, audience, style, sources and delivery settings. Missing, null, empty and whitespace `audience.knowledge_level` normalize to `该专业大学本科已毕业水平`.

Page edits provide `explainer_revision = {run_id, slide_id, instruction}`. Interrupted runs resume with `explainer_resume_run_id`. A failed or cancelled run also supports a targeted revision if the saved deck contains every outline page, exactly once, in the original order. All pages are reviewed again. A blocking issue on an unrelated page prevents publication and identifies the page that still needs attention. These modes are mutually exclusive. The authenticated owner and original run inputs govern access and replay.

Only explicit selection of the current paper loads its authorized text. Source windows are bounded and their truncation is recorded. Claims must use registered sources and locators. The seven page kinds and visual data contract are documented in `visual-contract.md`.

For timed talks, the validator checks that the sum of page allocations falls within 10% of the requested duration. When speaker notes are requested it also estimates spoken length at 250 CJK characters or 150 other words per minute. A deviation over 10% raises a rehearsal warning. A deviation over 20% blocks publication and directs repair to the page with the largest timing gap. Authoring, revision and repair submissions also reject notes exceeding 120% of the allocated page time, so the model can shorten them within that stage. The outline allocation cannot be increased by a page submission. These are text-based estimates; actual speaking time depends on delivery and pauses.
