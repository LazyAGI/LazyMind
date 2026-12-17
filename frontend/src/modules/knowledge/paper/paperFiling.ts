import type { PaperFolder, PaperRecord } from './model';

export function memberships(paper: PaperRecord) {
    const ids = new Set(paper.collectionIds);
    if (paper.folderId) ids.add(paper.folderId);
    return ids;
}

// A directory includes its descendants. Never infer a direct parent from
// being visible in that directory, or replace unrelated Zotero collections.
export function filingScope(papers: PaperRecord[], current: string | null) {
    const counts = new Map<string, number>();
    for (const paper of papers) {
        for (const id of memberships(paper)) counts.set(id, (counts.get(id) ?? 0) + 1);
    }
    const common = [...counts.keys()].filter(id => counts.get(id) === papers.length);
    const source = current && common.includes(current) ? current : common.length === 1 ? common[0] : null;
    return { counts, source };
}

export function filingPaths(folders: PaperFolder[]) {
    const byId = new Map(folders.map(folder => [folder.id, folder]));
    const paths = new Map<string, string>();
    for (const folder of folders) {
        const parts: string[] = [];
        const seen = new Set<string>();
        let node: PaperFolder | undefined = folder;
        while (node && !seen.has(node.id)) {
            seen.add(node.id);
            parts.unshift(node.name);
            node = node.parentId ? byId.get(node.parentId) : undefined;
        }
        paths.set(folder.id, parts.join(' / '));
    }
    return paths;
}
