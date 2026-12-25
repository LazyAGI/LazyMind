import OverflowTooltip from "@/modules/knowledge/components/OverflowTooltip";
import type { MouseEvent } from 'react';
import './PaperBreadcrumb.scss';

interface Props {
  libraryName: string;
  listHref?: string;
  listLabel?: string;
  backLabel?: string;
  onKnowledgeClick?: () => void;
  onLibraryClick?: () => void;
  libraryHref?: string;
  paperTitle?: string;
}

export default function PaperBreadcrumb({ libraryName, listHref = "/lib/knowledge/list", listLabel = "知识库", backLabel, onKnowledgeClick, onLibraryClick, libraryHref, paperTitle }: Props) {
  const follow = (callback?: () => void) => (event: MouseEvent<HTMLAnchorElement>) => {
    if (!callback || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    callback();
  };
  return <nav className="paper-breadcrumb" aria-label="知识库导航"><ol>
    <li><a href={listHref} aria-description={backLabel} onClick={follow(onKnowledgeClick)}>{listLabel}</a></li>
    <li aria-hidden="true" className="paper-breadcrumb-separator">/</li>
    <li className="paper-breadcrumb-library">{libraryHref
      ? <OverflowTooltip title={libraryName}><a href={libraryHref} onClick={follow(onLibraryClick)}>{libraryName}</a></OverflowTooltip>
      : <OverflowTooltip title={libraryName}><h1 aria-current="page">{libraryName}</h1></OverflowTooltip>}</li>
    {paperTitle && <><li aria-hidden="true" className="paper-breadcrumb-separator">/</li><OverflowTooltip title={paperTitle}><li className="paper-breadcrumb-paper" aria-current="page">{paperTitle}</li></OverflowTooltip></>}
  </ol></nav>;
}
