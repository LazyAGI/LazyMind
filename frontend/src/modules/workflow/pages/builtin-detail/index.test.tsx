import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { useTranslation } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { axiosInstance } from '@/components/request';
import i18n from '@/i18n';
import { MemoryManagementContext } from '@/modules/memory/context';
import SkillManagementSection from '@/modules/memory/components/SkillManagementSection';
import BuiltinWorkflowDetailPage from './index';

vi.mock(import('@/runtime/localSession'), async (importOriginal) => ({
  ...await importOriginal(),
  isLocalSessionEnabled: () => false,
}));

vi.mock('../../components/StateGraphEditor', () => ({
  default: ({ workflowName }: { workflowName: React.ReactNode }) => <header>{workflowName}</header>,
}));

const names = [
  { id: 'ppt-workflow', zh: 'AI PPT 规划与生成', en: 'AI presentation planner' },
  { id: 'image-workflow-v2', zh: '创意图片与表情包生成', en: 'Creative images and meme generation' },
  { id: 'writer-workflow', zh: 'AI 写作', en: 'AI Writer' },
  { id: 'image-workflow', zh: 'AI 图片生成', en: 'AI Image Generation' },
];

const originalAdapter = axiosInstance.defaults.adapter;
const originalLanguage = i18n.language;

afterEach(async () => {
  cleanup();
  axiosInstance.defaults.adapter = originalAdapter;
  await i18n.changeLanguage(originalLanguage);
});

function ManagementList() {
  const { t } = useTranslation();
  return (
    <MemoryManagementContext.Provider value={{ t, skillView: 'workflows', skillAssets: [], builtinSkillEnableLoading: new Set() }}>
      <SkillManagementSection />
    </MemoryManagementContext.Provider>
  );
}

it('reloads catalog names in the management list and the selected built-in detail when language changes', async () => {
  axiosInstance.defaults.adapter = async config => {
    const path = new URL(config.url!, 'http://localhost').pathname;
    const language = config.headers.get('Accept-Language');
    expect(['en-US', 'zh-CN']).toContain(language);
    const workflows = names.map(({ id, zh, en }) => ({ id, name: language === 'zh-CN' ? zh : en, steps: [] }));
    let data;
    if (path === '/api/core/workflows') data = { workflows };
    else if (path === '/api/core/workflow-drafts') data = { data: { records: [], total: 0 } };
    else if (path === '/api/core/chat/settings/workflows') data = { data: { workflows: [] } };
    else if (path === '/api/core/cloud/session') data = { data: { configured: false, state: 'signed_out', reachability: 'unknown' } };
    else if (path === '/api/core/skill-organize/tasks') data = { data: { items: [] } };
    else data = workflows.find(workflow => path === `/api/core/workflows/${workflow.id}`);
    expect(data).toBeDefined();
    return { status: 200, statusText: 'OK', headers: {}, config, data };
  };

  await i18n.changeLanguage('en-US');
  render(
    <MemoryRouter initialEntries={['/memory-management/skills?skillView=workflows']}>
      <Routes>
        <Route path="/memory-management/skills" element={<ManagementList />} />
        <Route path="/memory-management/workflows/builtin/:workflowId" element={<BuiltinWorkflowDetailPage />} />
      </Routes>
    </MemoryRouter>,
  );
  for (const { en } of names) expect(await screen.findByText(en, { selector: 'button' })).toBeVisible();

  await act(async () => { await i18n.changeLanguage('zh-CN'); });
  for (const { id, zh } of names) {
    const button = await screen.findByText(zh, { selector: 'button' });
    expect(within(button.closest('tr')!).getByText(id)).toBeVisible();
  }
  const imageV2 = names[1];
  const placeholder = i18n.t('admin.memoryWorkflowSearchPlaceholder');
  fireEvent.click(screen.getByRole('button', { name: placeholder }));
  const search = screen.getByPlaceholderText(placeholder);
  fireEvent.change(search, { target: { value: imageV2.zh } });
  fireEvent.keyDown(search, { key: 'Enter', code: 'Enter' });
  expect(screen.queryByText('AI 图片生成', { selector: 'button' })).not.toBeInTheDocument();
  const row = screen.getByText(imageV2.zh, { selector: 'button' }).closest('tr')!;
  fireEvent.click(within(row).getByRole('button', { name: i18n.t('admin.memoryWorkflowActionView') }));
  expect(within(await screen.findByRole('banner')).getByText(imageV2.zh)).toBeVisible();
  await act(async () => { await i18n.changeLanguage('en-US'); });
  expect(await screen.findByText(imageV2.en)).toBeVisible();
});
