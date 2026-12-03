import { AcademicSummaryContext } from '@/modules/knowledge/components/PaperTasks/academicSummaryContext';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { axiosInstance } from '@/components/request';
import AcademicChatBanner, { useAcademicChatSummary } from './ChatBanner';
import { createInstance } from 'i18next';
import { I18nextProvider } from 'react-i18next';
import zhCN from '@/i18n/locales/zh-CN';

vi.mock('@/components/request', () => ({ axiosInstance: { get: vi.fn() }, BASE_URL: '' }));
const i18n = createInstance();
void i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { translation: zhCN } }, initImmediate: false });

const summary = { kind: 'ppt', dataset_id: 'papers', status: 'awaiting_downstream', version: 1 };
const get = vi.mocked(axiosInstance.get);

function CurrentLocation() {
    const location = useLocation();
    return <div data-testid="location">{location.pathname + location.search}</div>;
}

function Page({ conversation, completed = false }: { conversation: string; completed?: boolean }) {
    const summary = useAcademicChatSummary(conversation, completed);
    return <I18nextProvider i18n={i18n}><AcademicSummaryContext.Provider value={summary}>
        <header><AcademicChatBanner /></header><footer><AcademicChatBanner placement="footer" /></footer>
    </AcademicSummaryContext.Provider><CurrentLocation /></I18nextProvider>;
}

async function tick(ms = 0) {
    await act(async () => { vi.advanceTimersByTime(ms); });
}

beforeEach(() => {
    vi.useFakeTimers();
    get.mockReset();
});
afterEach(() => {
    cleanup();
    vi.useRealTimers();
});

describe('paper Chat navigation', () => {
    it('requests only a summary for static handoffs and refreshes on focus', async () => {
        get.mockResolvedValue({ data: summary });
        render(<MemoryRouter><Page conversation="ppt-chat" /></MemoryRouter>);
        await tick();
        expect(get).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({
            params: { conversation_id: 'ppt-chat', view: 'summary' },
        }));
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(1);
        fireEvent(window, new Event('focus'));
        await tick();
        expect(get).toHaveBeenCalledTimes(2);
        expect(screen.getByText('汇报 PPT')).toBeInTheDocument();
    });

    it('does not overlap slow requests or apply a previous Chat response', async () => {
        let finish!: (value: { data: typeof summary }) => void;
        get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
        const view = render(<MemoryRouter><Page conversation="old-chat" /></MemoryRouter>);
        fireEvent(window, new Event('focus'));
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(1);
        get.mockResolvedValue({ data: { ...summary, kind: 'reflection' } });
        view.rerender(<MemoryRouter><Page conversation="new-chat" /></MemoryRouter>);
        await tick();
        await act(async () => { finish({ data: summary }); });
        expect(screen.getByText('阅读心得')).toBeInTheDocument();
        expect(screen.queryByText('汇报 PPT')).not.toBeInTheDocument();
        view.unmount();
        fireEvent(window, new Event('focus'));
        await tick(6000);
        expect(get).toHaveBeenCalledTimes(2);
    });

    it('keeps waiting for automatic review after expansion completes and then navigates', async () => {
        const completed = { ...summary, kind: 'expansion', goal: 'review', status: 'completed', ready_count: 2 };
        get.mockResolvedValueOnce({ data: { ...completed, processing_count: 1 } }).mockResolvedValueOnce({ data: completed }).mockResolvedValueOnce({
            data: { ...completed, next_conversation_id: 'review-chat' },
        });
        render(<MemoryRouter initialEntries={['/?paper_auto_review=1']}><Routes>
            <Route path="/" element={<Page conversation="expand-chat" />} />
            <Route path="*" element={<CurrentLocation />} />
        </Routes></MemoryRouter>);
        await tick();
        expect(screen.getByText('正在补齐论文正文')).toBeVisible();
        expect(screen.queryByText('还需要补充可用全文')).not.toBeInTheDocument();
        await tick(3000);
        expect(screen.getByText('正在交接综述材料')).toBeVisible();
        expect(get).toHaveBeenCalledTimes(2);
        await tick(3000);
        expect(screen.getByTestId('location').textContent).toContain('review-chat');
    });
    it('restores review progress without a URL flag and preserves manual navigation', async () => {
        const completed = { ...summary, kind: 'expansion', goal: 'review', expansion_id: 'r', status: 'completed', ready_count: 1 };
        get.mockResolvedValueOnce({ data: completed }).mockResolvedValue({ data: { ...completed, next_conversation_id: 'review-chat' } });
        render(<MemoryRouter><Page conversation="reopened-chat" /></MemoryRouter>);
        await tick();
        expect(screen.getByText('论文综述 · 资料准备')).toBeVisible();
        expect(screen.getByText('还需要补充可用全文')).toBeVisible();
        const flow = within(screen.getByRole('region', { name: '综述流程' }));
        for (const stage of ['确认论文与主题', '论文扩展', '生成综述']) expect(flow.getByText(stage)).toBeVisible();
        await tick(3000);
        expect(screen.getByTestId('location')).toHaveTextContent(/^\/$/);
        fireEvent.click(screen.getByRole('button', { name: '查看论文综述' }));
        expect(screen.getByTestId('location')).toHaveTextContent('review-chat');
    });

    it('shows material handoff in a review chat without claiming generation', async () => {
        get.mockResolvedValue({ data: { ...summary, kind: 'review' } });
        render(<MemoryRouter><Page conversation="review-chat" /></MemoryRouter>);
        await tick();
        expect(screen.getByRole('region', { name: '综述流程' })).toBeVisible();
        expect(screen.getByText('已接收本次确认的论文、主题与补充要求。')).toBeVisible();
        expect(screen.queryByText('论文综述已生成')).not.toBeInTheDocument();
    });

    it('polls running expansions and stops after completion', async () => {
        get.mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'running' } })
            .mockResolvedValue({ data: { ...summary, kind: 'expansion', status: 'completed' } });
        render(<MemoryRouter><Page conversation="expand-chat" /></MemoryRouter>);
        await tick();
        await tick(3000);
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(2);
        expect(screen.queryByRole('region', { name: '综述流程' })).not.toBeInTheDocument();
    });

    it('reads the final count on workflow completion without waiting for the scheduled poll', async () => {
        get.mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'running' } })
            .mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'completed', paper_count: 4 } });
        const view = render(<MemoryRouter><Page conversation="expand" /></MemoryRouter>);
        await tick();
        view.rerender(<MemoryRouter><Page conversation="expand" completed /></MemoryRouter>);
        await tick();
        expect(screen.getByText('论文拓展已完成，共找到 4 篇相关文献')).toBeVisible();
        await tick(3000);
        expect(get).toHaveBeenCalledTimes(2);
    });

    it('refetches once if an in-flight running summary arrives after the completion signal', async () => {
        let resolveRunning!: (value: { data: typeof summary }) => void;
        get.mockImplementationOnce(() => new Promise(resolve => { resolveRunning = resolve; }))
            .mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'completed', paper_count: 7 } });
        const view = render(<MemoryRouter><Page conversation="slow" /></MemoryRouter>);
        view.rerender(<MemoryRouter><Page conversation="slow" completed /></MemoryRouter>);
        expect(get).toHaveBeenCalledTimes(1);
        await act(async () => { resolveRunning({ data: { ...summary, kind: 'expansion', status: 'running' } }); });
        expect(screen.getByText('论文拓展已完成，共找到 7 篇相关文献')).toBeVisible();
        expect(get).toHaveBeenCalledTimes(2);
    });

    it('reuses the in-flight completed summary when opening history', async () => {
        get.mockResolvedValue({ data: { ...summary, kind: 'expansion', status: 'completed', paper_count: 2 } });
        render(<MemoryRouter><Page conversation="history" completed /></MemoryRouter>);
        await tick();
        expect(screen.getByText('论文拓展已完成，共找到 2 篇相关文献')).toBeVisible();
        expect(get).toHaveBeenCalledTimes(1);
    });

    it('refreshes a failed expansion through retry and completion without focus or navigation', async () => {
        get.mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'failed' } })
            .mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', status: 'running' } })
            .mockResolvedValue({ data: { ...summary, kind: 'expansion', status: 'completed' } });
        render(<MemoryRouter><Page conversation="retry-chat" /></MemoryRouter>);
        await tick();
        expect(screen.getByText('自动扩展 · 失败')).toBeVisible();
        await tick(3000);
        expect(screen.getByText('自动扩展 · 进行中')).toBeVisible();
        await tick(3000);
        expect(screen.getByText('论文拓展已完成，共找到 0 篇相关文献')).toBeVisible();
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(3);
    });

    it('opens the completed result for the displayed conversation without launching another task', async () => {
        get.mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', expansion_id: 'first', status: 'completed', paper_count: 7 } })
            .mockResolvedValueOnce({ data: { ...summary, kind: 'expansion', expansion_id: 'second', status: 'completed', paper_count: 3 } });
        const view = render(<MemoryRouter><Page conversation="old" /></MemoryRouter>);
        await tick();
        expect(screen.getByText('论文拓展已完成，共找到 7 篇相关文献')).toBeVisible();
        expect(within(screen.getByRole('banner')).queryByRole('button')).toBeNull();
        fireEvent.click(within(screen.getByRole('contentinfo')).getByRole('link', { name: '查看扩展成果' }));
        expect(screen.getByTestId('location')).toHaveTextContent('/lib/knowledge/detail/papers?expansion_id=first');
        view.rerender(<MemoryRouter><Page conversation="new" /></MemoryRouter>);
        await tick();
        expect(screen.getByText('论文拓展已完成，共找到 3 篇相关文献')).toBeVisible();
        fireEvent.click(screen.getByRole('link', { name: '查看扩展成果' }));
        expect(screen.getByTestId('location')).toHaveTextContent('expansion_id=second');
        expect(get).toHaveBeenCalledTimes(2);
    });

    it('stops refreshing an unresolved failed expansion when the banner unmounts', async () => {
        get.mockResolvedValue({ data: { ...summary, kind: 'expansion', status: 'failed' } });
        const view = render(<MemoryRouter><Page conversation="failed-chat" /></MemoryRouter>);
        await tick();
        await tick(3000);
        expect(get).toHaveBeenCalledTimes(2);
        view.unmount();
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(2);
    });

    it('does not repeatedly request an inaccessible or ordinary Chat', async () => {
        get.mockRejectedValue({ isAxiosError: true, response: { status: 404 } });
        render(<MemoryRouter><Page conversation="ordinary-chat" /></MemoryRouter>);
        await tick();
        await tick(9000);
        expect(get).toHaveBeenCalledTimes(1);
    });
});
