import React, {
  useState,
  forwardRef,
  useImperativeHandle,
  useRef,
  useEffect,
} from "react";
import { Upload, message, Tooltip } from "antd";
import { useTranslation } from "react-i18next";
import {
  RcFile,
  UploadChangeParam,
  UploadProps,
  UploadFile,
} from "antd/es/upload/interface";

import "./index.scss";
import { uploadFileInChunks } from "@/modules/chat/utils/chunkUpload";
import { localizeErrorCode } from "@/components/request";

export interface ImageUploadImperativeProps {
  removeFile: (uid?: string) => void;
  getFiles: () => (RcFile & { uri: string })[];
  clear: () => void;
  uploadFiles: (files: File[]) => void;
  uploadExampleFiles: (files: File[], signal: AbortSignal) => Promise<File[]>;
  getUploadingCount: () => number;
  openFileDialog: () => void;
}

interface Props {
  max: number;
  types: string[];
  icon: React.ReactNode;
  updateFiles: (files: RcFile[]) => void;
  listNum: number;
  disabled?: boolean;
  disabledReason?: string;

  onBeforeAddFiles?: (
    newFiles: File[],
    currentFiles: (RcFile & { uri?: string })[],
    preserveExisting?: boolean,
  ) => OnBeforeAddFilesResult;
  onFilesAdded?: (files: File[]) => void;
}
interface FileItem extends RcFile {
  uri: string;
}

export const allowedImageTypes = [".png", ".jpg", ".jpeg"];
export const allowedSpreadsheetTypes = [".csv", ".tsv", ".xls", ".xlsx"];
export const allowedFileTypes = [
  ".pdf",
  ".docx",
  ".doc",
  ".pptx",
  ...allowedSpreadsheetTypes,
];
// Keep this list aligned with algorithm CHAT_TEXT_EXTENSIONS and core common textFileExtensions.
export const allowedTextTypes = [
  ".txt", ".md", ".markdown", ".lmd", ".json", ".jsonl", ".ndjson",
  ".xml", ".svg", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".log", ".sql",
  ".html", ".htm", ".css", ".scss", ".sass", ".less",
  ".py", ".pyi", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx",
  ".java", ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".cs",
  ".go", ".rs", ".rb", ".php", ".swift", ".kt", ".kts", ".scala",
  ".sh", ".bash", ".zsh", ".fish", ".ps1", ".bat", ".cmd",
  ".vue", ".svelte", ".tex", ".rst", ".properties", ".env",
  ".gradle", ".groovy", ".lua", ".r", ".dart", ".ex", ".exs", ".erl", ".hrl",
  ".clj", ".cljs", ".edn", ".fs", ".fsx", ".vb", ".asm", ".s",
];
export const allowedUploadTypes = [
  ...allowedImageTypes,
  ...allowedFileTypes,
  ...allowedTextTypes,
];
export const EXAMPLE_FILE_UID_PREFIX = "example-upload-";

export type OnBeforeAddFilesResult = {
  filesToAdd: File[];
  clearFirst: boolean;
  toasts: string[];
} | null;

function toRawFile(file: UploadFile): File {
  return (file.originFileObj ?? file) as File;
}

function attachUriToFile(list: FileItem[], uid: string, uri: string): FileItem[] {
  return list.map((f) => {
    if (f.uid === uid) {
      f.uri = uri;
    }
    return f;
  });
}

const ImageUpload = forwardRef<ImageUploadImperativeProps, Props>(
  (props, ref) => {
    const { t } = useTranslation();
    const {
      max,
      types,
      icon,
      updateFiles,
      listNum,
      disabled = false,
      disabledReason,
      onBeforeAddFiles,
      onFilesAdded,
    } = props;
    const [files, setFiles] = useState<FileItem[]>([]);
    const [uploadingCount, setUploadingCount] = useState(0);
    const filesRef = useRef<FileItem[]>(files);
    const uploadRootRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
      filesRef.current = files;
    }, [files]);

    const commitFiles = (nextFiles: FileItem[]) => {
      filesRef.current = nextFiles;
      setFiles(nextFiles);
      updateFiles?.(nextFiles);
    };

    const tryAppendFile = (rcFile: RcFile): boolean => {
      const prev = filesRef.current;
      if (!checkFileCountLimit(prev, rcFile, max)) {
        return false;
      }
      commitFiles([...prev, rcFile] as FileItem[]);
      return true;
    };

    const validateFileType = (
      file: File | UploadFile,
      allowedTypes: string[],
    ): boolean => {
      const ext = file.name.substring(file.name.lastIndexOf(".")).toLowerCase();
      if (!allowedTypes.includes(ext)) {
        message.warning(
          t("chat.unsupportedFileType", {
            types: allowedTypes.length > 12
              ? t("chat.supportedUploadTypeSummary")
              : allowedTypes.join(","),
          }),
        );
        return false;
      }
      return true;
    };

    const validateFileSize = (file: File | UploadFile): boolean => {
      const ext = file.name.substring(file.name.lastIndexOf(".")).toLowerCase();
      const currentFileSizeMB = (file.size ?? 0) / 1024 / 1024;

      if (allowedImageTypes.includes(ext)) {
        if (currentFileSizeMB > 5) {
          message.error(t("chat.uploadSizeLimit5MB"));
          return false;
        }
      }
      if (allowedFileTypes.includes(ext)) {
        if (currentFileSizeMB > 100) {
          message.error(t("chat.uploadSizeLimit100MB"));
          return false;
        }
      }
      return true;
    };

    const checkFileCountLimit = (
      currentFiles: FileItem[],
      newFile: FileItem | RcFile | UploadFile,
      maxCount: number,
    ): boolean => {
      // const tempGroup = Object.groupBy([...currentFiles, newFile], (item) => {
      //   const suffix = item.name.substring(item.name.lastIndexOf('.')).toLowerCase();
      //   return allowedImageTypes.includes(suffix) ? 'image' : 'file';
      // });
      // const tempGroup = Object.groupBy([...currentFiles, newFile], (item) => {
      //   const suffix = item.name.substring(item.name.lastIndexOf('.')).toLowerCase();
      //   return allowedImageTypes.includes(suffix) ? 'image' : 'file';
      // });

      // if ((tempGroup?.file?.length ?? 0) > 3) {
      //   return false;
      // }
      // if ((tempGroup?.image?.length ?? 0) > 3) {
      //   return false;
      // }

      if ([...currentFiles, newFile].length > maxCount) {
        message.warning(t("chat.maxThreeFilesAndImages"));
        return false;
      }

      if (currentFiles.length >= maxCount) {
        // const ext = newFile.name.substring(newFile.name.lastIndexOf('.')).toLowerCase();
        message.warning(t("chat.maxThreeFilesAndImages"));
        return false;
      }

      return true;
    };

    const finishUpload = async (file: RcFile, signal?: AbortSignal) => {
      const { uid } = file;
      const isAttached = () => filesRef.current.some((item) => item.uid === uid);
      setUploadingCount((prev) => prev + 1);
      try {
        const uri = await uploadFileInChunks(file, {
          timeout: 2 * 60 * 1000,
          ...(signal ? { signal } : {}),
        });
        if (!signal?.aborted && isAttached()) {
          commitFiles(attachUriToFile(filesRef.current, uid, uri));
        }
        return true;
      } catch (error) {
        if (signal && (signal.aborted || !isAttached())) return true;
        console.error(t("chat.fileUploadFailedLog"), error);
        message.error(localizeErrorCode("2000509"));
        onRemove(uid);
        return false;
      } finally {
        setUploadingCount((prev) => prev - 1);
      }
    };

    const runAddFiles = (toAdd: File[], signal?: AbortSignal) => {
      const added: File[] = [];
      const outcomes = toAdd.map(async (file) => {
        const rcFile = file as RcFile;
        const uid = `${signal ? EXAMPLE_FILE_UID_PREFIX : "rc-upload-"}${Date.now()}-${Math.random()}`;
        rcFile.uid = uid;
        if (signal?.aborted || !validateFileType(file, types) || !validateFileSize(file) || !tryAppendFile(rcFile)) {
          return file;
        }
        added.push(file);
        return await finishUpload(rcFile, signal) ? null : file;
      });
      if (added.length > 0) {
        if (signal) {
          const addedIds = new Set(added.map((file) => (file as RcFile).uid));
          signal.addEventListener("abort", () => {
            const remaining = filesRef.current.filter((file) => !addedIds.has(file.uid));
            if (remaining.length !== filesRef.current.length) commitFiles(remaining);
          }, { once: true });
        }
        onFilesAdded?.(added);
      }
      return Promise.all(outcomes).then((results) => results.filter((file): file is File => file !== null));
    };

    const uploadProps: UploadProps = {
      multiple: false,
      showUploadList: false,
      // Keep Upload enabled at max count so openFileDialog can still fire and
      // checkFileCountLimit can surface the blocking limit warning.
      disabled,
      accept: types.join(","),
      // Do not bind fileList/maxCount here — file list is managed locally and
      // rendered via ShowChatFileList. Controlled fileList + beforeUpload:false
      // causes Ant Design to skip onChange on subsequent picks when files exist.
      className: "chat-image-upload",
      beforeUpload: () => false,
      onChange: handleOnUploadChange,
    };

    useImperativeHandle(ref, () => ({
      removeFile: (uid?: string) => {
        if (uid) {
          onRemove(uid);
        }
      },
      getFiles: () => filesRef.current,
      clear: () => commitFiles([]),
      getUploadingCount: () => uploadingCount,
      openFileDialog: () => {
        if (disabled) {
          if (disabledReason) {
            message.warning(disabledReason);
          }
          return;
        }
        if (filesRef.current.length >= max || listNum >= max) {
          message.warning(t("chat.maxThreeFilesAndImages"));
          return;
        }
        const input =
          uploadRootRef.current?.querySelector<HTMLInputElement>(
            'input[type="file"]',
          );
        if (!input) {
          return;
        }
        // Temporarily clear disabled so programmatic click opens the picker.
        const wasDisabled = input.disabled;
        input.disabled = false;
        input.click();
        input.disabled = wasDisabled;
      },
      uploadFiles: (droppedFiles: File[]) => {
        if (disabled) {
          if (disabledReason) {
            message.warning(disabledReason);
          }
          return;
        }
        if (
          filesRef.current.length >= max &&
          droppedFiles.length > 0
        ) {
          message.warning(t("chat.maxThreeFilesAndImages"));
          return;
        }
        const current = [...filesRef.current];
        const result = onBeforeAddFiles?.(droppedFiles, current);
        if (result) {
          applyBeforeAddResult(result);
          return;
        }
        void runAddFiles(droppedFiles);
      },
      uploadExampleFiles: async (exampleFiles, signal) => {
        if (signal.aborted) return exampleFiles;
        const result = onBeforeAddFiles?.(exampleFiles, filesRef.current, true);
        if (result) showBeforeAddMessages(result);
        if (result?.clearFirst) return exampleFiles;
        const filesToAdd = result?.filesToAdd ?? exampleFiles;
        const failed = await runAddFiles(filesToAdd, signal);
        return [...exampleFiles.filter((file) => !filesToAdd.includes(file)), ...failed];
      },
    }));

    function showBeforeAddMessages(result: NonNullable<OnBeforeAddFilesResult>) {
      const docExclusive = t("chat.docImageExclusive");
      result.toasts.forEach((toastText) => {
        if (toastText === docExclusive) {
          message.warning(toastText);
        } else {
          message.info(toastText);
        }
      });
    }

    function applyBeforeAddResult(result: NonNullable<OnBeforeAddFilesResult>) {
      showBeforeAddMessages(result);
      if (result.clearFirst) {
        commitFiles([]);
      }
      if (result.filesToAdd.length > 0) {
        void runAddFiles(result.filesToAdd);
      }
    }

    function handleOnUploadChange(info: UploadChangeParam): string | void {
      if (disabled) {
        if (disabledReason) {
          message.warning(disabledReason);
        }
        return Upload.LIST_IGNORE;
      }
      const { file } = info;

      if (file.status === "removed") {
        return;
      }

      // Ant Design clones info.file when beforeUpload returns false, losing the native disk path.
      const rawFile = info.fileList.find(item => item.uid === file.uid)?.originFileObj ?? toRawFile(file);

      if (!validateFileType(rawFile, types)) return Upload.LIST_IGNORE;
      if (!validateFileSize(rawFile)) return Upload.LIST_IGNORE;

      const current = [...filesRef.current];
      const result = onBeforeAddFiles?.([rawFile], current);
      if (result) {
        applyBeforeAddResult(result);
        return Upload.LIST_IGNORE;
      }

      const rcFile = rawFile as RcFile;
      if (!rcFile.uid) {
        rcFile.uid = `rc-upload-${Date.now()}-${Math.random()}`;
      }

      if (!tryAppendFile(rcFile)) {
        return Upload.LIST_IGNORE;
      }
      onFilesAdded?.([rawFile]);
      void finishUpload(rcFile);
      return Upload.LIST_IGNORE;
    }

    function onRemove(uid: string) {
      commitFiles(filesRef.current.filter((item: FileItem) => item.uid !== uid));
    }

    return (
      <div ref={uploadRootRef} style={{ display: "contents" }}>
        <Upload {...uploadProps}>
          <Tooltip placement="top" title={t("chat.uploadTooltipLimit")}>
            {icon}
          </Tooltip>
        </Upload>
      </div>
    );
  },
);

ImageUpload.displayName = "ImageUpload";

export default ImageUpload;
