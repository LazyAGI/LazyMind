import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { version as projectVersion } from '../../../project-version.json';
import UserAgreementPage from './index';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it.each([
  [undefined, projectVersion.split(/[-+]/, 1)[0]],
  ['0.7.81', '0.7.81'],
  ['0.7.4-rc.1', '0.7.4'],
])('shows the same public version in the heading and agreement for install %s', async (installed, expected) => {
  vi.stubGlobal('lazymindDesktop', installed ? { appVersion: async () => installed } : undefined);
  vi.stubEnv('VITE_APP_VERSION', undefined);
  render(<MemoryRouter><UserAgreementPage /></MemoryRouter>);

  const article = await screen.findByRole('article');
  const label = `v${expected}`;
  expect(screen.getByRole('main').querySelector('p')).toHaveTextContent(label);
  expect(article.textContent?.split(label)).toHaveLength(3);
  expect(article.textContent).not.toContain('{{USER_AGREEMENT_VERSION}}');
});
