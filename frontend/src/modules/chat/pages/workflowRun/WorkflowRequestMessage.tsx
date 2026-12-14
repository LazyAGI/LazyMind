import { CopyOutlined } from '@ant-design/icons';
import { Button, Tooltip, message } from 'antd';
import { formatAgentQuestionReply } from "../../utils/agentQuestionReply";
import { workflowRequestText } from '../../utils/workflowRequestText';
import dayjs from 'dayjs';
import { useTranslation } from 'react-i18next';
import { IdentityAvatar } from '@/modules/identityAvatar';
import type { WorkflowSession } from '@/modules/chat/store/workflowPanel';
import '@/modules/chat/components/newChatContainer/index.scss';

export { workflowRequestText as requestText };

/** Read-only original request using the same bubble, avatar and toolbar as chat. */
export default function WorkflowRequestMessage({ session, fallback }: { session: WorkflowSession; fallback?: string }) {
  const { t } = useTranslation();
  const text = workflowRequestText(session.intent_context, fallback);
  if (!text) return null;
  const time = session.created_at ? dayjs(session.created_at) : undefined;
  return <div className='workflow-request-message chat-chat-container'>
    <div className='chat-box'><div className='chat-item'><div className='user-message-row'>
      {time?.isValid() && <time className='chat-time' dateTime={session.created_at}>{time.format('MM/DD HH:mm')}</time>}
      <div className='user-wrap'>
        <div className='chat-user-bubble-row'>
          <div className='chat-user'><div className='chat-user-mention-text'>{formatAgentQuestionReply(text) ?? text}</div></div>
          <IdentityAvatar className='chat-user-avatar' kind='profile' size={32} />
        </div>
        <div className='chat-user-toolbar'><Tooltip title={t('chat.copy')}>
          <Button type='text' size='small' aria-label={t('chat.copy')} icon={<CopyOutlined />}
            onClick={() => { void navigator.clipboard.writeText(text).catch(error => message.error(String(error))); }} />
        </Tooltip></div>
      </div>
    </div></div></div>
  </div>;
}
