import { lazy, Suspense } from "react";
import { Routes, Route, Navigate, useLocation } from "react-router-dom";
import { ConfigProvider, Spin } from "antd";
import { useTranslation } from "react-i18next";
import MainLayout from "@/layouts/MainLayout";
import SigninLogin from "@/modules/signin/pages/login";
import SigninRegister from "@/modules/signin/pages/register";
import SigninDashboard from "@/modules/signin/pages/dashboard";
import LoginTransition from "@/modules/signin/pages/loginTransition";
import ChatApp from "@/modules/chat/ChatApp";
import Home from "@/modules/chat/pages/home";
import {
  AGENT_PROFILE_PARAM,
  TOPIC_EXPLAINER_PATH,
  parseAgentProfile,
} from "@/modules/chat/constants/agentProfile";
import { getAntdLocale } from "@/i18n/antdLocale";
import { runtimeFeatures } from "@/runtime/features";
import { isLocalSessionEnabled } from "@/runtime/localSession";
import { isVocabularyEnabled } from "@/runtime/mode";
import UserAgreementPage from "@/pages/UserAgreementPage";
import SettingsPage from "@/modules/settings";
import { RAGComponentProvider } from "@/modules/modelProvider/contexts/RAGComponentContext";

const McpOAuthConnect = lazy(() => import("@/modules/modelProvider/pages/McpOAuthConnect"));
const McpOAuthCallback = lazy(() => import("@/modules/modelProvider/pages/McpOAuthCallback"));

const WorkflowRunPage = lazy(() => import("@/modules/chat/pages/workflowRun"));
const WorkflowRunEmbedPage = lazy(() => import("@/modules/chat/pages/workflowRun/embed"));
const PptxPreviewPage = lazy(() => import("@/modules/chat/pages/pptxPreview"));
const ShowcaseGalleryPage = lazy(() => import("@/modules/showcase/GalleryPage"));
const ShowcaseDetailPage = lazy(() => import("@/modules/showcase/DetailPage"));
const KnowledgeApp = lazy(() => import("@/modules/knowledge/KnowledgeApp"));
const KnowledgeList = lazy(() => import("@/modules/knowledge/pages/list"));
const KnowledgeAuth = lazy(() => import("@/modules/knowledge/pages/auth"));
const KnowledgeDetail = lazy(() => import("@/modules/knowledge/pages/detail"));
const PaperPreview = lazy(() => import("@/modules/knowledge/pages/paperPreview"));
const Knowledge = lazy(() => import("@/modules/knowledge/pages/knowledge"));
const VocabularyPage = lazy(() => import("@/modules/vocabulary/VocabularyPage"));
const AdminLayout = lazy(() => import("@/modules/admin/AdminLayout"));
const TaskCenterPage = lazy(() => import("@/modules/taskCenter"));
const UserManagement = lazy(() => import("@/modules/admin/pages/user"));
const GroupManagement = lazy(() => import("@/modules/admin/pages/group"));
const GroupDetail = lazy(() => import("@/modules/admin/pages/group/detail.tsx"));
const DatabaseConnectionsPage = lazy(() => import("@/modules/dataSource/database"));
const DataSourceFeishuCallback = lazy(() => import("@/modules/dataSource/common/feishuCallback"));
const DocumentDirectoriesPage = lazy(() => import("@/modules/documentDirectories/DirectoryPage"));
const CloudDocumentsPage = lazy(() => import("@/modules/modelProvider/pages/CloudDocumentsPage"));
const FeishuAccountPage = lazy(() => import("@/modules/modelProvider/pages/FeishuAccountPage"));
const GitHubAccountPage = lazy(() => import("@/modules/modelProvider/pages/GitHubAccountPage"));
const WeChatOfficialAccountPage = lazy(() => import("@/modules/modelProvider/pages/WeChatOfficialAccountPage"));
const GoogleDriveConnectionPage = lazy(() => import("@/modules/modelProvider/pages/GoogleDriveConnectionPage"));
const EmailConnectionPage = lazy(() => import("@/modules/modelProvider/pages/EmailConnectionPage"));
const GoogleDriveSetupGuide = lazy(() => import("@/modules/modelProvider/pages/GoogleDriveSetupGuide"));
const LocalDataSourcePage = lazy(() => import("@/modules/modelProvider/pages/LocalDataSourcePage"));
const FeishuSetupGuide = lazy(() => import("@/modules/modelProvider/pages/FeishuSetupGuide"));
const GitHubSetupGuide = lazy(() => import("@/modules/modelProvider/pages/GitHubSetupGuide"));
const ObsidianSetupGuide = lazy(() => import("@/modules/modelProvider/pages/ObsidianSetupGuide"));
const WeChatSetupGuide = lazy(() => import("@/modules/modelProvider/pages/WeChatSetupGuide"));
const NotionSetupGuide = lazy(() => import("@/modules/modelProvider/pages/NotionSetupGuide"));
const DatasetListPage = lazy(() => import("@/modules/datasetManagement/pages/list"));
const DatasetDetailPage = lazy(() => import("@/modules/datasetManagement/pages/detail"));
const TerminalConnectionPage = lazy(() => import("@/modules/channelGateway").then((module) => ({
  default: module.TerminalConnectionPage,
})));
const MemoryManagement = lazy(() => import("@/modules/memory"));
const MemoryManagementListPage = lazy(() => import("@/modules/memory/pages/list"));
const MemoryReviewPage = lazy(() => import("@/modules/memory/pages/review"));
const MemoryGlossaryDetailPage = lazy(() => import("@/modules/memory/pages/glossaryDetail"));
const MemorySkillDetailPage = lazy(() => import("@/modules/memory/pages/skillDetail"));
const CloudDocumentsLayout = lazy(() => import("@/modules/modelProvider/CloudDocumentsLayout"));
const SelfEvolutionAlgorithmManagementPage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionAlgorithmManagementPage,
})));
const SelfEvolutionRoutingStrategyPage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionRoutingStrategyPage,
})));
const SelfEvolutionTrafficStatsPage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionTrafficStatsPage,
})));
const SelfEvolutionHomePage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionHomePage,
})));
const SelfEvolutionDetailPage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionDetailPage,
})));
const SelfEvolutionObservationPage = lazy(() => import("@/modules/selfEvolution").then((module) => ({
  default: module.SelfEvolutionObservationPage,
})));
const WorkflowConversationVersionPage = lazy(() => import("@/modules/workflow/pages/conversation-version"));
const WorkflowDetailPage = lazy(() => import("@/modules/workflow/pages/detail"));
const BuiltinWorkflowDetailPage = lazy(() => import("@/modules/workflow/pages/builtin-detail"));
const CloudResourceDetailPage = lazy(() => import("@/modules/memory/pages/cloudResourceDetail"));
const PublishedWorkflowDetailPage = lazy(() => import("@/modules/workflow/pages/published-detail"));
const ConversationGroupPage = lazy(() => import("@/modules/chat/conversationOrganizer/GroupPage"));

function ChatHomeRedirect() {
  const { search } = useLocation();
  const agentProfile = parseAgentProfile(new URLSearchParams(search).get(AGENT_PROFILE_PARAM));
  return <Navigate to={agentProfile ? TOPIC_EXPLAINER_PATH : "home"} replace />;
}

export default function AppRouter() {
  const { i18n } = useTranslation();
  const localSessionEnabled = isLocalSessionEnabled();

  return (
    <ConfigProvider
      locale={getAntdLocale(i18n.resolvedLanguage || i18n.language)}
    >
      <Suspense fallback={<Spin style={{ display: "flex", justifyContent: "center", alignItems: "center", height: "100%" }} />}>
      <Routes>
        <Route path="/oauth/mcp/connect" element={<McpOAuthConnect />} />
        <Route path="/oauth/mcp/callback" element={<McpOAuthCallback />} />
        <Route
          path="/legal/user-agreement"
          element={<UserAgreementPage />}
        />
        {localSessionEnabled ? (
          <Route path="/login" element={<Navigate to="/agent/chat" replace />} />
        ) : (
          <Route path="/login" element={<SigninDashboard />}>
            <Route index element={<SigninLogin />} />
          </Route>
        )}
        {runtimeFeatures.hideRegister ? (
          <Route
            path="/register"
            element={
              <Navigate
                to={localSessionEnabled ? "/agent/chat" : "/login"}
                replace
              />
            }
          />
        ) : (
          <Route path="/register" element={<SigninDashboard />}>
            <Route index element={<SigninRegister />} />
          </Route>
        )}
        <Route
          path="/oauth/feishu/callback"
          element={<DataSourceFeishuCallback />}
        />
        <Route
          path="/oauth/notion/data-source/callback"
          element={<DataSourceFeishuCallback provider="notion" />}
        />
        <Route
          path="/oauth/notion/callback"
          element={<DataSourceFeishuCallback provider="notion" />}
        />
        <Route
          path="/oauth/github/data-source/callback"
          element={<DataSourceFeishuCallback provider="github" />}
        />
        <Route
          path="/oauth/github/callback"
          element={<DataSourceFeishuCallback provider="github" />}
        />
        <Route
          path="/oauth/googledrive/data-source/callback"
          element={<DataSourceFeishuCallback provider="googledrive" />}
        />
        <Route
          path="/loginTransition"
          element={
            localSessionEnabled ? (
              <Navigate to="/agent/chat" replace />
            ) : (
              <LoginTransition />
            )
          }
        />
        <Route path="/workflow-runs/:sessionId/embed" element={<WorkflowRunEmbedPage />} />
        <Route
          path="/"
          element={(
            <RAGComponentProvider>
              <MainLayout />
            </RAGComponentProvider>
          )}
        >
          <Route path="workflow-runs/:sessionId" element={<WorkflowRunPage />} />
          <Route path="workflow-runs/:sessionId/pptx/:slotId" element={<PptxPreviewPage />} />
          <Route index element={<Navigate to="/agent/chat" replace />} />
          <Route path="agent/chat" element={<ChatApp />}>
            <Route index element={<ChatHomeRedirect />} />
            <Route path="home" element={<Home />} />
            {/* Conversation detail URLs survive a full browser reload. */}
            <Route path="home/:conversationId" element={<Home />} />
            <Route path="groups/:groupId" element={<ConversationGroupPage />} />
            <Route path="cases" element={<ShowcaseGalleryPage />} />
            <Route path="cases/knowledge-explainer" element={<Navigate to={TOPIC_EXPLAINER_PATH} replace />} />
            <Route path="cases/:caseId" element={<ShowcaseDetailPage />} />
          </Route>
          <Route path="lib/knowledge" element={<KnowledgeApp />}>
            <Route index element={<Navigate to="list" replace />} />
            <Route path="list" element={<KnowledgeList />} />
            {runtimeFeatures.hideUserGroupSurfaces ? (
              <Route
                path="auth/:id"
                element={<Navigate to="/lib/knowledge/list" replace />}
              />
            ) : (
              <Route path="auth/:id" element={<KnowledgeAuth />} />
            )}
            <Route path="paper-preview" element={<PaperPreview />} />
            <Route path="detail/:id" element={<KnowledgeDetail />} />
            <Route
              path="knowledge/:knowledgeBaseId/:knowledgeId"
              element={<Knowledge />}
            />
          </Route>
          <Route path="dataset-management" element={<DatasetListPage />} />
          {isVocabularyEnabled() ? <Route path="lib/vocabulary" element={<VocabularyPage />} /> : null}
          <Route
            path="dataset-management/:datasetId"
            element={<DatasetDetailPage />}
          />
          <Route path="databases" element={<DatabaseConnectionsPage />} />
          <Route path="channels" element={<TerminalConnectionPage />} />
          <Route
            path="channels/wechat"
            element={<Navigate to="/channels?provider=wechat" replace />}
          />
          <Route
            path="channels/feishu"
            element={<Navigate to="/channels?provider=feishu" replace />}
          />
          <Route path="document-directories" element={<DocumentDirectoriesPage />} />
          <Route path="document-directories/:directoryId" element={<DocumentDirectoriesPage />} />
          <Route path="cloud-documents" element={<CloudDocumentsLayout />}>
            <Route index element={<CloudDocumentsPage />} />
            <Route path="mail" element={<EmailConnectionPage />} />
            <Route path="local" element={<LocalDataSourcePage />} />
            <Route path="feishu" element={<FeishuAccountPage />} />
            <Route path="github" element={<GitHubAccountPage />} />
            <Route path="wechat-official-account" element={<WeChatOfficialAccountPage />} />
            <Route path="google-drive" element={<GoogleDriveConnectionPage />} />
            <Route path="docs/feishu-setup" element={<FeishuSetupGuide />} />
            <Route path="docs/github-setup" element={<GitHubSetupGuide />} />
            <Route path="docs/obsidian-setup" element={<ObsidianSetupGuide />} />
            <Route path="docs/wechat-official-account-setup" element={<WeChatSetupGuide />} />
            <Route path="docs/notion-setup" element={<NotionSetupGuide />} />
            <Route path="docs/google-drive-setup" element={<GoogleDriveSetupGuide />} />
          </Route>
          <Route path="model-providers" element={<Navigate to="/settings?section=model_defaults" replace />} />
          <Route path="model-providers/default-services" element={<Navigate to="/settings?section=model_defaults" replace />} />
          <Route path="model-providers/models" element={<Navigate to="/settings?section=models&view=providers" replace />} />
          <Route path="model-providers/document-parsing" element={<Navigate to="/settings?section=model_defaults&service=parsing" replace />} />
          <Route path="model-providers/tools" element={<Navigate to="/settings?section=system_tools" replace />} />
          <Route path="model-providers/external-services" element={<Navigate to="/settings?section=model_defaults" replace />} />
          <Route path="model-providers/cloud-documents" element={<Navigate to="/cloud-documents" replace />} />
          <Route path="model-providers/cloud-documents/mail" element={<Navigate to="/cloud-documents/mail" replace />} />
          <Route path="model-providers/cloud-documents/local" element={<Navigate to="/cloud-documents/local" replace />} />
          <Route path="model-providers/cloud-documents/feishu" element={<Navigate to="/cloud-documents/feishu" replace />} />
          <Route path="model-providers/cloud-documents/wechat-official-account" element={<Navigate to="/cloud-documents/wechat-official-account" replace />} />
          <Route path="model-providers/cloud-documents/google-drive" element={<Navigate to="/cloud-documents/google-drive" replace />} />
          <Route path="model-providers/cloud-documents/docs/feishu-setup" element={<Navigate to="/cloud-documents/docs/feishu-setup" replace />} />
          <Route path="model-providers/cloud-documents/docs/wechat-official-account-setup" element={<Navigate to="/cloud-documents/docs/wechat-official-account-setup" replace />} />
          <Route path="model-providers/cloud-documents/docs/notion-setup" element={<Navigate to="/cloud-documents/docs/notion-setup" replace />} />
          <Route path="model-providers/cloud-documents/docs/google-drive-setup" element={<Navigate to="/cloud-documents/docs/google-drive-setup" replace />} />
          <Route path="memory-management" element={<MemoryManagement />}>
            <Route index element={<MemoryManagementListPage />} />
            <Route
              path="tools"
              element={<Navigate to="/settings?section=system_tools" replace />}
            />
            <Route path="skills" element={<MemoryManagementListPage />} />
            <Route path="skills/:itemId" element={<MemorySkillDetailPage />} />
            <Route path="experience" element={<MemoryManagementListPage />} />
            <Route
              path="experience/:itemId"
              element={
                <Navigate to="/memory-management/experience" replace />
              }
            />
            <Route path="glossary" element={<MemoryManagementListPage />} />
            <Route
              path="glossary/:itemId"
              element={<MemoryGlossaryDetailPage />}
            />
            <Route
              path="review/experience/:itemId"
              element={
                <Navigate to="/memory-management/experience" replace />
              }
            />
            <Route path="review/:tab/:itemId" element={<MemoryReviewPage />} />
          </Route>
          <Route path="memory-management/skills/cloud/:resourceId" element={<CloudResourceDetailPage resourceType="skill" />} />
          <Route path="memory-management/workflows" element={<Navigate to="/memory-management/skills?skillView=workflows" replace />} />
          <Route path="memory-management/workflows/builtin/:workflowId" element={<BuiltinWorkflowDetailPage />} />
          <Route path="memory-management/workflows/cloud/:resourceId" element={<CloudResourceDetailPage resourceType="workflow" />} />
          <Route path="memory-management/workflows/published/:workflowRef" element={<PublishedWorkflowDetailPage />} />
          <Route path="memory-management/workflows/conversations/:sessionId/versions/:versionId" element={<WorkflowConversationVersionPage />} />
          <Route path="memory-management/workflows/:workflowId" element={<WorkflowDetailPage />} />
          {runtimeFeatures.hideEvo ? (
            <Route
              path="self-evolution/*"
              element={<Navigate to="/agent/chat" replace />}
            />
          ) : (
            <>
              <Route
                path="self-evolution"
                element={<SelfEvolutionHomePage />}
              />
              <Route
                path="self-evolution/algorithms"
                element={<SelfEvolutionAlgorithmManagementPage />}
              />
              <Route
                path="self-evolution/algorithms/routing-strategy"
                element={<SelfEvolutionRoutingStrategyPage />}
              />
              <Route
                path="self-evolution/algorithms/traffic-stats"
                element={<SelfEvolutionTrafficStatsPage />}
              />
              <Route
                path="self-evolution/detail/:threadId/observation/:kind"
                element={<SelfEvolutionObservationPage />}
              />
              <Route
                path="self-evolution/detail/:threadId"
                element={<SelfEvolutionDetailPage />}
              />
              <Route
                path="self-evolution/:threadId/observation/:kind"
                element={<SelfEvolutionObservationPage />}
              />
              <Route
                path="self-evolution/:threadId"
                element={<SelfEvolutionDetailPage />}
              />
            </>
          )}
          <Route path="task-center" element={<TaskCenterPage />} />
          <Route
            path="settings/agent-integrations"
            element={<Navigate to="/settings?section=assistants" replace />}
          />
          <Route path="settings" element={<SettingsPage />} />
        </Route>
        {runtimeFeatures.hideCloudAdmin ? (
          <Route
            path="/admin/*"
            element={<Navigate to="/agent/chat" replace />}
          />
        ) : (
          <Route path="/admin" element={<AdminLayout />}>
            <Route index element={<Navigate to="groups" replace />} />
            <Route path="users" element={<UserManagement />} />
            <Route path="groups" element={<GroupManagement />} />
            <Route path="groups/:id" element={<GroupDetail />} />
          </Route>
        )}
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      </Suspense>
    </ConfigProvider>
  );
}
