import { fireEvent, render, within } from '@testing-library/react';
import type { ReactElement } from 'react';

export function enterMarkdownEditMode(container: HTMLElement) {
  fireEvent.click(within(container).getByRole('button', { name: /^(编辑文本|编辑|Edit text|Edit|chat\.slots\.editText|common\.edit)$/ }));
}

export function renderMarkdownInEditMode(ui: ReactElement) {
  const view = render(ui);
  enterMarkdownEditMode(view.container);
  return view;
}
