import { useCallback, useLayoutEffect, useRef, useState, type RefObject } from "react";
import type { ShowcaseCaseAttachment } from "@/modules/showcase/api";
import type { ImageUploadImperativeProps } from "../ImageUpload";

type Status = "preparing" | "ready" | "failed";

interface AttachmentLoad {
  attachments: readonly ShowcaseCaseAttachment[];
  controller: AbortController;
  remaining: readonly ShowcaseCaseAttachment[];
}

export function useShowcaseAttachments(
  attachments: readonly ShowcaseCaseAttachment[] | undefined,
  uploader: RefObject<ImageUploadImperativeProps | null>,
) {
  const loadRef = useRef<AttachmentLoad>();
  const [progress, setProgress] = useState<{ load: AttachmentLoad; status: Status }>();

  const copyAttachments = useCallback(async (load: AttachmentLoad) => {
    setProgress({ load, status: "preparing" });
    const { signal } = load.controller;
    const downloaded = await Promise.all(load.remaining.map(async (attachment) => {
      try {
        const response = await fetch(attachment.url, { signal });
        if (!response.ok) return { attachment };
        const blob = await response.blob();
        return { attachment, file: new File([blob], attachment.name, { type: blob.type }) };
      } catch {
        return { attachment };
      }
    }));
    if (signal.aborted) return;

    const ready = downloaded.flatMap(({ file }) => file ? [file] : []);
    const failed = new Set(await uploader.current?.uploadExampleFiles(ready, signal).catch(() => ready) ?? ready);
    if (signal.aborted) return;

    load.remaining = downloaded.flatMap(({ attachment, file }) => !file || failed.has(file) ? [attachment] : []);
    setProgress({ load, status: load.remaining.length ? "failed" : "ready" });
  }, [uploader]);

  useLayoutEffect(() => {
    if (!attachments?.length) return;
    const load = { attachments, controller: new AbortController(), remaining: attachments };
    loadRef.current = load;
    void copyAttachments(load);
    return () => {
      loadRef.current = undefined;
      load.controller.abort();
    };
  }, [attachments, copyAttachments]);

  const status = attachments?.length
    ? progress?.load.attachments === attachments ? progress.status : "preparing"
    : "idle";
  const retry = () => {
    if (status === "failed" && loadRef.current) void copyAttachments(loadRef.current);
  };

  return { status, retry };
}
