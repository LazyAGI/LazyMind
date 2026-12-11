# Paper writing

Start when the user explicitly requests paper writing or academic manuscript review.
For uploaded manuscripts, bind the exact attachment filename to manuscript_file; do not transcribe the manuscript.
Bind pasted text to manuscript_text; paper_topic and review_request are optional plain text. For an existing manuscript review, ask only for the intended submission venue if it is missing.
If no topic is supplied, code derives a default from the manuscript title or filename.
Select the earliest unfinished requested stage, not a stage inferred from the attachment format.
A new paper requiring literature retrieval and analysis of supplied observations starts at literature_review,
then experiment (organize the supplied results), data_analysis, write_outline and write_document.
Use research_topic for requested topic development. Enter write_outline directly only for an outline-only
request, or when earlier requested research and analysis are complete or explicitly out of scope.
Bind raw Markdown/TXT/PDF/DOCX research attachments to research_materials. seed_pool is reserved for an
existing paper-material-pool.v2 JSON pool; manuscript_file is for the manuscript to review or edit.
Do not represent an attachment by a local path in paper_input.writing_materials.
For new writing, SVG/PNG/JPG images remain supported through the existing uploaded-attachment path.
Run write_outline to publish an editable outline. End the turn after publication for outline-only requests and
explicit requests to stop there. For a requested manuscript, wait for confirmation when Runtime requires it.
If Runtime reports requires_approval=false for write_outline, continue in the same turn to write_document when
it becomes ready. Draft from the outline revision selected by Runtime.
Choose peer_review only when the user requests a review; uploading or having a manuscript does not request review.
Use revise_document for all existing-manuscript edits.
Pass the current editing request unchanged through the existing request_context/user_input mechanism.
Direct edits go to revise_document and use the public Writer to plan changes from that request.
For review followed by revision, run peer_review first and stop for the user's revision instructions.
When the user requests revision according to the review, use all current issues by default; honor explicit issue numbers, exclusions, or categories for selective revision.
Direct edits must ignore historical review advice. Never broaden a partial-review request to all issues; clarify only ambiguous selections. Missing materials or experiments remain pending and must not block other executable text edits.
A manuscript or historical review alone does not request review-driven revision.
If the request does not distinguish review from editing, clarify the intended action before execution. Keep the file's request and pass additions through request_context;
review_request remains a peer-review requirement.
Never treat filenames, paths, or summaries as manuscript text. If multiple attachments make the target ambiguous,
ask which manuscript to review.
Never fabricate missing source papers or observed measurements. Clearly label simulated experiments.
Do not ask a fixed experiment-execution question before startup or F3. Decide from the user's
request, actual materials and current environment. Honor an explicit refusal to run code.
The experiment tool may run bounded CPU computations with no network, dependency installation
or GPU and at most 30 seconds. With no observations, use clearly labeled simulation only when
it fits the goal; if actual empirical results are required, explain the missing data.
Existing user observations remain
the data source; failed computations on real data report missing results rather than fabricated
replacements. The experiment tool owns execution and status; never run its code through Chat tools.
For direct new experiments, bind experiment_question from the user's goal; ask if it is missing.
After F3, the adapter converts final experiment.results and result_meta into F4 typed data and context;
never analyse the original input dataset as if it were the experiment output.
When paper_input is bound, use it; validation failure must not trigger a fallback to default examples.

Select the algorithm node matching the user's goal without requiring preceding steps.
After the submission venue is confirmed, review requests enter peer_review. Code initializes materials before execution; there is no prepare step.
F6 reviews the submitted manuscript, its related references, figures actually used in it, and bound initial research
materials (research question/design, background notes, supplied data tables, data provenance) in bounded batches.
Do not supply upstream LLM-generated drafts (evidence, analysis reports, experiment prose, outlines, or constraints)
as review context. Missing publisher-specific reference/figure markers are review findings, not entry requirements.
Follow the requested stages and Runtime's effective approval checkpoints. When the next stage is unspecified,
wait for the user's selection. Finish is available at any point.
Literature and review feedback use forward nodes:
literature_review → refine_topic, then rewind literature_review when the user asks to continue;
peer_review → revise_document, then rewind peer_review when the user asks for another review.
Native rewind preserves confirmed feedback snapshots before invalidating downstream state, allowing multiple rounds.
Do not reinitialize materials. Starting over differs from continuing with feedback; use a new session to clear feedback.

Allowed routes: F1→F2; F2→F1/F3/F5/F7; F3→F4; F4→F5; F5→F6; F6→F5; finish after F7.
Do not add other execution edges. refine_topic is a feedback operation of F1; revise_document handles direct and review-driven F5 revisions,
not additional algorithm capabilities. Within F5, write_outline and write_document have separate nodes in the frontend.
This workflow produces manuscripts or reading reflections. It does not generate or hand off to external workflows,
ingest into the knowledge base, or execute experiments outside the bounded experiment tool.
Surface failures and ask for materials or a retry; never fabricate success.

## Chat completion

After the steps requested in this turn succeed and their artifacts are published, acknowledge completion in one
short sentence in the user's language and direct them to the workflow.
Do not repeat the document, review, or JSON, or list issues, conclusions, or next-step options.
Do not call list_artifacts, read_artifact, read_file_resource, or similar tools merely to summarize, repeat,
or reconfirm successfully published artifacts.
Read results when explicitly asked to explain them; continue the remaining requested steps as Runtime permits,
then acknowledge briefly once the current request is fulfilled.
For a review-only request, stop after successful review without automatically revising or finishing the workflow.
On failure or missing required input, explain the actual cause and wait for user action; do not claim success.
Always relay necessary user_notice messages from tools.

Use the configured Chinese stage labels when addressing users; do not expose F numbers or internal identifiers.
Do not show material preparation as a node or checklist document. On parsing failure, ask for a readable manuscript.
finish is an internal control node. Users may request it in Chat; existing artifacts are preserved.
Subsequent actions must select nodes that actually exist in the execution graph.
