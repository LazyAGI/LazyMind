# Paper-style architecture figures
Write a graph JSON beside the HTML in /work. Put a figure where the reader needs it.
This small, complete flow shows the format. Names, dimensions, labels and captions are yours.
```json
{"nodes":{"x":{"label":"Hidden state","kind":"tensor","detail":"x ∈ ℝᵈ"},"f":{"label":"LayerNorm"}},
 "edges":{"activation":{"from":"x","to":"f","label":"x"}},
 "views":{"forward":{"title":"Normalization input"}}}
```
```html
<figure id="normalization" data-lm-diagram="model.json" data-views="forward">
  <figcaption>LayerNorm receives the hidden state of this token.</figcaption>
</figure>
```
With just a title the view includes the whole graph and infers stages from dependencies. Set "nodes" to
show a subset. With only "edges", the renderer infers nodes from the selected endpoints. Comparison
views automatically align shared nodes and pair alternative nodes at the same stage.
For editorial control, give the view "rows" instead of "nodes", e.g. [["x"],["left","right"],["sum"]].
Each row is a stage. Put concurrent modules in the same row. The renderer places and wraps text,
routes arrows, and labels them with the value they carry. Use short labels; put derivations in prose.
Node kinds are module (default), tensor and operator. An optional detail line can hold a shape or ×N.
Edge kinds are data (default), route, weight, residual and gradient. Each has a distinct line pattern.
A view draws the edges whose endpoints are both visible. Give it an explicit list of edge IDs in
"edges" to show a specific path. "focus" is an optional list of visible nodes to emphasize.
Where a missing input would change the operation, give the node named "inputs" (e.g. ["values","weights"])
and label the corresponding incoming edges with "port". Every view containing the node checks those ports.

## Whole model and detail
Use data-layout="zoom" data-views="overview routing". In the routing view set "detail_of" to the
overview node being expanded. The same routing view can appear alone near a later paragraph.
Read /templates/architecture/moe.json for a complete example with token values, selected experts and weights.
Its overview is the feed-forward sublayer, not an entire Transformer block.

## Baseline and variant
Use data-layout="compare" data-views="hc mhc". Give shared nodes the same ID, row and centered column.
In explicitly arranged views, use an empty row [] or a null slot to keep shared boundaries aligned. Both panels use one coordinate scale.
Read /templates/architecture/mhc.json for a matched comparison of the residual mixing branch in HC and mHC.
This view isolates the residual contribution; the layer branch is outside the figure.

Use the same graph file from several figures to keep names and geometry consistent. Inspect a figure
with view_image(mode="state", selector="#normalization"). For a loop, unfold two successive states,
or author custom SVG. Publication embeds the drawings directly into the HTML.

## Numeric and execution figures
Use the same figure reference with just data-lm-diagram and a figcaption. Each example below
is one complete JSON sidecar. Use local names and the same numbers as the surrounding example.
Matrix operands are supplied in multiplication order. focus uses zero-based row and column;
the displayed formula uses one-based indices. The reader can select any output cell.
```json
{"type":"matrix","operation":"matmul","inputs":[{"name":"A","values":[[1,2],[3,4]]},{"name":"B","values":[[5,1],[6,2]]}],"output":"C","focus":[0,0]}
```
For timed events supply one unit and bounds for every event. Each dependency is finish-to-start.
For a qualitative trace omit unit, start and end throughout. Each event explicitly lists its prerequisites.
```json
{"type":"timeline","unit":"ms","events":{"load":{"label":"Read tile","lane":"DMA","start":0,"end":2},"use":{"label":"Process tile","lane":"Compute","start":2,"end":5,"after":["load"]}}}
```
For absolute quantities, use comparable nonnegative components in the same unit. Rows share
one scale. Totals are calculated from the components; use a single component for plain bars.
```json
{"type":"amounts","unit":"MiB","rows":{"Baseline":{"Persistent":100,"Temporary":20},"Chunked":{"Persistent":100,"Temporary":10}}}
```

## Formulas in figures
SVG text supports short symbols such as `x_{l+1}`, `A^k`, and delimited expressions
such as `\(\alpha_i\)`. Escape backslashes in JSON (`"label":"\\(\\alpha_i\\)"`).
For fractions, matrices or radicals in a custom SVG, give MathML its own HTML layout area:
```html
<foreignObject x="24" y="40" width="120" height="64">
  <div xmlns="http://www.w3.org/1999/xhtml">\(\frac{a}{b}\)</div>
</foreignObject>
```
For an interactive equation, author its states inside HTML templates and switch the
rendered nodes with `output.replaceChildren(template.content.cloneNode(true))`.
For changing numbers, keep the typeset symbols in place and update a separate span.
