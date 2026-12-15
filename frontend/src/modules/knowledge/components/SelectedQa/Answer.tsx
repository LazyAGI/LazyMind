import { remarkDocumentEmphasis } from "@/modules/chat/components/MarkdownViewer/documentAnswer";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { boundOriginal, originalPath, type SelectedSource } from "../../api/selectedQa";

// A model-generated URL must match one of the bound originals, with at most
// a validated, 1-based physical page. Never fetch remote Markdown images.
export function citationPath(url: string, sources: SelectedSource[]) {
  const match = url.match(/^([^?#]+)(?:\?evidencePage=([1-9]\d{0,5}))?$/);
  if (!match || Number(match[2]) > 100000) return;
  if (sources.some(source => originalPath(source) === match[1])) return url;
}

export default function Answer({ text, sources, conversation }: { text: string; sources: SelectedSource[]; conversation: string }) {
  return <Markdown remarkPlugins={[remarkGfm, remarkDocumentEmphasis]} skipHtml disallowedElements={["img", "input"]}
    urlTransform={url => citationPath(url, sources)}
    components={{ a: ({href, children}) => href
      ? <a target="_blank" rel="noopener noreferrer" href={boundOriginal(href, conversation)}>{children}</a> : <span>{children}</span> }}>
    {text}
  </Markdown>;
}
