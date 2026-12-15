# Paper library persistence

The server is the source of truth. The library uses normalized `paper_library_entries`, `paper_library_folders`, `paper_library_attachments`, and `paper_library_notes`. Entries own reading state, tags, filing, revisions, and confirmed bibliography. `academic_works` owns scholarly identity; attachments retain document and import identities. Removing an entry or detaching an attachment does not delete the original document.

## Upgrading existing libraries

On the development migration path, a new pre-drop migration copies `paper_libraries` into a temporary backup before the already-published normalized-entity migration drops the original table. The subsequent preservation migration restores the original `data_json`, revision, and timestamps to `paper_libraries`, then removes the temporary backup. A finalization migration handles databases that already ran the earlier branch's preservation step. The restored graph remains an immutable archive. The preservation migration also creates `paper_library_legacy_states` and converts `datasets.ext.library_kind = 'paper'` to `datasets.scene = 'academic_papers'`, without removing other dataset settings.

`paperlibrary.EnsureLegacy` converts an archived library in one database transaction before its first library access or statistics query. The transaction locks the dataset, imports papers, folder hierarchy, attachments, notes, and the owner's important-paper marks, and commits `migrated_at` with the normalized rows. Failed conversions roll back completely; the original graph remains available for a safe retry. A committed marker prevents subsequent reads, restarts, or catalog refreshes from replaying old state over normalized edits or removed memberships.

Duplicate legacy bibliography identities keep separate private work identities when necessary to retain distinct entries, with their confirmed identifiers and a visible association warning. Existing scholarly work IDs are reused even when no public identifier is available. Hidden papers and orphaned historical child materials are retained behind removed-entry tombstones, so migration does not resurrect previously removed papers. Ambiguous document memberships, foreign-dataset documents, or invalid folder trees fail conversion atomically and leave the archive intact for explicit resolution. No migration silently discards such records.

## Auxiliary data and complete backups

`paper_library_legacy_states.extras_json` stores auxiliary data that is not represented by normalized columns: collections, annotations, relations, merge and migration snapshots, source identities, additional metadata, and unknown future fields. Reads merge these fields behind the current normalized entities. Current revisions, bibliography, filing, notes, attachments, and removal state take precedence; an archived entity cannot reappear merely because it remains in auxiliary JSON.

The API returns auxiliary fields alongside `data.folders`, `data.papers`, `data.attachments`, and `data.notes`. `data.legacy` contains the immutable original graph for complete backup and audit. Per-entity extensions such as `zoteroSources`, `collectionIds`, metadata confidence, PMID, ISBN, attachment MIME type, and file size round-trip through the projection. A complete backup should serialize the entire returned `data`, including unknown fields and `legacy`. Restoring a backup into another library preserves its original archive in `restoredArchives`, deduplicated by a SHA-256 content identity; it never overwrites the destination archive. Backup/import envelopes support up to 48 MiB.

### Reader snapshots

List requests can use `include_archive=false` to omit the immutable graph. A request with `document_id` returns the live entries linked to that document in this dataset, including their notes, active attachments and corresponding annotations. It omits folders, the archive, unrelated extensions and processing status. Counts describe the returned subset. Multiple matches are preserved so the reader can refuse ambiguous note writes. A detached or deleted document produces an empty list. Never use a reader snapshot as input to a complete backup.

PostgreSQL reads the normalized graph within a repeatable-read transaction. Original file checks run after releasing the connection. File availability and downstream processing can change independently of the snapshot.

## Mutations and imports

`GET /academic/library?target_dataset_id=…` returns the current data, write permission, counts, and processing activity. Paper and folder mutations use their current entity revision; stale writes return `409 PAPER_LIBRARY_CONFLICT`. The former whole-graph `PUT` contract is retired. The normalized PATCH/POST endpoints perform individual changes transactionally.

A move with a nonempty `source_folder_id` replaces just that membership. An empty target removes that membership. An explicit empty source adds a destination and keeps all existing memberships. Older clients that omit the source still replace the whole set. Explicit null is invalid. Deleting a folder subtree moves normalized papers to the deleted root's parent and removes the deleted folder IDs from live auxiliary collections and paper memberships, including hidden historical records. Original notes, annotations, document files, and the immutable graph archive remain retained.

`POST /academic/zotero/import` submits confirmed metadata to `paperlibrary.ImportSnapshot`. One transaction adds new stable entities, resolves scholarly identity, remaps dependent references, and merges auxiliary data. Repeating the same source import reuses existing records. Existing corrected bibliography, reading state, filing, and notes take precedence over source snapshots. Each attachment retains its own source even when its paper matches an existing bibliography from another provider. Attachment upload happens after metadata confirmation and preserves its saved document identity when processing or response delivery fails.

Note mutations and newly merged children advance the entry revision. A stale deletion confirmation must be dismissed before reloading the entry. Clients can also send `expected_content_sha256` with a note update or deletion. Hash the exact UTF-8 content, including any legacy quotation prefix. If the note has changed, `409 PAPER_NOTE_CONFLICT` lets the reader compare the draft against the latest text. A repeated update to the same content is safe. Older clients without the digest retain their original behavior.

Attachment availability requires an existing, non-deleted document backed by a regular original file. Missing files remain visible as unavailable historical references. Their presence does not enable reader actions or silently recreate removed membership.

Complete version 3 and 4 snapshots include the folders, papers, attachments, and notes arrays. They may retain children of previously removed papers and unavailable original-document references. Import preserves those children behind removed-entry tombstones and retains their source snapshot in backup history. Missing or deleted originals never create new scholarly document links; references to another dataset are rejected. Partial imports still require existing parent papers and document references.

## Verification

`paperlibrary/legacy_test.go` covers populated conversion, full auxiliary preservation, idempotent imports, injected transactional failure, normalized edits after migration, and SQLite close/reopen. The same package tests run on PostgreSQL with the isolated-schema ORM test configuration.

`migrate/legacy_paper_library_test.go` inserts a populated graph before the pre-drop backup migration, executes the remaining real migration sequence, and checks the archive, dataset scene, normalized projection, auxiliary fields, and repeated reads on SQLite and an isolated PostgreSQL database. It also exercises the migration runner across previously applied histories and single-step rollback. Aggregate/dev schema parity and rollback tests remain in `migrate/paper_library_test.go`.

### Read consistency and primary attachments

The interactive collection snapshot may be revalidated with its ETag. Core checks access before evaluating the validator and scopes it to the caller, dataset and serialized projection. Reuse only the matching in-memory snapshot. A denied or failed read must not resurrect cached content. Exports still require a complete fresh response. Conditional responses save transfer and browser work, while the server still produces the projection.

An explicit primary attachment keeps its identity when the underlying file disappears. A readable supplement remains available through attachment management. Only an explicit replacement should redirect primary reading or downstream workflows. Legacy records without an assigned primary retain their fallback. PDF evidence tied to a known digest must be rejected on version mismatch. Citation keys, ISBNs and PMIDs are included in import, replay, lookup and backup coverage.

## List projection

A collection request with `include_archive=false&summary_only=true` and no document filter can return `summary_only: true`. This projection keeps ordered note IDs, attachment availability, membership and completeness flags. It omits live abstract, note and annotation bodies. The empty notes array is a placeholder. Historical merge and migration snapshots may still contain text. This projection offers no redaction guarantee.

Use separate validators for each representation. Reauthorize conditional requests. Load the full snapshot before showing details, searching note bodies or abstracts, or editing content. Fetch archives explicitly for backup and restoration. Never persist the list projection as a replacement snapshot. Large ID filters use a JSON array in PostgreSQL to avoid the bind parameter ceiling. The list still scales with collection size.
