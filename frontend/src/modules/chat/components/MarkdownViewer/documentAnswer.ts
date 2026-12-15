import { createContext } from "react";

// Only the embedded document assistant opts into this presentation.
export const DocumentAnswer = createContext(false);

interface Node {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: Node[];
  position?: { start: { offset?: number }; end: { offset?: number } };
}

// CommonMark treats **判断。**后文 as plain text because punctuation
// precedes the closing delimiter. Repair just that CJK boundary in prose.
export function remarkDocumentEmphasis() {
  return (root: Node, file: { value: string | Uint8Array }) => {
    function visit(node: Node) {
      if (!node.children || ["link", "linkReference", "strong"].includes(node.type)) return;
      node.children = node.children.flatMap(child => {
        if (child.type !== "text") {
          visit(child);
          return [child];
        }
        const value = child.value || "";
        if (!value.includes("**") || !child.position) return [child];
        // Escaped markup and character entities have already been decoded.
        // Never reinterpret explicitly literal asterisks.
        if (file.value.slice(child.position.start.offset, child.position.end.offset) !== value) return [child];
        const parts: Node[] = [];
        let cursor = 0;
        const pattern = /(?<!\*)\*\*(?!\s)([^*\r\n]+?[。！？，、：；）】”」])\*\*(?=[\p{L}\p{N}])/gu;
        for (const match of value.matchAll(pattern)) {
          if (match.index! > cursor) parts.push({ type: "text", value: value.slice(cursor, match.index) });
          parts.push({ type: "strong", children: [{ type: "text", value: match[1] }] });
          cursor = match.index! + match[0].length;
        }
        if (!cursor) return [child];
        if (cursor < value.length) parts.push({ type: "text", value: value.slice(cursor) });
        return parts;
      });
    }
    visit(root);
  };
}

function headerLabel(node: Node): string | undefined {
  if (node.type === "text") return node.value;
  if (!["th", "strong", "em", "code"].includes(node.tagName || "")) return;
  const parts = node.children?.map(headerLabel) || [];
  if (parts.every(part => part !== undefined)) return parts.join("");
}

// Keep the original table and interactive links. Narrow containers can show
// each row as label/value pairs without copying interactive header content.
export function rehypeDocumentTables() {
  return function visit(node: Node) {
    if (node.tagName !== "table") {
      node.children?.forEach(visit);
      return;
    }
    const head = node.children?.find(child => child.tagName === "thead");
    const body = node.children?.find(child => child.tagName === "tbody");
    const headers = head?.children?.filter(child => child.tagName === "tr");
    if (headers?.length !== 1 || !body || node.children?.some(child => child.tagName && child !== head && child !== body)) return;
    const columns = headers[0].children?.filter(child => child.tagName === "th") || [];
    const labels = columns.map(column => headerLabel(column)?.trim());
    const rows = body.children?.filter(child => child.tagName === "tr") || [];
    const cells = rows.map(row => row.children?.filter(child => child.tagName === "td") || []);
    if (columns.length < 3 || !rows.length || labels.some(label => !label) ||
        cells.some(row => row.length !== labels.length) ||
        [...columns, ...cells.flat()].some(cell => cell.properties?.colSpan || cell.properties?.rowSpan)) return;
    node.properties = { ...node.properties, role: "table", dataDocumentRows: "true" };
    for (const row of [headers[0], ...rows]) row.properties = { ...row.properties, role: "row" };
    for (const column of columns) column.properties = { ...column.properties, role: "columnheader", scope: "col" };
    for (const row of cells) row.forEach((cell, index) => {
      cell.properties = { ...cell.properties, role: "cell" };
      cell.children = [
        { type: "element", tagName: "span", properties: { ariaHidden: true, className: ["document-answer-label"] },
          children: [{ type: "text", value: labels[index] }] },
        { type: "element", tagName: "div", properties: { className: ["document-answer-value"] }, children: cell.children },
      ];
    });
  };
}
