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
  return (root: Node, file: { value: string }) => {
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
