import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import FeaturedCapabilityMenu from './FeaturedCapabilityMenu';
import { useFeaturedSelectionStore } from '@/modules/chat/store/featuredSelection';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { useState } from 'react';
import { enableBuiltinSkill } from '@/modules/memory/skillApi';
import i18n from '@/i18n';
import { setupAntdStaticCleanup } from '@/test/antdStatic';

setupAntdStaticCleanup();

const list = vi.hoisted(() => vi.fn());
vi.mock('@/modules/showcase/api', () => ({ listShowcaseCases: list }));
vi.mock('@/modules/memory/skillApi', () => ({ enableBuiltinSkill: vi.fn() }));
vi.mock('react-i18next', async (importOriginal) => ({
  ...await importOriginal<typeof import('react-i18next')>(),
  useTranslation: () => ({ t: (key: string) => key }),
}));

function LocationProbe() {
  const location = useLocation();
  return <output>{location.pathname}{location.search}</output>;
}

describe('featured capability two-level menu', () => {
  beforeEach(() => { useFeaturedSelectionStore.setState({ selections: {} }); });
  it('reopens failed skill download details after the toast expires and the selector is reopened without reinstalling', async () => {
    await i18n.changeLanguage('zh-CN');
    vi.mocked(enableBuiltinSkill).mockReset().mockRejectedValue({ response: { status: 502, data: { code: 2003147, data: { source_failures: [
      { source: 'origin', reason: 'unreachable' },
      { source: 'modelscope', reason: 'missing' },
      { source: 'hugging_face', reason: 'invalid_package' },
    ] } } } });
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    list.mockResolvedValue({ cases: [{ id: 'writer', title: 'Writer', type: 'chat', builtin_skill_uid: 'bsk-writer', featured: true, tasks: [] }] });
    useFeaturedSelectionStore.getState().setSelection('failed-skill', { caseId: 'writer' });
    const props = { selectionKey: 'failed-skill', onOpenChange: vi.fn(), disabled: false, runInBackground: false, onBindingChange: vi.fn(), onPromptChange: vi.fn() };
    try {
      const { rerender } = render(<FeaturedCapabilityMenu {...props} open />);
      await screen.findByRole('button', { name: 'admin.memoryBuiltinSkillDownloadDetails' });
      vi.useFakeTimers();
      act(() => vi.advanceTimersByTime(9000));
      vi.useRealTimers();
      for (let attempt = 0; attempt < 2; attempt += 1) {
        fireEvent.click(screen.getByRole('button', { name: 'admin.memoryBuiltinSkillDownloadDetails' }));
        const dialog = within(await screen.findByRole('dialog'));
        expect(dialog.getAllByRole('listitem').map(item => item.textContent)).toEqual([
          '原下载源：无法连接下载源', 'ModelScope：安装包不存在', 'Hugging Face：安装包校验不通过',
        ]);
        fireEvent.click(dialog.getByRole('button', { name: /关\s*闭/ }));
        await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
        rerender(<FeaturedCapabilityMenu {...props} open={false} />);
        rerender(<FeaturedCapabilityMenu {...props} open />);
      }
      expect(enableBuiltinSkill).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
      consoleError.mockRestore();
    }
  });

  it('keeps one entry and selects a function inside the same menu', async () => {
    const onChange = vi.fn();
    const onOpenChange = vi.fn();
    const controls = {
      skill: { value: 'case-a', selectedLabel: 'Writer', options: [{ value: 'case-a', label: 'Writer' }], ariaLabel: 'capability', heading: 'capabilities', disabled: false, onChange: vi.fn() },
      task: { options: [{ value: 'polish', label: 'Polish document' }], ariaLabel: 'function', heading: 'functions', disabled: false, onChange },
    };
    render(<FeaturedCapabilityMenu selectionKey='new' controls={controls} open onOpenChange={onOpenChange} disabled={false}
      runInBackground onBindingChange={vi.fn()} onPromptChange={vi.fn()} />);
    expect(screen.getAllByRole('button', { name: 'chat.featuredCapabilities' })).toHaveLength(1);
    fireEvent.click(screen.getByRole('option', { name: 'Writer' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Polish document' }));
    expect(onChange).toHaveBeenCalledWith('polish');
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(useFeaturedSelectionStore.getState().selections.new).toEqual({ caseId: 'case-a', taskId: 'polish' });
  });

  it('opens the active writing case task choices without resetting the selected example', async () => {
    const onChange = vi.fn();
    const onTaskChange = vi.fn();
    const controls = {
      showTasksOnOpen: true,
      skill: { value: 'writer', selectedLabel: 'Writer', options: [{ value: 'writer', label: 'Writer' }], ariaLabel: 'capability', heading: 'capabilities', disabled: false, onChange },
      task: { value: 'outline', options: [{ value: '__full_capability__', label: 'Full capability' }, { value: 'outline', label: 'Outline example' }], ariaLabel: 'task', heading: 'Tasks', disabled: false, onChange: onTaskChange },
    };
    function Menu() {
      const [open, setOpen] = useState(false);
      return <FeaturedCapabilityMenu selectionKey='new' controls={controls} open={open} onOpenChange={setOpen} disabled={false}
        runInBackground onBindingChange={vi.fn()} onPromptChange={vi.fn()} />;
    }
    render(<Menu />);
    fireEvent.click(screen.getByRole('button', { name: 'chat.featuredCapabilities' }));
    expect(await screen.findByRole('option', { name: 'Outline example', selected: true })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'chat.featuredBack' }));
    fireEvent.click(screen.getByRole('option', { name: 'Writer' }));
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('option', { name: 'Full capability' }));
    expect(onTaskChange).toHaveBeenCalledWith('__full_capability__');
  });

  it('restores a conversation selection and binds its workflow before sending', async () => {
    list.mockResolvedValue({ cases: [{ id: 'ppt', title: 'PPT', type: 'workflow', featured: true, workflow_ref: 'builtin:ppt', tasks: [] }] });
    useFeaturedSelectionStore.getState().setSelection('conversation-1', { caseId: 'ppt' });
    const binding = vi.fn();
    render(<FeaturedCapabilityMenu selectionKey='conversation-1' open={false} onOpenChange={vi.fn()} disabled={false}
      runInBackground onBindingChange={binding} onPromptChange={vi.fn()} />);
    await waitFor(() => expect(binding).toHaveBeenLastCalledWith([expect.objectContaining({ resource_id: 'builtin:ppt' })], false));
    expect(screen.getByRole('button', { name: 'chat.featuredCapabilities' })).toHaveAttribute('title', 'PPT');
  });

  it('never restores the old binding after clearing a selected capability', async () => {
    list.mockResolvedValue({ cases: [{ id: 'ppt', title: 'PPT', type: 'workflow', featured: true, workflow_ref: 'builtin:ppt', tasks: [] }] });
    useFeaturedSelectionStore.getState().setSelection('clear-case', { caseId: 'ppt' });
    const binding = vi.fn();
    render(<FeaturedCapabilityMenu selectionKey='clear-case' open onOpenChange={vi.fn()} disabled={false}
      runInBackground onBindingChange={binding} onPromptChange={vi.fn()} />);
    await waitFor(() => expect(binding).toHaveBeenLastCalledWith([expect.objectContaining({ resource_id: 'builtin:ppt' })], false));
    const before = binding.mock.calls.length;
    fireEvent.click(screen.getByRole('button', { name: 'showcase.clearCase' }));
    expect(binding.mock.calls.slice(before).every(([mentions]) => mentions.length === 0)).toBe(true);
  });

  it.each([false, true])('opens paper reading directly from the conversation selector, work=%s', async (runInBackground) => {
    list.mockResolvedValue({ cases: [{ id: 'paper-reading', title: '论文阅读', type: 'page', page_action: 'open_paper_library', featured: true, featured_order: 1, tasks: [] }] });
    const onOpenChange = vi.fn();
    const onPromptChange = vi.fn();
    render(<MemoryRouter><FeaturedCapabilityMenu selectionKey='reading' open onOpenChange={onOpenChange} disabled={false}
      runInBackground={runInBackground} onBindingChange={vi.fn()} onPromptChange={onPromptChange} /><LocationProbe /></MemoryRouter>);
    fireEvent.click(await screen.findByRole('option', { name: '论文阅读' }));
    expect(screen.getByText('/lib/knowledge/list?scene=academic_papers')).toBeInTheDocument();
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(useFeaturedSelectionStore.getState().selections.reading).toBeUndefined();
    expect(onPromptChange).not.toHaveBeenCalled();
  });

  it('opens the controlled page option without changing the selected capability', () => {
    const onChange = vi.fn();
    const onPromptChange = vi.fn();
    render(<MemoryRouter><FeaturedCapabilityMenu selectionKey='new' open onOpenChange={vi.fn()} disabled={false}
      controls={{ skill: { value: 'writer', options: [{ value: 'paper-reading', label: '论文阅读', pageAction: 'open_paper_library' }], ariaLabel: 'capability', heading: 'capabilities', disabled: false, onChange } }}
      runInBackground onBindingChange={vi.fn()} onPromptChange={onPromptChange} /><LocationProbe /></MemoryRouter>);
    fireEvent.click(screen.getByRole('option', { name: '论文阅读' }));
    expect(screen.getByText('/lib/knowledge/list?scene=academic_papers')).toBeInTheDocument();
    expect(useFeaturedSelectionStore.getState().selections.new).toEqual({ caseId: 'writer' });
    expect(onChange).not.toHaveBeenCalled();
    expect(onPromptChange).not.toHaveBeenCalled();
  });

  it('shows topic explainer only in normal chat selector and opens its dedicated entry', async () => {
    list.mockResolvedValue({
      cases: [
        { id: 'paper-reading', title: '论文阅读', type: 'page', page_action: 'open_paper_library', featured: true, featured_order: 1, tasks: [] },
        { id: 'topic-explainer', title: '知识讲解', type: 'page', page_action: 'open_topic_explainer', featured: true, featured_order: 2, tasks: [] },
      ],
    });
    const onOpenChange = vi.fn();
    const onPromptChange = vi.fn();
    const view = render(
      <MemoryRouter>
        <FeaturedCapabilityMenu selectionKey='chat-only' open onOpenChange={onOpenChange} disabled={false}
          runInBackground={false} onBindingChange={vi.fn()} onPromptChange={onPromptChange} />
        <LocationProbe />
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByRole('option', { name: '知识讲解' }));
    expect(screen.getByText('/agent/chat/home?agent_profile=topic_explainer')).toBeInTheDocument();
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(onPromptChange).not.toHaveBeenCalled();

    view.rerender(
      <MemoryRouter>
        <FeaturedCapabilityMenu selectionKey='work-only' open onOpenChange={vi.fn()} disabled={false}
          runInBackground onBindingChange={vi.fn()} onPromptChange={vi.fn()} />
        <LocationProbe />
      </MemoryRouter>,
    );
    expect(await screen.findByRole('option', { name: '论文阅读' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: '知识讲解' })).not.toBeInTheDocument();
  });
});
