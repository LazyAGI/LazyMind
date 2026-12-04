import { useRef, useState, type MouseEvent } from "react";
import { Tooltip } from "antd";
import { Link, useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowRightOutlined,
  FireTwoTone,
  MessageOutlined,
  ScheduleOutlined,
  ReadOutlined,
} from "@ant-design/icons";
import WorkflowIcon from "@/modules/workflow/components/WorkflowIcon";
import { getWorkflowIcon } from "@/modules/workflow/workflowPresentation";
import {
  buildShowcaseLaunchPath,
  showcaseBuiltinWorkflowId,
  showcaseEntryType,
  showcasePageActionLabelKey,
  showcaseTechnologyType,
  showcasePagePath,
  type ShowcaseEntryType,
} from "./classification";
import type { ShowcaseCase } from "./api";

interface CaseCardProps {
  item: ShowcaseCase;
  onTry?: (item: ShowcaseCase) => void;
  primaryAction?: "try" | "details";
  entryType?: ShowcaseEntryType;
}

const COVER_CLASS_BY_OUTPUT_TYPE: Record<string, string> = {
  report: "report",
  dashboard: "dashboard",
  slides: "slides",
  document: "document",
  images: "image",
  web: "web",
  meeting: "meeting",
  table: "table",
};

export default function CaseCard({
  item,
  onTry,
  primaryAction = "try",
  entryType: preferredEntryType,
}: CaseCardProps) {
  const { t } = useTranslation();
  const location = useLocation();
  const titleRef = useRef<HTMLHeadingElement>(null);
  const [titleTooltipOpen, setTitleTooltipOpen] = useState(false);
  const coverClass = COVER_CLASS_BY_OUTPUT_TYPE[item.output_type] || "report";
  const entryType = showcaseEntryType(item.type, preferredEntryType);
  const technologyType = showcaseTechnologyType(item.type);
  const workflowId = showcaseBuiltinWorkflowId(item);
  const showWritingIcon = workflowId === "paper-writing" || workflowId === "writer-workflow";
  const entryTypeLabel = t(`showcase.filters.capability.${entryType}`);
  const technologyTypeLabel = t(`showcase.filters.technology.${technologyType}`);
  const detailPath = `/agent/chat/cases/${encodeURIComponent(item.id)}`;
  const pagePath = showcasePagePath(item.page_action);
  const pageActionLabelKey = showcasePageActionLabelKey(item.page_action);
  const launchPath = pagePath || buildShowcaseLaunchPath(item.id, item.type, undefined, entryType);
  const isDetailPrimary = !pagePath && primaryAction === "details";
  const primaryPath = isDetailPrimary ? detailPath : launchPath;
  const secondaryPath = pagePath || (isDetailPrimary ? launchPath : detailPath);
  const detailState = {
    showcaseReturnTo: `${location.pathname}${location.search}${location.hash}`,
  };
  const handleTry = (event: MouseEvent<HTMLAnchorElement>) => {
    if (!onTry) return;
    event.preventDefault();
    onTry(item);
  };

  return (
    <article className="showcase-card">
      <Link
        className="showcase-card-image-link"
        aria-label={t(isDetailPrimary ? "showcase.viewDetail" : "showcase.try")}
        to={primaryPath}
        state={isDetailPrimary ? detailState : undefined}
        onClick={isDetailPrimary ? undefined : handleTry}
      >
        <div className={`showcase-card-image-wrap showcase-card-cover-${coverClass}`}>
          <div className="showcase-card-image-stage">
            <img
              className="showcase-card-image"
              src={item.image_url}
              alt=""
              loading="lazy"
            />
            {item.hot ? (
              <span
                className="showcase-hot"
                role="img"
                aria-label={t("showcase.workflowHotBadge")}
              >
                <FireTwoTone
                  aria-hidden="true"
                  twoToneColor={["#f97316", "#ffedd5"]}
                />
              </span>
            ) : null}
          </div>
        </div>
      </Link>
      <div className="showcase-card-body">
        <div className="showcase-card-category">{item.category}</div>
        <div className="showcase-card-output">{item.output_label}</div>
        <div className="showcase-card-title-row">
          <Tooltip
            title={item.title}
            placement="top"
            trigger={["hover", "focus"]}
            mouseEnterDelay={1}
            mouseLeaveDelay={0}
            open={titleTooltipOpen}
            onOpenChange={(open) => {
              const title = titleRef.current;
              setTitleTooltipOpen(Boolean(open && title && title.scrollWidth > title.clientWidth));
            }}
          >
            <Link
              className="showcase-card-title-link"
              to={primaryPath}
              state={isDetailPrimary ? detailState : undefined}
              onClick={isDetailPrimary ? undefined : handleTry}
            >
              <h3 ref={titleRef}>{item.title}</h3>
              <span
                className={`showcase-capability-icon is-${entryType}`}
                role="img"
                aria-label={entryTypeLabel}
              >
                {showWritingIcon ? <WorkflowIcon name={getWorkflowIcon(workflowId)} size={14} />
                  : pagePath ? <ReadOutlined aria-hidden="true" /> : entryType === "chat"
                  ? <MessageOutlined aria-hidden="true" />
                  : <ScheduleOutlined aria-hidden="true" />}
              </span>
            </Link>
          </Tooltip>
          <Link
            className="showcase-detail-link"
            to={secondaryPath}
            state={isDetailPrimary ? undefined : detailState}
            onClick={isDetailPrimary || pagePath ? handleTry : undefined}
          >
            {t(pagePath && pageActionLabelKey ? pageActionLabelKey : isDetailPrimary ? "showcase.experienceNow" : "showcase.viewDetail")}
            <ArrowRightOutlined aria-hidden="true" />
          </Link>
        </div>
        <div className="showcase-card-tags" aria-label={t("showcase.cardTagsLabel")}>
          <span>{item.category}</span>
          <span>{entryTypeLabel}</span>
          <span>{technologyTypeLabel}</span>
        </div>
        <p>{item.description}</p>
      </div>
    </article>
  );
}
