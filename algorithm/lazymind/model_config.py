import os
import re
from copy import deepcopy
from functools import lru_cache
from pathlib import Path
from typing import Any, Dict, Optional
from urllib.parse import urlsplit

import yaml
from lazyllm.tools.agent.skill_manager import SkillManager as LazySkillManager

# Maps runtime_models.yaml type values to _dynamic_module_slot names used by
# _DynamicSourceRouterMixin subclasses (OnlineChatModule / OnlineEmbeddingModule).
_TYPE_TO_SLOT: Dict[str, str] = {
    'llm': 'chat',
    'chat': 'chat',
    'vlm': 'chat',
    'embed': 'embed',
    'rerank': 'embed',
    'cross_modal_embed': 'embed',
    'stt': 'multimodal',
    'tts': 'multimodal',
    'text2image': 'multimodal',
    'image_editing': 'multimodal',
    'text2video': 'multimodal',
}


def resolve_request_api_keys(model_config: Dict[str, Any]) -> Dict[str, Any]:
    '''Preserve the backend-selected key; legacy pools use their first key.

    Supplier activation is authoritative in Core. This compatibility boundary
    never rotates keys or changes the caller's durable model configuration.
    '''
    resolved: Dict[str, Any] = {}
    for role, role_cfg in model_config.items():
        if not isinstance(role_cfg, dict) or 'api_key' not in role_cfg:
            resolved[role] = role_cfg
            continue
        config = dict(role_cfg)
        raw = config.get('api_key')
        values = [raw] if isinstance(raw, str) else raw or []
        if not isinstance(values, (list, tuple)) or any(not isinstance(value, str) for value in values):
            raise TypeError('api_key must be text or a sequence of text values')
        lines = (line.strip() for value in values for line in value.splitlines())
        config['api_key'] = next((line for line in lines if line), '')
        resolved[role] = config
    return resolved


def _role_entry(entries: Any) -> Optional[Dict[str, Any]]:
    '''Normalize a role block from runtime_models yaml (dict or single-item list).'''
    if isinstance(entries, list):
        return entries[0] if entries else None
    return entries if isinstance(entries, dict) else None


def role_has_runtime_source(role_cfg: Any) -> bool:
    if not isinstance(role_cfg, dict):
        return False
    return bool(
        str(role_cfg.get('source') or '').strip()
        or str(role_cfg.get('model') or '').strip()
        or str(role_cfg.get('base_url') or '').strip()
    )


def prefer_evolution_or_chat_llm(model_configs: Dict[str, Any] | None) -> Dict[str, Any]:
    '''Use evo_llm as the llm role when it is configured; otherwise keep chat llm.'''
    configs = dict(model_configs or {})
    evo = configs.get('evo_llm')
    if role_has_runtime_source(evo):
        configs['llm'] = dict(evo)
        return configs
    return configs


def is_model_role_available(role: str, *, config_path: Optional[str] = None) -> bool:
    '''Return whether a model role is configured and injectable for the current request.

    Static roles (source != dynamic) are available when declared in runtime_models.
    Dynamic roles require an injected provider source; a model or URL alone cannot route.
    '''
    entry = _role_entry(load_model_config(config_path or get_config_path()).get(role))
    if not entry:
        return False
    if (entry.get('source') or '').lower() != 'dynamic':
        return True
    import lazyllm
    dynamic_cfg = lazyllm.globals['config'].get('dynamic_model_configs') or {}
    buckets = dynamic_cfg.get(role) or {}
    return any(
        str(v.get('source') or '').strip()
        for v in buckets.values()
        if isinstance(v, dict)
    )


def get_model_role_runtime_identity(
    role: str, *, config_path: Optional[str] = None,
) -> Dict[str, str]:
    '''Return the provider/model identity selected for a runtime role.

    This intentionally exposes only non-secret routing metadata. Dynamic roles
    read the request-scoped injected bucket; static roles read runtime_models.
    API keys and endpoint URLs are never returned.
    '''
    entry = _role_entry(load_model_config(config_path or get_config_path()).get(role))
    if not entry:
        return {'role': role, 'source': '', 'model': ''}

    source = str(entry.get('source') or '').strip()
    if source.lower() != 'dynamic':
        return {
            'role': role,
            'source': source,
            'model': str(entry.get('model') or entry.get('name') or '').strip(),
        }

    import lazyllm
    dynamic_cfg = lazyllm.globals['config'].get('dynamic_model_configs') or {}
    buckets = dynamic_cfg.get(role) or {}
    role_type = str(entry.get('type') or 'llm').lower()
    preferred_slot = _TYPE_TO_SLOT.get(role_type, 'chat')
    selected = buckets.get(preferred_slot)
    if not isinstance(selected, dict):
        selected = next(
            (value for value in buckets.values() if isinstance(value, dict)),
            {},
        )
    return {
        'role': role,
        'source': str(selected.get('source') or '').strip(),
        'model': str(selected.get('model') or '').strip(),
    }


def get_config_path() -> str:
    '''Return the active runtime_models config file path as a string.

    Controlled entirely by LAZYMIND_MODEL_CONFIG_PATH.  Shorthand aliases
    are accepted in addition to an explicit file path:

        inner    → runtime_models.inner.yaml   (intranet / on-prem deployment)
        online   → runtime_models.online.yaml  (public cloud API deployment)
        dynamic  → runtime_models.yaml         (fully dynamic, key injected per request)

    If inner is selected and a sibling gitignored runtime_models.local.yaml
    exists, that file is used instead so machine overrides stay out of git.

    Alias resolution is handled by algorithm/config.py (Config alias mechanism),
    so config['model_config_path'] always contains the resolved absolute path.
    '''
    from lazymind.config import apply_local_model_config_override, config as _cfg
    return apply_local_model_config_override(_cfg['model_config_path'])


def load_model_config(config_path: str | None = None, *, expand_env: bool = False) -> Dict[str, Any]:
    '''Load and return the raw model config dict (yaml parsed).

    When config_path is None, falls back to the path resolved by get_config_path()
    (controlled by LAZYMIND_MODEL_CONFIG_PATH).

    If expand_env is True, environment variables in ${VAR} or $VAR format
    are replaced with their values from os.environ.
    '''
    with Path(config_path or get_config_path()).open(encoding='utf-8') as f:
        raw = yaml.safe_load(f) or {}
    if expand_env:
        raw = _deep_expand_env(raw)
    return raw


def extract_skill_fs_source(path: Any) -> str:
    raw = str(path or '').strip()
    if not raw:
        return 'file'
    protocol = LazySkillManager._extract_protocol(raw)
    if protocol == 'remote':
        return 'remote'
    return protocol or 'file'


@lru_cache(maxsize=1)
def get_dynamic_role_slot_map(config_path: Optional[str] = None) -> Dict[str, str]:
    '''Return a mapping of {role_name: slot} for all roles with source=dynamic.

    slot is the _dynamic_module_slot value used by the corresponding online module
    class ('chat' for OnlineChatModule, 'embed' for OnlineEmbeddingModule).

    Example result for the default runtime_models.yaml:
        {
            'llm':        'chat',
            'reranker':   'embed',
            'embed_main': 'embed',
        }

    When config_path is None, reads from get_config_path() (LAZYMIND_MODEL_CONFIG_PATH).
    '''
    raw = load_model_config(config_path or get_config_path())
    result: Dict[str, str] = {}
    for role, entries in raw.items():
        entry = _role_entry(entries)
        if not entry or (entry.get('source') or '').lower() != 'dynamic':
            continue
        role_type = (entry.get('type') or 'llm').lower()
        slot = _TYPE_TO_SLOT.get(role_type, 'chat')
        result[role] = slot
    return result


def coerce_bool(value: Any) -> Optional[bool]:
    '''Normalize a value to bool, handling string representations from HTTP JSON.

    JSON booleans deserialize correctly (true -> True), but if the client sends
    a string (e.g. "true", "false", "1", "0") we handle that too.
    Returns None when value is None so callers can distinguish "not provided".
    '''
    if value is None: return None
    if isinstance(value, int): return bool(value)  # bool is subclass of int
    if isinstance(value, str): return value.strip().lower() not in ('false', '0', 'no', '')
    return bool(value)


def _api_key_state(value: Any) -> str:
    return 'set' if value else 'empty'


def summarize_model_config_for_log(model_config: Optional[Dict[str, Any]]) -> str:
    '''Return a deterministic, API-key-safe summary for model_config logs.'''
    if not model_config:
        return 'roles=[]'

    parts = []
    for role in sorted(str(k) for k in model_config.keys()):
        role_cfg = model_config.get(role)
        if not isinstance(role_cfg, dict):
            parts.append(f'{role}(type={type(role_cfg).__name__})')
            continue
        fields = [
            f'source={role_cfg.get("source", "")}',
            f'model={role_cfg.get("model", "")}',
            f'base_url={role_cfg.get("base_url", "")}',
            f'api_key={_api_key_state(role_cfg.get("api_key"))}',
        ]
        if 'skip_auth' in role_cfg:
            fields.append(f'skip_auth={coerce_bool(role_cfg.get("skip_auth"))}')
        parts.append(f'{role}(' + ', '.join(fields) + ')')
    return f'roles={sorted(str(k) for k in model_config.keys())} ' + '; '.join(parts)


# Maps frontend model_key values to runtime_models.yaml role names.
_MODEL_CONFIG_ROLE_ALIASES: Dict[str, str] = {
    'stt': 'speech_to_text',
    'text2image': 'image_generator',
    'image_editing': 'image_editor',
    'text2video': 'video_generator',
}


def _normalize_model_config(model_config: Optional[Dict[str, Any]]) -> Optional[Dict[str, Any]]:
    if not model_config:
        return model_config
    normalized: Dict[str, Any] = {}
    for role, role_cfg in model_config.items():
        target = _MODEL_CONFIG_ROLE_ALIASES.get(role, role)
        if target in normalized:
            continue
        normalized[target] = role_cfg
    return _mirror_image_roles(normalized)


def _clone_role_cfg_with_type(role_cfg: Any, role_type: str) -> Any:
    if not isinstance(role_cfg, dict):
        return role_cfg
    mirrored = dict(role_cfg)
    mirrored['type'] = role_type
    return mirrored


def _mirror_image_roles(model_config: Dict[str, Any]) -> Dict[str, Any]:
    '''Unidirectional mirror: editable image_editor also fills image_generator.

    - image_editor only → also inject image_generator (same model, type=text2image)
    - image_generator only → keep generator only (do not invent an editor)
    - both present → leave each role as configured
    '''
    normalized = dict(model_config)
    has_generator = 'image_generator' in normalized
    has_editor = 'image_editor' in normalized
    if has_editor and not has_generator:
        normalized['image_generator'] = _clone_role_cfg_with_type(
            normalized['image_editor'],
            'text2image',
        )
    return normalized


def _enrich_role_types(model_config: Dict[str, Any]) -> Dict[str, Any]:
    yaml_cfg = load_model_config()
    enriched: Dict[str, Any] = {}
    for role, role_cfg in model_config.items():
        if not isinstance(role_cfg, dict):
            enriched[role] = role_cfg
            continue
        merged = dict(role_cfg)
        entry = _role_entry(yaml_cfg.get(role))
        if entry:
            if not merged.get('type'):
                merged['type'] = entry.get('type')
            yaml_tokens = entry.get('max_input_tokens')
            if yaml_tokens is not None and 'max_input_tokens' not in merged:
                merged['max_input_tokens'] = yaml_tokens
        # The pinned SiliconFlow reranker inherits the embedding URL suffix.
        # Pass its explicit task endpoint so dynamic requests cannot go to
        # /embeddings. Keep the supplied origin, proxy path and API version.
        base_url = merged.get('base_url')
        kind = str(merged.get('type') or ('rerank' if role == 'reranker' else '')).strip().lower()
        if str(merged.get('source') or '').strip().lower() == 'siliconflow' and kind == 'rerank' and base_url:
            parsed = urlsplit(base_url)
            if (parsed.scheme in {'http', 'https'} and parsed.netloc
                    and not any((parsed.username, parsed.password, parsed.query, parsed.fragment))):
                path = parsed.path.rstrip('/')
                if not path.endswith('/rerank'):
                    path += '/rerank'
                merged['base_url'] = parsed._replace(path=path).geturl()
        enriched[role] = merged
    return enriched


def _select_chat_transport(model_config: Dict[str, Any]) -> Dict[str, Any]:
    selected = {}
    for role, config in model_config.items():
        if not isinstance(config, dict):
            selected[role] = config
            continue
        config = dict(config)
        if (config.get('source') == 'openai'
                and config.get('type', 'llm') in ('llm', 'chat', 'vlm')
                and re.match(r'^gpt-6(?:[.-]|$)', str(config.get('model') or ''))
                and urlsplit(config.get('base_url') or 'https://api.openai.com').hostname == 'api.openai.com'):
            config['source'] = 'openai_responses'
        selected[role] = config
    return selected


def inject_model_config(model_config: Optional[Dict[str, Any]], *, request_public_thinking_summary=False) -> None:
    '''Inject per-request model configuration into lazyllm globals.

    Delegates to lazyllm.module.llms.model_config_inject. Kept here for
    backward compatibility and Lazymind-specific role alias normalization.
    '''
    from lazyllm.module.llms.model_config_inject import inject_model_config as _lazyllm_inject
    normalized = _normalize_model_config(model_config)
    if isinstance(normalized, dict):
        normalized = _enrich_role_types(normalized)
        normalized = resolve_request_api_keys(normalized)
    import lazyllm
    # Preserve the selected request configuration for remote Document calls, including
    # workflow actions that do not build a chat agentic_config. Empty requests must
    # replace prior routing state rather than inheriting another request's models.
    lazyllm.globals['lazymind_request_model_config'] = deepcopy(normalized or {})
    lazyllm.globals['config'].pop('dynamic_model_configs', None)
    _lazyllm_inject(_select_chat_transport(normalized) if isinstance(normalized, dict) else normalized)
    from lazymind.embedding_options import configure_embedding_options
    from lazymind.provider_request import configure_request_advanced
    configure_embedding_options(normalized)
    configure_request_advanced(normalized, request_public_thinking_summary=request_public_thinking_summary)
    if isinstance(normalized, dict):
        import lazyllm
        # LazyLLM routing drops capability metadata; retain only these safe fields per request.
        lazyllm.globals['lazymind_model_capabilities'] = {
            role: {key: value[key] for key in ('type', 'vision', 'features') if key in value}
            for role, value in normalized.items() if isinstance(value, dict)
        }
    else:
        import lazyllm
        lazyllm.globals['lazymind_model_capabilities'] = {}


def _expand_env(value: str) -> str:
    """Expand ${VAR} and $VAR patterns in a string using environment variables."""
    def replacer(m: re.Match) -> str:
        var = m.group(1) or m.group(2)
        return os.environ.get(var, m.group(0))
    return re.sub(r'\$\{(\w+)\}|\$(\w+)', replacer, value)


def _deep_expand_env(obj: Any) -> Any:
    """Recursively expand environment variables in a dict/list/string structure."""
    if isinstance(obj, dict):
        return {k: _deep_expand_env(v) for k, v in obj.items()}
    if isinstance(obj, list):
        return [_deep_expand_env(v) for v in obj]
    if isinstance(obj, str):
        return _expand_env(obj)
    return obj
