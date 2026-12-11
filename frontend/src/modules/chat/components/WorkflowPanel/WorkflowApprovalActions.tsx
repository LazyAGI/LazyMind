import { useState } from 'react';
import { Modal, type ModalProps } from 'antd';
import { useTranslation } from 'react-i18next';

type WorkflowApprovalSkipScope = 'session' | 'following';
export type WorkflowApprovalScope = 'step' | WorkflowApprovalSkipScope;

export function PaperApprovalSkipDialog({ disabled, ...modalProps }:
  Pick<ModalProps, 'open' | 'onOk' | 'onCancel'> & { disabled: boolean }) {
  const { t } = useTranslation();
  return <Modal {...modalProps} centered width={420}
    title={t('chat.paperSkipApprovalsTitle')}
    okText={t('common.confirm')} cancelText={t('common.cancel')}
    okButtonProps={{ disabled, autoInsertSpace: false }}
    cancelButtonProps={{ autoInsertSpace: false }}
    footer={(_, { OkBtn, CancelBtn }) => <><OkBtn /><CancelBtn /></>}
  >
    <p>{t('chat.paperSkipApprovalsDescription')}</p>
  </Modal>;
}

// Hosts share approval choices; each adapter owns persistence and continuation.
export function WorkflowApprovalActions({ disabled, confirmApprovalSkip, onContinue }: {
  disabled: boolean;
  confirmApprovalSkip: boolean;
  onContinue(scope?: WorkflowApprovalScope): void;
}) {
  const { t } = useTranslation();
  const [pendingSkipScope, setPendingSkipScope] = useState<WorkflowApprovalSkipScope | null>(null);

  function requestSkip(scope: WorkflowApprovalSkipScope) {
    if (confirmApprovalSkip) setPendingSkipScope(scope);
    else onContinue(scope);
  }
  return (
      <div className='workflow-panel__approval-bar' role='group' aria-label={t('chat.workflowApprovalActions')}>
        <span className='workflow-panel__approval-label'>{t('chat.workflowApprovalRequired')}</span>
        <button
          type='button'
          className='workflow-panel__action-btn workflow-panel__action-btn--primary'
          disabled={disabled}
          aria-disabled={disabled}
          onClick={() => onContinue()}
        >
          {t('chat.workflowContinueExecution')}
        </button>
        <button
          type='button'
          className='workflow-panel__action-btn workflow-panel__action-btn--secondary'
          disabled={disabled}
          aria-disabled={disabled}
          onClick={() => requestSkip('session')}
          title={t('chat.workflowSkipThisApprovalHint')}
        >
          {t('chat.workflowSkipThisApproval')}
        </button>
        <button
          type='button'
          className='workflow-panel__action-btn workflow-panel__action-btn--secondary'
          disabled={disabled}
          aria-disabled={disabled}
          onClick={() => requestSkip('following')}
          title={t('chat.workflowSkipFollowingApprovalsHint')}
        >
          {t('chat.workflowSkipFollowingApprovals')}
        </button>
        {confirmApprovalSkip && (
          <PaperApprovalSkipDialog
            open={pendingSkipScope !== null}
            disabled={disabled}
            onOk={() => {
              if (disabled || pendingSkipScope === null) return;
              setPendingSkipScope(null);
              onContinue(pendingSkipScope);
            }}
            onCancel={() => setPendingSkipScope(null)}
          />
        )}
      </div>
  );
}
