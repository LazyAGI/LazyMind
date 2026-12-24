import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

const source = fs.readFileSync(
  path.resolve(
    process.cwd(),
    "../../frontend/src/modules/knowledge/pages/detail/index.tsx",
  ),
  "utf8",
);

describe("knowledge detail toolbar", () => {
  it("keeps a single import dropdown and create-folder button in the sidebar", () => {
    const sidebar = source.match(/<aside\b[\s\S]*?<\/aside>/)?.[0];
    expect(sidebar).toContain('t("knowledge.libraryActions")');
    expect(sidebar).not.toContain("<Space.Compact");
    expect(sidebar.match(/<Button\b/g)).toHaveLength(2);
    expect(sidebar.match(/<Dropdown\b/g)).toHaveLength(1);
    const dropdown = sidebar.match(/<Dropdown\b[\s\S]*?<\/Dropdown>/)?.[0];
    expect(dropdown).toContain('{t("knowledge.importFile")}');
    expect(sidebar).toContain('{t("knowledge.createFolder")}');
    expect(sidebar).not.toContain("knowledge.batch");
  });
});
