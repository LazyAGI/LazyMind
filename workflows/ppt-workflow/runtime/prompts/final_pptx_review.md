Final PPTX delivery uses one policy for every executor and export route.

1. Inspect the exact final PPTX bytes with the executing host's renderer and
   vision capability first. An HTML screenshot, file existence or object bounds
   alone does not establish PowerPoint readability. Bind findings to the final
   file hash and actual rendered pages. Use the scoring renderer and font
   environment for task comparisons; report unknown renderer parity.
2. Check every rendered page for overflow, overlap, occlusion, clipping, missing
   glyphs and legibility. Geometry checks are conservative aids. Rotated,
   vertical or otherwise unsupported text transforms require pixel inspection,
   not an untransformed box comparison.
3. Allow at most two local geometry repair attempts on problem pages. Preserve
   text, fonts, notes, data, page count, image aspect ratios and unrelated pages.
   Re-render and inspect each candidate before adoption. Repeated versions,
   invalid/stale patches, exhausted budget, cancellation or unavailable review
   stop this procedure. Broader authoring changes belong in the existing
   authoring/edit flow, not an unbounded delivery repair loop.
4. Accept only a final file that passed actual pixel review. Retain the original
   as a fallback on failure, but return a failed/needs-revision outcome instead
   of completing the task as accepted. Record unresolved findings, file hashes,
   all review/repair requests, replay/render time and recovery costs. Unknown
   provider charges remain unknown rather than zero.

When the host cannot render or patch PPTX itself, `ppt_review_pptx` is an optional
adapter for this same procedure. The host supplies its own model responses and
inspects its returned PNGs; the adapter never selects a different provider.
Do not require this adapter when host-native capabilities suffice. If no review
executor is available, including an on-demand panel export without an active
host, preserve the fallback and report unavailable review. File transport does
not turn that state into acceptance. Core remains responsible for deterministic
ownership, revision, lease and file checks, not model-based quality decisions.
