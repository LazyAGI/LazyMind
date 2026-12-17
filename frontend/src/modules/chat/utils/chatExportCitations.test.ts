import { describe, expect, it } from "vitest";
import { exportCitationMarkdown } from "./chatExportCitations";

const sources = [
  { citation_id: "1.1", source_type: "external" as const, title: "Web report", url: "https://example.com/report", content: "Web evidence" },
  { citation_id: "2.1", file_name: "Internal report", dataset_id: "kb", document_id: "doc", content: "Internal evidence" },
];

describe("portable export citations", () => {
  it("converts grouped citations, lists only cited sources and preserves code and block formatting", () => {
    const code = "```md\n[1](#source-1.1)\n```";
    const input = `${code}\n\n> 结论[1](#source-1.1,2.1)\n> 下一行\n\n- 再次引用[1](#source-1.1)\n\n\`[1](#source-1.1)\``;
    const result = exportCitationMarkdown(input, [...sources, { citation_id: "unused", title: "unused" }], "https://lazymind.example");
    expect(result).toContain(code);
    expect(result).toContain("`[1](#source-1.1)`");
    expect(result).toContain("> 结论[1](https://example.com/report) [1](https://lazymind.example/lib/knowledge/knowledge/kb/doc?");
    expect(result).toContain("> 下一行");
    expect(result).toContain("- 再次引用[1](https://example.com/report)");
    expect(result).toContain("Internal evidence");
    expect(result).not.toContain("unused");
    expect(result.match(/- 1\.1：/g)).toHaveLength(1);
  });
  it("does not modify ordinary Markdown and marks missing sources without unsafe URLs", () => {
    const plain = "# Report\n\n[a](https://example.com)\n";
    expect(exportCitationMarkdown(plain, sources, "https://local.example")).toBe(plain);
    const result = exportCitationMarkdown("[1](#source-missing) [2](#source-bad)", [{ citation_id: "bad", url: "javascript:alert(1)", title: "Bad" }], "https://local.example");
    expect(result).toContain("来源信息缺失");
    expect(result).not.toContain("javascript:");
    expect(result).not.toContain("#source-");
  });
});

it("exports distinct cited locations from one paper without substituting the first search result", () => {
  const papers = [5,9,11].map((page,index) => ({
    citation_id: "1." + (index+1), dataset_id:"kb", document_id:"d", file_name:"paper.pdf",
    group_name:"paper_ir", metadata:{page:page-1,source_sha256:"a".repeat(64)}, content:"excerpt " + page,
  }));
  const result = exportCitationMarkdown("[1](#source-1.2) [1](#source-1.3)", papers, "https://local.example");
  for (const page of [9,11]) {
    expect(result).toContain("parsedPage=" + page);
    expect(result).toContain("excerpt " + page);
  }
  expect(result).not.toContain("excerpt 5");
  expect(result).not.toContain("来源信息缺失");
});

describe("reader citations in saved Markdown", () => {
  const papers = [5,9,11].map((page,index) => ({
    index: "1." + (index+1), dataset_id:"kb", document_id:"d", file_name:"paper.pdf",
    group_name:"paper_ir", metadata:{page:page-1,source_sha256:"a".repeat(64)}, content:"excerpt " + page,
  }));
  const save = (text:string) => exportCitationMarkdown(text, papers, "https://local.example");

  it("keeps raw, grouped and adjacent markers linked in order, including escaped pipes in table cells", () => {
    const text = "| A | B |\n|---|---|\n| a \\| [1](#source-1.1) | [[1.2]][1.3] |\n\n> [[1.1]] and [1](#source-1.2,1.3)";
    const output = save(text);
    const [body, notes] = output.split("## 参考资料");
    expect(body).toContain("| a \\| [1](https://");
    expect(body.match(/parsedPage=\d+/g)).toEqual([5,9,11,5,9,11].map(n=>"parsedPage="+n));
    expect(notes.match(/excerpt \d+/g)).toEqual(["excerpt 5","excerpt 9","excerpt 11"]);
  });

  it("leaves unknown IDs, escaped examples, code, normal links, image labels and reference links intact", () => {
    const text = [
      "Unknown [1.4] [[1.4]] [1.22] [10.1] and 1.1",
      "\\[1.1] \\[[1.2]] \\[1](#source-1.1) `[[1.3]]`",
      "[1.1](https://example.org) [see [1.2]](/path) ![see [[1.3]]](img.png)",
      "[1.1][report] and [1.2](#other)",
      "[report]: https://example.org",
      "    [[1.1]]",
      "```md\n[1.1]\n```",
    ].join("\n\n");
    expect(save(text)).toBe(text);
  });

  it("does not redirect a later matching code example when a table cell contains an escaped pipe", () => {
    const cell = "a | [1](#source-1.2)";
    const code = "```\n"+cell+"\n```";
    const result = save("| result |\n|---|\n| a \\| [1](#source-1.2) |\n\n"+code);
    expect(result).toContain(code);
    expect(result).toContain("a \\| [1](https://");
  });
});
