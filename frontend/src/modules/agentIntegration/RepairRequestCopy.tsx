import { Typography } from "antd";
import { CheckOutlined, CopyOutlined } from "@ant-design/icons";
import { useTranslation } from "react-i18next";
import { buildAgentRepairRequest, repairAgentName, type AgentRepairContext } from "./repairRequest";

export default function RepairRequestCopy(context: AgentRepairContext) {
  const { t } = useTranslation();
  const agent = repairAgentName(context.agent);
  const label = t("agentIntegration.setupFeedback.copyRepairRequest", { agent });
  const copied = t("agentIntegration.repairRequest.copied", { agent });
  return <Typography.Text className="agent-integration-repair" copyable={{
    text: buildAgentRepairRequest(context, t),
    icon: [<span><CopyOutlined /> {label}</span>, <span><CheckOutlined /> {copied}</span>],
    tooltips: [label, copied],
  }} />;
}
