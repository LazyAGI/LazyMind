import { useEffect, useId, useState, type ReactNode } from 'react';
import { Alert, List, Tabs, Tooltip } from 'antd';
import { ArrowRightOutlined, BranchesOutlined, ReadOutlined } from '@ant-design/icons';
import dayjs from 'dayjs';
import { useTranslation } from 'react-i18next';
import { useConversationRunningStore } from '@/modules/chat/store/conversationRunning';
import type { Expansion, ReviewRecord } from '../../api/paperWorkflows';
import ReviewRecordStatus from './ReviewRecordStatus';
import PaperTaskStatus from './PaperTaskStatus';
import { paperMaterialPhase } from './paperFlowModel';

const materialBadges = {
    published: { status: 'pending', label: 'recordsListPublished' },
    fulltext: { status: 'running', label: 'reviewFlow.processingFulltext' },
    needFulltext: { status: 'pending', label: 'flowStatus.needFulltext' },
    incompleteResearch: { status: 'pending', label: 'flowStatus.incompleteResearch' },
    waitingHandoff: { status: 'pending', label: 'flowStatus.waitingHandoff' },
} as const;

export default function ResearchRecords({ recent, onRecentChange, expansions, reviews, open, loading, error, statusLabel, onExpansion, onReview }: {
    recent?: ReactNode; onRecentChange?: (visible: boolean) => void;
    expansions: Expansion[]; reviews: ReviewRecord[]; open: boolean; loading: boolean; error: boolean;
    statusLabel: (status: string) => string; onExpansion: (id: string) => void; onReview: (record: ReviewRecord) => void;
}) {
    const { t, i18n } = useTranslation();
    const [filter, setFilter] = useState('all');
    const zh = !i18n?.language?.startsWith('en');
    const qa = filter === 'qa';
    const watcher = useId();
    const ids = reviews.map(review => review.conversation_id).join(',');
    useEffect(() => {
        const store = useConversationRunningStore.getState();
        store.watch(watcher, open && !qa ? ids.split(',').filter(Boolean) : []);
        return () => store.unwatch(watcher);
    }, [watcher, ids, open, qa]);
    const rows = [
        ...expansions.map(record => ({ kind: 'expansion' as const, record })),
        ...reviews.map(record => ({ kind: 'review' as const, record })),
    ].filter(row => filter === 'all' || row.kind === filter).sort((a, b) => {
        const aCreated = Date.parse(a.record.created_at) || 0;
        const bCreated = Date.parse(b.record.created_at) || 0;
        return bCreated - aCreated || a.record.id.localeCompare(b.record.id);
    });
    return <>
        <Tabs activeKey={filter} onChange={(key: string) => { setFilter(key); onRecentChange?.(key === 'qa'); }} items={[
            { key: 'all', label: `${onRecentChange ? (zh ? '全部任务' : 'All tasks') : t('paperTasks.recordsAll')} ${expansions.length + reviews.length}` },
            { key: 'expansion', label: `${t('paperTasks.recordsExpansion')} ${expansions.length}` },
            { key: 'review', label: `${t('paperTasks.task.review')} ${reviews.length}` },
            ...(onRecentChange ? [{ key: 'qa', label: zh ? '近期问答' : 'Recent Q&A' }] : []),
        ]} />
        {qa ? recent : <>
        {error && <Alert type="error" showIcon message={t('paperTasks.recordsLoadFailed')} />}
        <p className="paper-expansion-muted">{t('paperTasks.recordsSort')}</p>
        <List className="paper-expansion-history-list" rowKey={row => `${row.kind}:${row.record.id}`} dataSource={rows} loading={loading}
            locale={{ emptyText: error ? t('paperTasks.recordsLoadFailed') : t('paperTasks.noRecords') }} renderItem={row => {
                const { record } = row;
                const created = dayjs(record.created_at);
                const related = reviews.filter(review => review.expansion_id === record.id).length;
                const phase = row.kind === 'expansion' ? paperMaterialPhase(row.record) : undefined;
                const materialBadge = phase && phase !== 'done' ? materialBadges[phase] : undefined;
                const automaticReviewId = row.kind === 'expansion' && row.record.goal === 'review' ? row.record.auto_review_id : undefined;
                const automaticReview = automaticReviewId ? reviews.find(review => review.id === automaticReviewId) : undefined;
                return <List.Item><button type="button" className="paper-expansion-history-row paper-research-record" aria-label={`${t(row.kind === 'review' ? 'paperTasks.viewReviewRecord' : 'paperTasks.viewResult')}: ${record.title}`}
                    onClick={() => row.kind === 'review' ? onReview(row.record) : onExpansion(record.id)}>
                    <span className="paper-expansion-history-content">
                        <span className="paper-research-record-kind">{row.kind === 'review' ? <ReadOutlined /> : <BranchesOutlined />}{t(row.kind === 'expansion' ? 'paperTasks.recordsExpansion' : 'paperTasks.task.review')}
                            <span className="paper-research-record-status">{row.kind === 'review' ? <ReviewRecordStatus conversationId={record.conversation_id} />
                                : row.record.goal === 'review' && row.record.auto_review_id ? <ReviewRecordStatus conversationId={automaticReview?.conversation_id || ''} />
                                    : <PaperTaskStatus status={materialBadge?.status ?? row.record.status}>
                                    {materialBadge ? t(`paperTasks.${materialBadge.label}`) : statusLabel(row.record.status)}
                                </PaperTaskStatus>}</span>
                        </span>
                        <Tooltip title={record.title} placement="topLeft"><span className="paper-expansion-history-title">{record.title}</span></Tooltip>
                        <span className="paper-expansion-history-meta">{row.kind === 'review' ? <>
                            <span>{t('paperTasks.contentPaperCount', { count: row.record.paper_count })}</span>
                            <span>{t(row.record.expansion_id ? 'paperTasks.recordsFromExpansion' : 'paperTasks.recordsFromLibrary')}</span>
                        </> : <>
                            {row.record.budget_mode && <span>{t(`paperTasks.recordsExpansionDepth.${row.record.budget_mode}`)}</span>}
                            {row.record.status === 'completed' && <span>{t('paperTasks.recordsExpansionCount', { count: new Set(row.record.result?.papers.map(item => item.paper.paper_id) || []).size })}</span>}
                            {related > 0 && <span>{t('paperTasks.recordsRelatedCount', { count: related })}</span>}
                        </>}</span>
                        {row.kind === 'review' && row.record.expansion_id && <span className="paper-expansion-muted">{t('paperTasks.recordsSource', { title: row.record.source_title || t('paperTasks.recordsSourceUnavailable') })}</span>}
                        {created.isValid() && <time className="paper-expansion-muted" dateTime={record.created_at}>{created.format('MM-DD HH:mm')}</time>}
                    </span>
                    <span className="paper-expansion-history-view" aria-hidden>{t('common.view')}<ArrowRightOutlined /></span>
                </button></List.Item>;
            }} />
        </>}
    </>;
}
