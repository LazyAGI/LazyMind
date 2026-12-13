import { createContext } from "react";

export type PaperCitation = { page: number } | { quote: string };
export const PaperCitationNavigation = createContext<((target: PaperCitation) => void) | undefined>(undefined);

export function parsePaperCitation(href: string): PaperCitation | undefined {
  const page = /^#paper-page-([1-9]\d{0,5})$/.exec(href);
  if (page) return { page: Number(page[1]) };
  if (!href.startsWith("#paper-quote-") || href.length > 12000) return;
  try {
    const quote = decodeURIComponent(href.slice("#paper-quote-".length)).trim();
    if (quote && quote.length <= 1500) return { quote };
  } catch {
    // A streaming answer may still be writing a percent-encoded character.
  }
}
