import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ValidationPanel from './index';
import type { ValidationError } from '../core/validator';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, values?: { count?: number; node?: string }) =>
    `${key}${values?.count !== undefined ? `:${values.count}` : values?.node ? `:${values.node}` : ''}` }),
}));
afterEach(cleanup);

const warning: ValidationError = { code: 'W_SCENARIO_STEP_MISSING', severity: 'warning', message: 'Missing documentation', nodeId: 'write' };
const error: ValidationError = { code: 'E_NODE_INVALID', severity: 'error', message: 'Invalid node', nodeId: 'write' };

describe('validation diagnostic severity', () => {
  it('shows a locatable warning without presenting an error', () => {
    const select = vi.fn();
    render(<ValidationPanel errors={[warning]} onSelectNode={select} />);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveClass('validation-panel--warning');
    expect(screen.getByText('selfEvolutionRun.validationPanelWarningCount:1')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button'));
    expect(select).toHaveBeenCalledWith('write');
  });

  it('counts errors and warnings separately and keeps errors blocking in mixed results', () => {
    const view = render(<ValidationPanel errors={[warning, error]} />);
    expect(screen.getByRole('alert')).not.toHaveClass('validation-panel--warning');
    expect(screen.getByText('selfEvolutionRun.validationPanelErrorCount:1 · selfEvolutionRun.validationPanelWarningCount:1')).toBeInTheDocument();
    expect(view.container.querySelectorAll('.validation-panel-item--warning')).toHaveLength(1);
  });

  it('preserves local errors without an explicit severity and hides empty results', () => {
    const view = render(<ValidationPanel errors={[{ ...error, severity: undefined }]} />);
    expect(screen.getByRole('alert')).toBeInTheDocument();
    expect(screen.getByText('selfEvolutionRun.validationPanelErrorCount:1')).toBeInTheDocument();
    view.rerender(<ValidationPanel errors={[]} />);
    expect(view.container).toBeEmptyDOMElement();
  });
});
