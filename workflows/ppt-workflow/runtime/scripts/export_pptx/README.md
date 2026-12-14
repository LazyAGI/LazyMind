# Editable static export

Static adaptation runs only in the export browser. It never saves changes to the
published HTML, selected tabs, interactive scripts, or notes.

Declared tab panels and overflowing scroll regions are expanded before extraction.
Tables use available width, wrap text, and may split into columns with repeated
headers. Splitting is limited to plain tables with one header and body; spanning
cells and grouped layouts are not guessed. Every data row is preserved.

The default table text floor is **14 points in the resulting 10-inch-wide PPTX**,
including nested text and the effect of export scaling. Configure the exporter
process with `LAZYMIND_PPT_MIN_TABLE_FONT_PT` to explicitly change this positive,
finite threshold. Ordinary tables below the floor are also checked and reflowed
within their available layout region.

The exporter preserves page count. If the available area cannot hold the content
at the configured floor, export fails with `PPTX_READABILITY` and a page number.
The HTTP export path returns 422. This error cannot fall back to a screenshot,
omit rows, or silently lower the font floor. The caller must reduce content
density or explicitly authorize and provide continuation pages before exporting
again. The adapter does not automatically create continuation pages.

Run regressions with `npm test` after configuring the installed Playwright browser
and the Python interpreter used for font subsetting.
