import agreementZhCN from '@/legal/user-agreement.zh-CN.md?raw';
import agreementEnUS from '@/legal/user-agreement.en-US.md?raw';

export function getUserAgreementMarkdown(language: string, version: string): string {
  const normalized = (language || '').toLowerCase();
  const agreement = normalized.startsWith('en') ? agreementEnUS : agreementZhCN;
  return agreement.trim().replaceAll('{{USER_AGREEMENT_VERSION}}', version);
}
