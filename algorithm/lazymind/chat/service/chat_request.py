from __future__ import annotations

from typing import Any, Dict, List, Literal, Optional, Union

from pydantic import BaseModel, ConfigDict, Field, field_validator

from lazymind.chat.config import DEFAULT_CHAT_DATASET


TOPIC_EXPLAINER_PROFILE = 'topic_explainer'


class ChatMessageOptions(BaseModel):
    query: str
    user_query: Optional[str] = None
    history: Optional[List[Dict[str, Any]]] = None
    files: Optional[Dict[str, List[str]]] = None
    current_turn_seq: Optional[int] = None


class ChatConversationOptions(BaseModel):
    session_id: str = 'session_id'
    run_id: Optional[str] = None
    # Core history row paired with run_id to authorize the active main-chat run.
    history_id: Optional[str] = None
    conversation_id: Optional[str] = None
    user_id: Optional[str] = None
    mode: Optional[str] = 'auto'
    agent_profile: str = ''
    surface: Optional[str] = None
    intent_context: Optional[Dict[str, Any]] = None

    @field_validator('agent_profile')
    @classmethod
    def normalize_agent_profile(cls, value: str) -> str:
        return TOPIC_EXPLAINER_PROFILE if value == 'knowledge_explainer' else value


class ChatRetrievalOptions(BaseModel):
    filters: Optional[Dict[str, Any]] = None
    databases: Optional[List[Dict[str, Any]]] = None
    dataset: Optional[str] = DEFAULT_CHAT_DATASET


class ChatRuntimeOptions(BaseModel):
    tool_policy: Literal['default', 'sidechat_readonly'] = 'default'
    source_reference: Optional[str] = None
    debug: Optional[bool] = False
    reasoning: Optional[bool] = False
    thinking_depth: str = 'medium'
    priority: Optional[int] = None
    environment_context: Optional[Dict[str, Any]] = None
    llm_config: Optional[Dict[str, Any]] = None
    model_fallback_current_id: str = ''
    model_fallback_candidates: List[Dict[str, Any]] = Field(default_factory=list, repr=False)
    model_fallback_initial_switch: Optional[Dict[str, Any]] = Field(default=None, repr=False)
    ocr_config: Optional[Dict[str, Any]] = None
    tool_config: Optional[Dict[str, Union[str, List[str]]]] = None
    mcp_config: Optional[List[Dict[str, Any]]] = None
    mcp_capabilities: Optional[List[Dict[str, Any]]] = None
    system_mcp_config: Optional[List[Dict[str, Any]]] = None
    context_usage_preview: bool = False
    context_prompt_export: bool = False
    context_preview_allow_llm_routing: bool = False
    skip_sensitive_filter: bool = False
    mail_draft_confirm_id: Optional[str] = None
    mail_draft_confirm_revision: Optional[int] = None
    mail_draft_patch: Optional[Dict[str, Any]] = None
    mail_mailbox_confirm: Optional[str] = None
    mail_mailbox_confirm_draft_id: Optional[str] = None
    user_env_vars: Dict[str, str] = Field(default_factory=dict)


class ChatPersonalizationOptions(BaseModel):
    use_memory: Optional[bool] = True


class ChatAgentOptions(BaseModel):
    document_directories_enabled: bool = False
    document_directories_generation: int = 0
    enable_tool_retrieval: bool = False
    disabled_tools: Optional[List[str]] = None
    available_skills: Optional[List[str]] = None
    searchable_skills: Optional[List[str]] = None
    excluded_skills: List[str] = Field(default_factory=list)
    loaded_skills: List[Dict[str, Any]] = Field(default_factory=list)
    has_subagents: Optional[bool] = False
    enable_subagent: Optional[bool] = None


class ChatWorkflowOptions(BaseModel):
    clarification: Optional[Dict[str, Any]] = None
    enable_workflow: Optional[bool] = None
    workflow_context: Optional[Dict[str, Any]] = None
    catalog: List[Dict[str, Any]] = Field(default_factory=list)
    disabled_builtin_workflows: List[str] = Field(default_factory=list)
    allowed_workflow_refs: List[str] = Field(default_factory=list)
    activations: List[Dict[str, Any]] = Field(default_factory=list)


class ExplicitResourceBindingsOptions(BaseModel):
    skill_names: List[str] = Field(default_factory=list)
    knowledge_base_ids: List[str] = Field(default_factory=list)
    workflow_refs: List[str] = Field(default_factory=list)
    mentions: List[Dict[str, str]] = Field(default_factory=list)


class WorkspaceContext(BaseModel):
    model_config = ConfigDict(frozen=True)

    workspace_id: str
    root: str = ''
    directory_identity: str = ''
    workspace_version: int
    permission_mode: Literal['always_ask', 'ask_as_needed', 'allow_all']
    permission_version: int
    opaque_tool_grants: frozenset[str] = frozenset()


class ChatRequest(BaseModel):
    local_runtime: bool = Field(default=True, strict=True)
    message: ChatMessageOptions
    conversation: ChatConversationOptions = Field(default_factory=ChatConversationOptions)
    retrieval: ChatRetrievalOptions = Field(default_factory=ChatRetrievalOptions)
    runtime: ChatRuntimeOptions = Field(default_factory=ChatRuntimeOptions)
    personalization: ChatPersonalizationOptions = Field(default_factory=ChatPersonalizationOptions)
    agent: ChatAgentOptions = Field(default_factory=ChatAgentOptions)
    workflow: ChatWorkflowOptions = Field(default_factory=ChatWorkflowOptions)
    model_context: Optional[Dict[str, Any]] = None
    workspace_context: Optional[WorkspaceContext] = None
    document_context: Optional[Dict[str, Any]] = None

    explicit_resource_bindings: ExplicitResourceBindingsOptions = Field(
        default_factory=ExplicitResourceBindingsOptions,
    )
