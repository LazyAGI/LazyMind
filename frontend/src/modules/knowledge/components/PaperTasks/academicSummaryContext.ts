import { createContext } from 'react';
import type { AcademicChatSummary } from '@/api/generated/core-client';

export const AcademicSummaryContext = createContext<AcademicChatSummary | undefined>(undefined);
