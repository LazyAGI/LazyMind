import { useContext, useEffect, useRef, useState } from 'react';
import { ArrowRightOutlined, CheckCircleOutlined } from '@ant-design/icons';
import './ChatBanner.scss';
import { Alert, Button, Space } from 'antd';
import { isAxiosError } from 'axios';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { axiosInstance, BASE_URL } from '@/components/request';
import { getChatConversationPath, CHAT_CONVERSATION_LIST_REFRESH_EVENT } from '@/modules/chat/constants/chat';
import type { AcademicChatSummary } from '@/api/generated/core-client';
import ReviewFlow from './ReviewFlow';
import { AcademicSummaryContext } from './academicSummaryContext';

export function useAcademicChatSummary(conversation: string, workflowCompleted = false) {
    const navigate = useNavigate();
    const { search } = useLocation();
    const [loaded, setLoaded] = useState<{ conversation: string; summary: AcademicChatSummary }>();
    const context = loaded?.conversation === conversation ? loaded.summary : undefined;
    const refreshOnCompletion = useRef<() => void>();
    const auto = new URLSearchParams(search).get('paper_auto_review') === '1';
    useEffect(() => {
        if (!conversation)
            return;
        const controller = new AbortController();
        let active = true;
        let pending = false;
        let lastStatus: string | undefined;
        let completionPending = false;
        let timer: number | undefined;
        const schedule = () => {
            window.clearTimeout(timer);
            timer = window.setTimeout(() => void refresh(), 3000);
        };
        const refresh = async () => {
            if (!active || pending)
                return;
            window.clearTimeout(timer);
            pending = true;
            try {
                const res = await axiosInstance.get(`${BASE_URL}/api/core/academic/chat-context`, { params: { conversation_id: conversation, view: 'summary' }, signal: controller.signal, silentError: true } as never);
                if (!active)
                    return;
                const next: AcademicChatSummary = res.data.data || res.data;
                lastStatus = next.status;
                setLoaded({ conversation, summary: next });
                const awaitingFulltext = (next.processing_count ?? 0) > 0;
                const awaitingReview = next.goal === 'review' && next.research_complete !== false;
                if (next.kind === 'expansion' && !next.next_conversation_id && (
                    !['completed', 'canceled'].includes(next.status) || (next.status === 'completed' && (awaitingFulltext || awaitingReview))
                ))
                    schedule();
            }
            catch (error) {
                if (active && !(isAxiosError(error) && [403, 404].includes(error.response?.status || 0)))
                    schedule();
            }
            finally {
                pending = false;
                const followUp = active && completionPending && lastStatus !== 'completed';
                completionPending = false;
                if (followUp) void refresh();
            }
        };
        const onFocus = () => void refresh();
        refreshOnCompletion.current = () => {
            if (lastStatus === 'completed') return;
            if (pending) completionPending = true;
            else void refresh();
        };
        setLoaded(undefined);
        void refresh();
        window.addEventListener('focus', onFocus);
        return () => {
            active = false;
            controller.abort();
            refreshOnCompletion.current = undefined;
            window.clearTimeout(timer);
            window.removeEventListener('focus', onFocus);
        };
    }, [conversation]);
    useEffect(() => {
        if (workflowCompleted) refreshOnCompletion.current?.();
    }, [conversation, workflowCompleted]);
    useEffect(() => {
        if (auto && context?.goal === 'review' && context.next_conversation_id) {
            window.dispatchEvent(new Event(CHAT_CONVERSATION_LIST_REFRESH_EVENT));
            navigate(getChatConversationPath(context.next_conversation_id), { replace: true });
        }
    }, [auto, context?.goal, context?.next_conversation_id, navigate]);
    return context;
}

// Warm the destination on navigation intent. Paper data is still read under the active account.
function preloadResultsPage() {
    void import('@/modules/knowledge/pages/detail').catch(() => {});
}

export default function AcademicChatBanner({ placement = 'header' }: { placement?: 'header' | 'footer' }) {
    const context = useContext(AcademicSummaryContext);
    const { t } = useTranslation();
    const navigate = useNavigate();
    if (!context)
        return null;
    const review = context.goal === 'review' || context.kind === 'review';
    const resultUrl = context.dataset_id && context.expansion_id
        ? `/lib/knowledge/detail/${encodeURIComponent(context.dataset_id)}?expansion_id=${encodeURIComponent(context.expansion_id)}`
        : undefined;
    const completedExpansion = !review && context.kind === 'expansion' && context.status === 'completed';
    if (placement === 'footer') {
        if (!completedExpansion) return null;
        return <div className="paper-chat-result">
            <span className="paper-chat-result__message" role="status">
                <CheckCircleOutlined className="paper-chat-result__icon" aria-hidden="true" />
                {t('paperTasks.expansionCompleted', { count: context.paper_count ?? 0 })}
            </span>
            {resultUrl && <Link className="paper-chat-result__link" to={resultUrl} onPointerEnter={preloadResultsPage} onFocus={preloadResultsPage}>
                {t('paperTasks.viewResult')}<ArrowRightOutlined aria-hidden="true" />
            </Link>}
        </div>;
    }
    if (completedExpansion) return null;
    const actions = <Space wrap>
        {resultUrl && ((review && context.kind === 'expansion') || context.source_available) && <Button size="small" onClick={() => navigate(resultUrl)}>{t(review ? 'paperTasks.reviewFlow.viewMaterials' : 'paperTasks.viewResult')}</Button>}
        {context.kind !== 'review' && context.source_conversation_id && <Button size="small" onClick={() => navigate(getChatConversationPath(context.source_conversation_id!))}>{t('paperTasks.returnExpansion')}</Button>}
        {context.next_conversation_id && <Button type="primary" size="small" onClick={() => navigate(getChatConversationPath(context.next_conversation_id!))}>{t('paperTasks.viewReview')}</Button>}
    </Space>;
    if (review) return <div>
        <strong>{t(context.kind === 'review' ? 'paperTasks.task.review' : 'paperTasks.reviewFlow.preparationTitle')}</strong>
        <ReviewFlow status={context.status} reviewStarted={context.kind === 'review' || !!context.next_conversation_id}
            readyCount={context.ready_count} processingCount={context.processing_count} researchIncomplete={context.research_complete === false}>
            {actions}
        </ReviewFlow>
    </div>;
    return <Alert style={{ marginBottom: 8 }} type="info" message={<Space wrap>
        <span>{t(`paperTasks.task.${context.kind}`, { defaultValue: t('paperTasks.resultTitle') })}{context.kind === 'expansion' && ` · ${t(`paperTasks.status.${context.status || 'running'}`)}`}</span>
        {actions}
    </Space>} />;
}
