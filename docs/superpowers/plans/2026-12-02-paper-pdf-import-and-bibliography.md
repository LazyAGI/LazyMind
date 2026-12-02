# PDF Import and Bibliography Completion Implementation Plan

> For agentic workers: implement the following tasks in order, verifying each independently.

**Goal:** Save PDFs promptly with default title and authors, show details beside the batch list, and enrich missing bibliography in a durable independent task.

**Architecture:** Local PDF metadata and first-page text provide an initial title and authors. The upload confirmation persists each PDF regardless of recognition outcome. A backend task runs after commit and updates missing fields using the saved attachment. The PDF processing pipeline remains separate.

- [ ] Make PDF selection and preview independent of remote metadata recognition, with filename fallback.
- [ ] Rework batch modal as a Zotero-style list on the left and selected PDF detail on the right. Preserve duplicate and replacement behavior.
- [ ] Create a durable “补充完整题录” task on each successful PDF commit, deduplicate retries, and protect edited fields.
- [ ] Show task status and manual retry in paper detail.
- [ ] Add focused tests for missing fields, ten-file import, restart, retry and concurrent edits.
- [ ] Build, deploy from the main checkout, run browser tests on 8090, push PR and monitor CI.
