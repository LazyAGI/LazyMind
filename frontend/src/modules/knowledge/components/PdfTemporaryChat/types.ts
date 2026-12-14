export interface DocumentChatSelection {
  figure?: import("@/components/ui/RenderPdf").PdfTextSelection["figure"];
  question?: string;
  quickExplain?: boolean;
  source: "pdf" | "segment";
  text: string;
  context?: string;
  page?: number;
  bbox?: [number, number, number, number];
  segmentId?: string;
  segmentNumber?: number;
  group?: string;
}

export interface DocumentTranslationRequest {
  id: number;
  selection: DocumentChatSelection;
}
