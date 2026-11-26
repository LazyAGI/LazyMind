Use one of these seven visual objects per slide. All labels, details, code lines, and teaching steps are plain text. Use local IDs to link the explanation to the exact elements it addresses. All elements are visible in the initial diagram. Each step changes the emphasis and displays its explanation.

The examples below illustrate shape only, not facts to reuse. Replace every label and value with content for the current topic. Prefer 2–6 concise visual elements and 2–5 steps. A process node should name one operation, not contain a paragraph; move qualifications and detailed substeps into the explanation or notes. Do not shrink fonts to fit extra content.

| kind | Example visual |
| --- | --- |
| point | `{"items":[{"id":"premise","label":"A necessary premise","detail":"Why this premise matters to the conclusion."}]}` |
| comparison | `{"columns":[{"id":"option-a","label":"Option A","detail":"Its relevant tradeoff"},{"id":"option-b","label":"Option B","detail":"Its relevant tradeoff"}]}` |
| process | `{"nodes":[{"id":"input","label":"Input"},{"id":"operation","label":"Operation"},{"id":"output","label":"Output"}],"edges":[["input","operation"],["operation","output"]]}` |
| case | `{"items":[{"id":"given","label":"Starting conditions","detail":"The concrete situation."},{"id":"observed","label":"Observation","detail":"What changed and what was measured."}]}` |
| code | `{"language":"Python","lines":[{"id":"parse","text":"value = parse(payload)"},{"id":"validate","text":"validate(value)"}]}` |
| chart | `{"unit":"count","items":[{"id":"a","label":"Case A","value":12},{"id":"b","label":"Case B","value":5}]}` |
| summary | `{"items":[{"id":"rule","label":"The conclusion and its boundary."},{"id":"next","label":"The practical next check."}]}` |

Process edges are directed pairs of node IDs. List each actual transition explicitly, including branches. For example, use `{"text":"Explain what this operation does to the input.","highlight_ids":["operation"]}` for a step on the process slide above. Write the actual mechanism, comparison, observation, or test in the audience's language. Keep long evidence and qualifications in the speaker notes and appendix.
