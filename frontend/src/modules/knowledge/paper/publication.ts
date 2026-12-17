// This is publication metadata, never arbitrary TeX or an executable preamble.
// Canonical fields (title, authors, identifiers, venue and year) stay editable.
const types = new Set(["article", "inproceedings", "conference", "incollection", "book", "inbook", "proceedings",
    "phdthesis", "mastersthesis", "techreport", "misc", "unpublished", "manual", "booklet"]);
const limits = {
    pages: 128, volume: 128, number: 128, publisher: 512, address: 512, series: 512, edition: 128,
    month: 128, editor: 2048, isbn: 128, issn: 128, organization: 512, school: 512, institution: 512,
};
type Field = keyof typeof limits;
export type Publication = { type: string } & Partial<Record<Field, string>>;
const fields = Object.keys(limits) as Field[];

export function publication(value?: Publication, record?: number): Publication | undefined {
    if (!value || !types.has(value.type)) return;
    const result: Publication = { type: value.type };
    let length = result.type.length;
    for (const field of fields) {
        const text = value[field];
        if (typeof text !== "string" || !text.trim()) continue;
        const size = Array.from(text).length;
        length += size;
        if (length > 4096 || size > limits[field] || /[\p{Cc}\u2028\u2029\u202a-\u202e\u2066-\u2069\u061c\u200e\u200f]/u.test(text)) {
            if (record) throw new Error("BibTeX 第 " + record + " 条的 " + field + " 字段过长或含不可见控制字符，请检查后重新导入");
            return;
        }
        result[field] = text.trim();
    }
    return result;
}

export function conferencePaper(value?: Publication) {
    return value?.type === "inproceedings" || value?.type === "conference";
}

// Strip simple BibTeX case guards for display, preserving nested TeX expressions.
export function displayName(text: string) {
    return text.replace(/\{([A-Z][A-Z0-9-]*)\}/g, "$1");
}
