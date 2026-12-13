import ExternalLink from '@/components/ExternalLink';
import {
  createPreviewNavigationNonce, listenForSandboxPreviewLinks, previewExternalLinks,
  previewFragmentNavigation, sandboxPreviewExternalLinkScript,
} from "@/runtime/previewExternalLinks";
import { useEffect, useRef, useState } from "react";
import {
  ArrowLeftOutlined,
  ArrowRightOutlined,
  CheckOutlined,
  CompressOutlined,
  DownloadOutlined,
  ExpandOutlined,
  PaperClipOutlined,
  UserOutlined,
} from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import {
  getShowcaseCase,
  listShowcaseCases,
  type ShowcaseCase,
  type ShowcaseCaseResult,
  type ShowcaseCaseTask,
} from "./api";
import {
  buildShowcaseLaunchPath,
  isWritingShowcase,
  showcaseBuiltinWorkflowId,
  showcasePagePath,
} from "./classification";
import "./index.scss";

const REPLAY_INITIAL_DELAY_MS = 480;
const REPLAY_STEP_DELAY_MS = 420;
const WHEEL_DELTA_LINE = 1;
const WHEEL_DELTA_PAGE = 2;
const SHOWCASE_RETURN_PATH = /^\/agent\/chat\/(?:home(?:\/[^?#]*)?|cases)(?:[?#].*)?$/;

function safeShowcaseReturnPath(value: unknown): string | undefined {
  return typeof value === "string" && SHOWCASE_RETURN_PATH.test(value)
    ? value
    : undefined;
}

function prefersReducedMotion() {
  return typeof window !== "undefined"
    && window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
}

function scrollTaskListHorizontally(taskList: HTMLDivElement, event: WheelEvent) {
  const maxScrollLeft = taskList.scrollWidth - taskList.clientWidth;
  if (maxScrollLeft <= 0) {
    return;
  }

  let delta = Math.abs(event.deltaX) > Math.abs(event.deltaY) ? event.deltaX : event.deltaY;
  if (event.deltaMode === WHEEL_DELTA_LINE) {
    delta *= 16;
  } else if (event.deltaMode === WHEEL_DELTA_PAGE) {
    delta *= taskList.clientWidth;
  }

  const nextScrollLeft = Math.min(maxScrollLeft, Math.max(0, taskList.scrollLeft + delta));
  if (nextScrollLeft === taskList.scrollLeft) {
    return;
  }

  event.preventDefault();
  taskList.scrollLeft = nextScrollLeft;
}

function ProductReportResult({ result }: { result: ShowcaseCaseResult }) {
  const report = result.product_report!;
  return (
    <>
      <p className="showcase-document-eyebrow">{result.eyebrow}</p>
      <h2>{result.title}</h2>
      <p className="showcase-document-subtitle">{result.summary}</p>

      <div className="showcase-document-metrics">
        {(report.metrics || []).map((metric) => (
          <div className="showcase-document-metric" key={metric.label}>
            <span>{metric.label}</span>
            <strong className={metric.accent ? "is-accent" : ""}>{metric.value}</strong>
            <small>{metric.hint}</small>
          </div>
        ))}
      </div>

      <div className="showcase-document-columns">
        {(report.sections || []).map((section) => {
          const List = section.marker === "number" ? "ol" : "ul";
          return (
            <section
              className={`showcase-document-section${section.marker === "letter" ? " showcase-document-mechanisms" : ""}`}
              key={section.title}
            >
              <h3>{section.title}</h3>
              <List>
                {(section.items || []).map((entry, index) => (
                  <li key={`${section.title}-${index}`}>
                    <span>{section.marker === "number" ? index + 1 : String.fromCharCode(65 + index)}</span>
                    <p><strong>{entry.label}</strong>{entry.description}</p>
                  </li>
                ))}
              </List>
            </section>
          );
        })}
      </div>

      <p className="showcase-document-deliverables">{report.deliverables}</p>
    </>
  );
}

function GenericResult({ result, steps }: {
  result: ShowcaseCaseResult;
  steps: NonNullable<ShowcaseCaseTask["steps"]>;
}) {
  const { t } = useTranslation();

  return (
    <>
      <p className="showcase-document-eyebrow">{result.eyebrow}</p>
      <h2>{result.title}</h2>
      <p className="showcase-document-subtitle">{result.summary}</p>
      {result.image_url ? (
        <img className="showcase-document-preview-image" src={result.image_url} alt="" />
      ) : null}
      <div className="showcase-generic-result">
        <section className="showcase-document-section">
          <h3>{t("showcase.executionFlow")}</h3>
          <ol>
            {steps.map((step, index) => (
              <li key={`${step.title}-${index}`}>
                <span>{index + 1}</span>
                <p><strong>{step.title}</strong>{step.description}</p>
              </li>
            ))}
          </ol>
        </section>
        <section className="showcase-document-section showcase-document-mechanisms">
          <h3>{t("showcase.youWillGet")}</h3>
          <ul>
            {result.highlights?.map((highlight, index) => (
              <li key={highlight}>
                <span>{String.fromCharCode(65 + index)}</span>
                <p>{highlight}</p>
              </li>
            ))}
          </ul>
        </section>
      </div>
    </>
  );
}

function HTMLPreviewResult({ url, title }: {
  url: string;
  title: string;
}) {
  const { t } = useTranslation();
  const frame = useRef<HTMLIFrameElement>(null);
  const [nonce] = useState(createPreviewNavigationNonce);
  const [preview, setPreview] = useState<{ document: string; links: { url: string }[] }>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      const asset = new URL(url, window.location.href);
      if (asset.origin !== window.location.origin || asset.username || asset.password || asset.search || asset.hash ||
          !/^\/showcase-assets\/(?:[\w.-]+\/)+[\w.-]+\.html$/i.test(asset.pathname)) throw new Error("Invalid showcase preview");
      const response = await fetch(asset.href, { signal: controller.signal, redirect: "error", credentials: "omit" });
      if (!response.ok || !/^text\/html(?:;|$)/i.test(response.headers.get("Content-Type") ?? "")) {
        throw new Error("Showcase preview unavailable");
      }
      const html = await response.text();
      if (controller.signal.aborted) return;
      setPreview({
        document: `<!doctype html><base href="${asset.href}"><script>${previewFragmentNavigation}</script>` +
          sandboxPreviewExternalLinkScript(nonce) + html.replace(/^\s*<!doctype html>/i, ""),
        links: previewExternalLinks(html),
      });
    }
    void load().catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [nonce, url]);

  useEffect(() => {
    if (!preview?.links.length) return;
    return listenForSandboxPreviewLinks(nonce, preview.links, () => [frame.current?.contentWindow]);
  }, [nonce, preview]);

  if (failed) return <p role="alert">{t("showcase.detailLoadError")}</p>;
  return (
    <iframe
      ref={frame}
      className="showcase-html-preview"
      srcDoc={preview?.document}
      aria-busy={!preview}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      title={title}
    />
  );
}

function ResultContent({ result, steps }: {
  result: ShowcaseCaseResult;
  steps: NonNullable<ShowcaseCaseTask["steps"]>;
}) {
  if (result.template === "html_preview_v1" && result.html_url) {
    return (
      <HTMLPreviewResult
        key={result.html_url}
        url={result.html_url}
        title={result.title}
      />
    );
  }
  if (result.template === "product_report_v1" && result.product_report) {
    return <ProductReportResult result={result} />;
  }
  return <GenericResult result={result} steps={steps} />;
}

export default function DetailPage() {
  const { i18n, t } = useTranslation();
  const locale = i18n.resolvedLanguage || i18n.language;
  const { caseId = "" } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const taskSectionRef = useRef<HTMLElement>(null);
  const taskListRef = useRef<HTMLDivElement>(null);
  const [item, setItem] = useState<ShowcaseCase | null>(null);
  const [galleryCases, setGalleryCases] = useState<ShowcaseCase[]>([]);
  const [isLoading, setIsLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [visibleSteps, setVisibleSteps] = useState(0);
  const [isAnimationSkipped, setIsAnimationSkipped] = useState(false);
  const [isResultExpanded, setIsResultExpanded] = useState(false);
  const [selectedTaskId, setSelectedTaskId] = useState("");
  const selectedTask = item
    ? item.tasks.find((task) => task.id === selectedTaskId) ?? item.tasks[0]
    : undefined;
  const replaySteps = selectedTask?.steps || [];

  useEffect(() => {
    const controller = new AbortController();
    setIsLoading(true);
    setHasError(false);
    getShowcaseCase(caseId, { signal: controller.signal })
      .then((nextItem) => {
        if (controller.signal.aborted) return;
        const pagePath = showcasePagePath(nextItem.page_action);
        if (pagePath) {
          navigate(pagePath, { replace: true });
          return;
        }
        setItem(nextItem);
        setIsResultExpanded(false);
        setSelectedTaskId(nextItem.tasks?.[0]?.id ?? "");
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setHasError(true);
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setIsLoading(false);
        }
      });
    return () => controller.abort();
  }, [caseId, locale, navigate]);

  useEffect(() => {
    const controller = new AbortController();
    listShowcaseCases({}, { signal: controller.signal })
      .then((response) => {
        setGalleryCases((response.cases || []).filter((entry) => entry.gallery));
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setGalleryCases([]);
        }
      });
    return () => controller.abort();
  }, [locale]);

  useEffect(() => {
    const taskSection = taskSectionRef.current;
    const taskList = taskListRef.current;
    if (!taskSection || !taskList) {
      return;
    }

    const handleWheel = (event: WheelEvent) => scrollTaskListHorizontally(taskList, event);
    taskSection.addEventListener("wheel", handleWheel, { passive: false });
    return () => taskSection.removeEventListener("wheel", handleWheel);
  }, [isLoading, item?.id]);

  useEffect(() => {
    const shouldReduceMotion = prefersReducedMotion();
    setVisibleSteps(shouldReduceMotion ? replaySteps.length : 0);
    setIsAnimationSkipped(Boolean(shouldReduceMotion));
  }, [item?.id, replaySteps.length, selectedTaskId]);

  useEffect(() => {
    if (!item || isAnimationSkipped || visibleSteps >= replaySteps.length) {
      return;
    }

    const delay = visibleSteps === 0 ? REPLAY_INITIAL_DELAY_MS : REPLAY_STEP_DELAY_MS;
    const timer = window.setTimeout(() => {
      setVisibleSteps((current) => Math.min(current + 1, replaySteps.length));
    }, delay);
    return () => window.clearTimeout(timer);
  }, [isAnimationSkipped, item, replaySteps.length, visibleSteps]);

  if (isLoading) {
    return <main className="showcase-page showcase-empty" role="status">{t("showcase.loadingDetail")}</main>;
  }

  if (hasError || !item || !selectedTask) {
    return (
      <main className="showcase-page showcase-empty" role="alert">
        <strong>{t("showcase.detailLoadError")}</strong>
        <Link to="/agent/chat/cases">{t("showcase.backToGallery")}</Link>
      </main>
    );
  }

  const startCase = () => {
    navigate(buildShowcaseLaunchPath(item.id, item.type, selectedTask.id));
  };
  const returnTo = safeShowcaseReturnPath(
    (location.state as { showcaseReturnTo?: unknown } | null)?.showcaseReturnTo,
  );
  const returnToEntry = () => {
    navigate(returnTo || "/agent/chat/cases");
  };
  const toggleResultExpanded = () => {
    setIsResultExpanded((current) => !current);
  };
  const isReplayComplete = visibleSteps >= replaySteps.length;
  const activeResult = selectedTask.result;
  const isHTMLPreview = activeResult.template === "html_preview_v1";
  const isPaperPreview = isHTMLPreview && item.id === "paper-writing";
  const currentCaseIndex = galleryCases.findIndex((entry) => entry.id === item.id);
  const previousCase = currentCaseIndex > 0 ? galleryCases[currentCaseIndex - 1] : undefined;
  const nextCase = currentCaseIndex >= 0 && currentCaseIndex < galleryCases.length - 1
    ? galleryCases[currentCaseIndex + 1]
    : undefined;
  const sourceURL = item.source_url.trim();
  const hasExternalSource = /^https?:\/\//i.test(sourceURL);
  const workflowId = showcaseBuiltinWorkflowId(item);
  const isWritingWorkflow = isWritingShowcase(item);

  return (
    <main className={`showcase-page showcase-detail-page${isResultExpanded ? " is-result-expanded" : ""}${isAnimationSkipped ? " is-animation-skipped" : ""}${isReplayComplete ? " is-animation-complete" : ""}`}>
      <header className="showcase-detail-header">
        <button
          type="button"
          className="showcase-detail-back-link"
          onClick={returnToEntry}
        >
          <ArrowLeftOutlined aria-hidden="true" />
          {t("showcase.detail.back")}
        </button>
        <div className="showcase-detail-heading">
          <h1>
            {hasExternalSource ? (
              <ExternalLink
                className="showcase-detail-source-link"
                href={sourceURL}
                target="_blank"
                rel="noreferrer"
              >
                {item.detail_title}
              </ExternalLink>
            ) : item.detail_title}
          </h1>
          <p>{item.detail_description}</p>
        </div>
        <div className="showcase-detail-actions">
          {isWritingWorkflow ? (
            <Link className="showcase-detail-workflow-link" to={`/memory-management/workflows/builtin/${workflowId}`}>
              {t("showcase.detail.viewWorkflow")}
            </Link>
          ) : null}
          <button type="button" className="showcase-detail-try-button" onClick={startCase}>
            {t(isWritingWorkflow ? "showcase.detail.loadExample" : "showcase.try")}
          </button>
        </div>
      </header>

      {(item.tasks?.length || 0) > 1 ? (
        <section
          ref={taskSectionRef}
          className="showcase-detail-tasks"
          aria-labelledby="showcase-task-title"
        >
          <h2 id="showcase-task-title">{t("showcase.chooseTask")}</h2>
          <div
            ref={taskListRef}
            className="showcase-task-grid"
            role="group"
            aria-labelledby="showcase-task-title"
            tabIndex={0}
          >
            {item.tasks.map((task, index) => (
              <button
                type="button"
                key={task.id}
                className={`showcase-task-card${selectedTaskId === task.id ? " is-selected" : ""}`}
                onClick={() => setSelectedTaskId(task.id)}
                aria-pressed={selectedTaskId === task.id}
              >
                <span className="showcase-task-card-heading">
                  <span className="showcase-task-card-index" aria-hidden="true">
                    {String(index + 1).padStart(2, "0")}
                  </span>
                  <strong>{task.title}</strong>
                </span>
                <p>{task.description}</p>
                {task.output_label ? (
                  <span className="showcase-task-output">
                    {t("showcase.detail.outputLabel", { output: task.output_label })}
                  </span>
                ) : null}
              </button>
            ))}
          </div>
        </section>
      ) : null}

      <section className="showcase-detail-workbench">
        <article className="showcase-workbench-panel showcase-replay-panel">
          <header className="showcase-panel-header">
            <div>
              <h2>{t("showcase.detail.taskReplay")}</h2>
              <span>{t("showcase.detail.demo")}</span>
            </div>
          </header>
          <div className="showcase-replay-body">
            <div className="showcase-user-task">
              <strong><UserOutlined aria-hidden="true" />{t("showcase.detail.userTask")}</strong>
              <p>{selectedTask.prompt_short}</p>
            </div>
            {selectedTask.attachments?.length ? (
              <section className="showcase-example-attachments" aria-labelledby="showcase-example-attachments-heading">
                <h3 id="showcase-example-attachments-heading">
                  <PaperClipOutlined aria-hidden="true" />{t("showcase.detail.exampleAttachments")}
                </h3>
                <ul>
                  {selectedTask.attachments.map(({ name, url }) => (
                    <li key={url}>
                      <ExternalLink href={url} target="_blank" rel="noopener noreferrer" title={name}>{name}</ExternalLink>
                      <ExternalLink href={url} download={name} aria-label={t("showcase.detail.downloadExampleAttachment", { name })}>
                        <DownloadOutlined aria-hidden="true" />
                      </ExternalLink>
                    </li>
                  ))}
                </ul>
              </section>
            ) : null}
            <ol className="showcase-replay-steps" aria-label={t("showcase.executionFlow")}>
              {replaySteps.map((step, index) => {
                const isVisible = index < visibleSteps;
                const isActive = !isReplayComplete && index === visibleSteps;
                return (
                  <li className={`${isVisible ? "is-visible" : ""}${isActive ? " is-active" : ""}`} key={`${step.title}-${index}`}>
                    <span className="showcase-replay-step-marker">
                      {isVisible ? <CheckOutlined aria-hidden="true" /> : index + 1}
                    </span>
                    <div>
                      <strong>{step.title}</strong>
                      <p>{step.description}</p>
                    </div>
                  </li>
                );
              })}
            </ol>
          </div>
        </article>

        <article className="showcase-workbench-panel showcase-result-panel">
          <header className="showcase-panel-header">
            <div>
              <h2>{t(isWritingWorkflow ? "showcase.detail.examplePreview" : "showcase.detail.finalOutput")}</h2>
              <span>{selectedTask.output_label}</span>
            </div>
            <button type="button" onClick={toggleResultExpanded}>
              {isResultExpanded ? t("showcase.detail.exitFullscreen") : t("showcase.detail.viewFullscreen")}
              {isResultExpanded ? <CompressOutlined aria-hidden="true" /> : <ExpandOutlined aria-hidden="true" />}
            </button>
          </header>
          <div className={`showcase-result-body${isHTMLPreview ? " is-html-preview" : ""}${isPaperPreview ? " is-paper-preview" : ""}`}>
            <div className={`showcase-result-document showcase-result-document-enter${isHTMLPreview ? " is-html-preview" : ""}`}>
              <ResultContent result={activeResult} steps={replaySteps} />
            </div>
          </div>
        </article>
      </section>

      <nav className="showcase-case-navigation" aria-label={t("showcase.detail.caseNavigation")}>
        <button
          type="button"
          disabled={!previousCase}
          title={previousCase?.title}
          onClick={() => previousCase && navigate(`/agent/chat/cases/${encodeURIComponent(previousCase.id)}`)}
        >
          <ArrowLeftOutlined aria-hidden="true" />
          {t("showcase.detail.previousCase")}
        </button>
        <button
          type="button"
          disabled={!nextCase}
          title={nextCase?.title}
          onClick={() => nextCase && navigate(`/agent/chat/cases/${encodeURIComponent(nextCase.id)}`)}
        >
          {t("showcase.detail.nextCase")}
          <ArrowRightOutlined aria-hidden="true" />
        </button>
      </nav>
    </main>
  );
}
