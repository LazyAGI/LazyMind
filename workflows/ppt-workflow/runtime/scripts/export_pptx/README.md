# Editable static export

Static adaptation runs only in the export browser. It never saves changes to the
published HTML, selected tabs, interactive scripts, or notes.

Declared tab panels, panels discovered from local view-switch buttons, and
overflowing scroll regions are expanded before extraction. Hidden notes remain hidden.
Tables use available width, wrap text, and may split into columns with repeated
headers. Splitting is limited to plain tables with one header and body; spanning
cells and grouped layouts are not guessed. Every data row is preserved.

The default table text floor is **14 points in the resulting 10-inch-wide PPTX**,
including nested text and the effect of export scaling. Configure the exporter
process with `LAZYMIND_PPT_MIN_TABLE_FONT_PT` to explicitly change this positive,
finite threshold. Ordinary tables below the floor are also checked and reflowed
within their available layout region.

The default `--table-overflow paginate` keeps readable pages unchanged and moves
tables from overly dense pages onto editable continuation slides. It repeats
headers, splits long rows, carries merged-cell labels and source speaker notes,
and leaves references on the original slide. The source HTML is never rewritten.

`--table-overflow preserve` explicitly permits compact tables and returns a
readability-choice signal. The approval-mode UI delivers this file first, then
offers an optional paginated copy after workflow completion. Declining keeps the
delivered file. Automatic mode uses pagination immediately.

`--table-overflow strict` is available for diagnostics: density that cannot meet
the floor returns `PPTX_READABILITY` (HTTP 422). No policy permits dropping rows
or disguising missing content with raster fallback.

Run regressions with `npm test` after configuring the installed Playwright browser
and the Python interpreter used for font subsetting.
