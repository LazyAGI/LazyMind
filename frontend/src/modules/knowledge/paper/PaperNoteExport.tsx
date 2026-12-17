import type { CheckboxChangeEvent } from 'antd/es/checkbox';
import { Button, Checkbox, Modal, Spin, message } from 'antd';
import { useLayoutEffect, useRef, useState } from 'react';
import { copySavedCitation } from './copyCitation';
import { needsAccessCheck } from './libraryAccess';
import { collectNotes, notesMarkdown, type NoteEntry } from './noteExport';
import { readPaperNotes } from './store';
import './PaperNoteExport.scss';

export interface NoteScope {
    dataset: string;
    isCurrentScope: () => boolean;
    onAccessFailure: () => void;
}

function download(text: string) {
    const link = document.createElement('a');
    const url = URL.createObjectURL(new Blob([text], { type: 'text/markdown;charset=utf-8' }));
    link.href = url;
    link.download = '论文笔记.md';
    document.body.appendChild(link);
    link.click();
    link.remove();
    const revoke = URL.revokeObjectURL.bind(URL);
    setTimeout(() => revoke(url), 1000);
}

class Changed extends Error {}

function useNoteExport(scope: NoteScope) {
    const request = useRef<AbortController | null>(null);
    const [pending, setPending] = useState(false);
    const [preview, setPreview] = useState<NoteEntry[]>();
    useLayoutEffect(() => () => request.current?.abort(), []);
    const close = () => {
        request.current?.abort();
        setPending(false);
        setPreview(undefined);
    };
    const run = async (paperIds: string[], selection?: NoteEntry[], save = false) => {
        if (pending || !scope.isCurrentScope()) return;
        const controller = new AbortController();
        request.current = controller;
        const current = () => !controller.signal.aborted && scope.isCurrentScope();
        setPending(true);
        // Re-read on every copy/download, including when the preview came
        // from the server. Permissions or attachment bindings may have changed.
        const read = async () => {
            const requested = selection ? [...new Set(selection.map(entry => entry.paperId))] : paperIds;
            const saved = await readPaperNotes(scope.dataset, requested, controller.signal);
            if (!current()) throw new Changed();
            try { return collectNotes(scope.dataset, saved.data, requested); }
            catch { throw new Changed(); }
        };
        try {
            if (!selection) {
                const entries = await read();
                if (current()) setPreview(entries);
                return;
            }
            const text = read().then(entries => {
                const latest = new Map(entries.map(entry => [entry.id, entry]));
                if (!current() || selection.some(item => JSON.stringify(latest.get(item.id)) !== JSON.stringify(item))) throw new Changed();
                return notesMarkdown(selection);
            });
            if (save) {
                const content = await text;
                if (current()) download(content);
            } else {
                await copySavedCitation(text, '复制失败');
                if (current()) message.success('已复制笔记及出处');
            }
        } catch (error) {
            if (!current()) return;
            if ((error as {response?: {status?: number}})?.response?.status === 409) error = new Changed();
            if (needsAccessCheck(error) || error instanceof Changed) {
                close();
                scope.onAccessFailure();
                message.warning(error instanceof Changed ? '笔记或出处已变化，请重新打开核对' : '无法访问所选论文，请重新检查权限');
            } else message.error('无法读取或导出笔记，请重试');
        } finally {
            if (current()) setPending(false);
        }
    };
    return { pending, run, preview, close };
}

export function CopyPaperNote({ scope, entry }: { scope: NoteScope; entry: NoteEntry }) {
    const { pending, run } = useNoteExport(scope);
    return <Button type="link" size="small" loading={pending}
        onClick={() => void run([entry.paperId], [entry])}>复制笔记及出处</Button>;
}

export default function PaperNoteExport({ scope, paperIds }: { scope: NoteScope; paperIds: string[] }) {
    const { pending, run, preview, close } = useNoteExport(scope);
    const [selected, setSelected] = useState(new Set<string>());
    const chosen = preview?.filter(item => selected.has(item.id)) || [];
    return <>
        <Button type="text" size="small" loading={pending && !preview}
            onClick={() => { setSelected(new Set()); void run(paperIds); }}>整理笔记</Button>
        {preview && <Modal title="整理笔记" width={680} open onCancel={close} footer={<>
            <Button onClick={close}>取消</Button>
            <Button disabled={!chosen.length || pending} onClick={() => void run(paperIds, chosen)}>复制 Markdown</Button>
            <Button disabled={!chosen.length || pending} type="primary" onClick={() => void run(paperIds, chosen, true)}>导出 Markdown</Button>
        </>}>
            {!preview.length ? <p>所选的 {paperIds.length} 篇论文还没有笔记。</p> : <Spin spinning={pending}>
                <div className="paper-notes-toolbar">
                    <Checkbox checked={chosen.length === preview.length} indeterminate={chosen.length > 0 && chosen.length < preview.length}
                        onChange={(event: CheckboxChangeEvent) => setSelected(new Set(event.target.checked ? preview.map(item => item.id) : []))}>全选</Checkbox>
                    {paperIds.length} 篇中有 {new Set(preview.map(entry => entry.paperId)).size} 篇有笔记 · 已选 {chosen.length} / {preview.length} 条 · 原文链接需有本库权限
                </div>
                <div className="paper-notes-preview">
                    {preview.map((item, index) => <div key={item.id}>
                        {preview[index - 1]?.paperId !== item.paperId && <header><strong>{item.paper}</strong><div>{item.citation}</div></header>}
                        <article>
                            <Checkbox aria-label={`选择第 ${index + 1} 条${item.label}`} checked={selected.has(item.id)} onChange={(event: CheckboxChangeEvent) => {
                                const next = new Set(selected);
                                if (event.target.checked) next.add(item.id);
                                else next.delete(item.id);
                                setSelected(next);
                            }}>{item.label}{item.title && ' · ' + item.title}</Checkbox>
                            {item.body && <p>{item.body}</p>}
                            {item.quote && <blockquote>原文摘录 · {item.quote}</blockquote>}
                            <footer>{item.origin ? <>
                                {item.origin.label && item.origin.label + ' · '}
                                {item.origin.href ? <a href={item.origin.href} target="_blank" rel="noopener noreferrer">查看原文第 {item.origin.page} 页 ↗</a>
                                    : (item.origin.page ? `第 ${item.origin.page} 页 · ` : '') + '无法定位原文'}
                            </> : '未记录原文位置'}</footer>
                        </article>
                    </div>)}
                </div>
            </Spin>}
        </Modal>}
    </>;
}
