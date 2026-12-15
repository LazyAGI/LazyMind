import { DownloadOutlined, LoadingOutlined } from '@ant-design/icons';
import type { MouseEventHandler, ReactNode } from 'react';
import './ImageActionToolbar.scss';

type ImageDownload = { label: string } & (
  | { href: string; filename: string }
  | { busy: boolean; run: () => void }
);

export function ImageActionToolbar({ download, children, onClick }: {
  download?: ImageDownload;
  children?: ReactNode;
  onClick?: MouseEventHandler<HTMLDivElement>;
}) {
  if (!download && !children) return null;
  return (
    <div className='image-action-toolbar' onClick={onClick}>
      {download && ('href' in download ? (
        <a href={download.href} download={download.filename} title={download.label} aria-label={download.label}
          onClick={event => event.stopPropagation()}>
          <DownloadOutlined aria-hidden />
        </a>
      ) : (
        <button type='button' title={download.label} aria-label={download.label}
          aria-busy={download.busy} disabled={download.busy}
          onMouseDown={event => { event.preventDefault(); event.stopPropagation(); }}
          onClick={event => { event.preventDefault(); event.stopPropagation(); download.run(); }}>
          {download.busy ? <LoadingOutlined spin aria-hidden /> : <DownloadOutlined aria-hidden />}
        </button>
      ))}
      {children}
    </div>
  );
}
