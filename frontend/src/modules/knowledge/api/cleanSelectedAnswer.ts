import { splitModelOutputContent } from "@/modules/chat/utils/thinking";

// The transport also carries previews, tool input and raw search results.
// Only render answer text, both during streaming and on transcript replay.
export function cleanSelectedAnswer(raw: string) {
  const { content } = splitModelOutputContent(raw);
  // A punctuation-final emphasis followed immediately by Han text is not
  // a closing delimiter in CommonMark. Keep code spans and fences literal.
  return content.replace(/(`+)[\s\S]*?\1|\*\*([^*\n]+[。！？，；：、）])\*\*(?=\p{Script=Han})/gu,
    (match, code) => code ? match : match + " ");
}
