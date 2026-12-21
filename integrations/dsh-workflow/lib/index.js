import { createHash, createHmac, randomUUID, timingSafeEqual } from "node:crypto";
import { open, readFile, stat, unlink } from "node:fs/promises";
import { execFile } from "node:child_process";
import { isAbsolute } from "node:path";
import { setTimeout as setTimeout$1 } from "node:timers/promises";

//#region ../workflow-agent-core/src/protocol.ts
const WORKFLOW_OPERATIONS = new Set([
	"list",
	"get",
	"input_import",
	"input_get",
	"input_answer",
	"start",
	"state",
	"session_list",
	"session_stop",
	"session_resume",
	"step_begin",
	"step_claim",
	"step_resume",
	"step_complete",
	"artifact_publish",
	"artifact_list",
	"artifact_get",
	"tool_list",
	"tool_call",
	"generation_claim",
	"generation_respond"
]);
function workflowOperationName(value) {
	return WORKFLOW_OPERATIONS.has(value) ? value : null;
}
function object(value) {
	return typeof value === "object" && value !== null && !Array.isArray(value) ? value : null;
}
function interaction(value, trustedOrigin) {
	const result = object(object(value)?.structuredContent);
	const fields = typeof result?.session_id === "string" ? result : object(result?.state);
	if (!fields || typeof fields.session_id !== "string" || !fields.session_id || typeof fields.interaction_url !== "string") return null;
	try {
		const url = new URL(fields.interaction_url);
		if (!["http:", "https:"].includes(url.protocol) || url.username || url.password || url.hash || url.search) return null;
		if (trustedOrigin && url.origin !== new URL(trustedOrigin).origin) return null;
		if (url.pathname !== `/workflow-runs/${encodeURIComponent(fields.session_id)}`) return null;
		return {
			runId: fields.session_id,
			url: url.href
		};
	} catch {
		return null;
	}
}
function readControl(value) {
	const fields = object(object(value)?.structuredContent);
	const control = object(fields?.control) ?? object(object(fields?.state)?.control);
	const admission = object(control?.admission);
	if (control?.protocol !== "workflow.control.v1" || typeof control.session_id !== "string" || !Number.isSafeInteger(control.state_version) || typeof control.continuation !== "string" || typeof admission?.can_begin !== "boolean") return null;
	return control;
}

//#endregion
//#region ../workflow-agent-core/src/transport-errors.ts
var BridgeError = class extends Error {
	constructor(code, message, status) {
		super(message);
		this.code = code;
		this.status = status;
	}
};
function isHostAuthorizationError(error) {
	return error instanceof BridgeError && (error.status === 401 || [
		"HOST_PAIRING_MISSING",
		"HOST_PAIRING_DISABLED",
		"HOST_ACCOUNT_MISMATCH",
		"HOST_CREDENTIAL_MISMATCH",
		"HOST_PAIRING_INVALID",
		"HOST_PAIRING_UNREADABLE"
	].includes(error.code));
}

//#endregion
//#region ../workflow-agent-core/src/request-retry.ts
const pairingIssues = {
	HOST_PAIRING_MISSING: "pairing_required",
	HOST_PAIRING_DISABLED: "pairing_disabled",
	HOST_ACCOUNT_MISMATCH: "pairing_account_mismatch",
	HOST_CREDENTIAL_MISMATCH: "pairing_credential_mismatch",
	HOST_PAIRING_INVALID: "pairing_invalid",
	HOST_PAIRING_UNREADABLE: "pairing_unreadable"
};
var RequestRetry = class {
	failures = 0;
	retryAt = 0;
	observation;
	resetBackoff() {
		this.failures = 0;
		this.retryAt = 0;
	}
	succeeded() {
		this.resetBackoff();
		this.observeSuccess();
	}
	observeSuccess() {
		this.observation = {
			checked_at: Date.now(),
			issue: ""
		};
	}
	failed(error) {
		const now = Date.now();
		const authorization = isHostAuthorizationError(error);
		const previous = this.observation?.issue;
		const issue = authorization ? Object.hasOwn(pairingIssues, error.code) ? pairingIssues[error.code] : "lazymind_auth_required" : previous || "lazymind_unavailable";
		const delay = authorization ? 3e4 : Math.min(3e4, 1e3 * 2 ** Math.min(this.failures, 5));
		this.failures++;
		this.retryAt = now + delay;
		this.observation = {
			checked_at: now,
			issue
		};
		return {
			authorization,
			issue
		};
	}
};
function requestErrorCode(error) {
	return error instanceof BridgeError && /^[A-Z][A-Z0-9_]{0,63}$/.test(error.code) ? error.code : "BRIDGE_UNAVAILABLE";
}
function waitUntil(at, signal) {
	return new Promise((resolve, reject) => {
		if (signal.aborted) {
			reject(signal.reason);
			return;
		}
		const abort = () => {
			clearTimeout(timer);
			reject(signal.reason);
		};
		const timer = setTimeout(() => {
			signal.removeEventListener("abort", abort);
			resolve();
		}, Math.max(0, at - Date.now()));
		signal.addEventListener("abort", abort, { once: true });
	});
}

//#endregion
//#region ../workflow-agent-core/src/transport.ts
var HostBridge = class {
	base;
	constructor(url, pairing, actionHeaders) {
		this.pairing = pairing;
		this.actionHeaders = actionHeaders;
		const parsed = new URL(url);
		if (!["http:", "https:"].includes(parsed.protocol) || ![
			"localhost",
			"127.0.0.1",
			"[::1]"
		].includes(parsed.hostname) || parsed.username || parsed.password || parsed.search || parsed.hash) throw new Error("Workflow Bridge must be a loopback URL without credentials");
		this.base = parsed.href.replace(/\/$/, "") + "/v1/workflow-host";
	}
	async request(path, signal, body, headers) {
		return this.requestURL(this.base + path, signal, body, headers);
	}
	async requestURL(url, signal, body, headers) {
		const response = await fetch(url, {
			method: body === void 0 ? "GET" : "POST",
			redirect: "error",
			signal: AbortSignal.any([signal, AbortSignal.timeout(15e3)]),
			headers: {
				...headers,
				Authorization: `Bearer ${this.pairing.token}`,
				"X-LazyMind-Connector-Id": this.pairing.connector_id,
				...body === void 0 ? {} : { "content-type": "application/json" }
			},
			...body === void 0 ? {} : { body: JSON.stringify(body) }
		});
		const decoded = await response.json().catch(() => {
			if (!response.ok) return {};
			throw new Error("Invalid Workflow Bridge response");
		});
		const value = decoded && typeof decoded === "object" && !Array.isArray(decoded) ? decoded : {};
		if (!response.ok) throw new BridgeError(typeof value.code === "string" ? value.code : "BRIDGE_ERROR", typeof value.error === "string" ? value.error : "Workflow Bridge request failed", response.status);
		return value;
	}
	async reportHeartbeat(headers, signal) {
		await this.request("/heartbeat", signal, {}, headers);
	}
	async syncConversation(snapshot, signal) {
		await this.request("/conversation", signal, snapshot);
	}
	async bind(runId, driver, signal) {
		return (await this.request("/bind", signal, {
			run_id: runId,
			driver_session_id: driver
		})).control;
	}
	async state(runId, signal) {
		return (await this.request(`/runs/${encodeURIComponent(runId)}/control`, signal)).control;
	}
	async actions(after, signal, readLogs = false) {
		const query = new URLSearchParams();
		if (after) query.set("after", after);
		if (readLogs) query.set("log_export", "1");
		return this.request(query.size ? `/actions?${query}` : "/actions", signal, void 0, await this.actionHeaders?.(signal));
	}
	async logResult(id, entries, signal) {
		await this.request(`/logs/${encodeURIComponent(id)}`, signal, entries);
	}
	async action(id, signal) {
		return this.request(`/actions/${encodeURIComponent(id)}`, signal);
	}
	async claim(id, instanceId, signal) {
		return this.request(`/actions/${encodeURIComponent(id)}/claim`, signal, { instance_id: instanceId });
	}
	async settle(id, instanceId, token, status, seq, error, signal) {
		await this.request(`/actions/${encodeURIComponent(id)}/settle`, signal, {
			instance_id: instanceId,
			dispatch_token: token,
			status,
			native_event_seq: seq,
			error
		});
	}
	lookupBinding(provider) {
		const retries = /* @__PURE__ */ new WeakMap();
		return async (chatId, signal) => {
			signal.throwIfAborted();
			let retry = retries.get(signal);
			if (!retry) {
				retry = new RequestRetry();
				retries.set(signal, retry);
			}
			try {
				const url = new URL(`/v1/${provider}/presentation`, this.base);
				url.searchParams.set("session_id", chatId);
				const response = await this.requestURL(url, signal);
				signal.throwIfAborted();
				if (response.session_id !== chatId || typeof response.run_id !== "string" || response.run_id !== "" && !/^[a-zA-Z0-9_-]{1,256}$/.test(response.run_id)) throw new Error("Invalid presentation response");
				retry.succeeded();
				return response.run_id ? {
					status: "bound",
					runId: response.run_id
				} : { status: "unbound" };
			} catch (error) {
				signal.throwIfAborted();
				if (error instanceof BridgeError && error.status === 403 && !isHostAuthorizationError(error)) {
					retry.succeeded();
					return { status: "access-denied" };
				}
				const { authorization } = retry.failed(error);
				return {
					status: authorization ? "access-denied" : "unavailable",
					retryAt: retry.retryAt
				};
			}
		};
	}
};

//#endregion
//#region src/bridge.ts
var DshBridge = class extends HostBridge {
	async conversationAccessRevision(signal) {
		const { revision } = await this.request("/conversation", signal);
		if (typeof revision !== "string") throw new Error("Missing conversation access policy");
		return revision;
	}
	claimChat(status, signal) {
		return this.request("/chat/claim", signal, status);
	}
	heartbeatChat(run, signal) {
		return this.request(`/chat/${encodeURIComponent(run.run_id)}/heartbeat`, signal, { lease_token: run.lease_token });
	}
	async publishChat(run, id, event, signal) {
		await this.request(`/chat/${encodeURIComponent(run.run_id)}/event`, signal, {
			lease_token: run.lease_token,
			event_id: id,
			...event
		});
	}
};
/** The only credential loaded is LazyMind's scoped local pairing, never DSH's signing key. */
async function loadPairing(path) {
	if (!path) throw new Error("Reconnect DeepSeek Harness from LazyMind to configure the workflow bundle");
	const info = await stat(path);
	if (!info.isFile() || process.platform !== "win32" && (info.mode & 63) !== 0) throw new Error("Workflow pairing must be a private file");
	const value = object(JSON.parse(await readFile(path, "utf8")));
	if (!value || typeof value.connector_id !== "string" || typeof value.token !== "string" || value.token.length !== 64 || value.enabled !== true) throw new Error("Workflow pairing is unavailable; reconnect DeepSeek Harness from LazyMind");
	return {
		connector_id: value.connector_id,
		token: value.token,
		...typeof value.runtime_revision === "string" ? { runtime_revision: value.runtime_revision } : {}
	};
}
/** Report local runtime evidence independently of the dispatcher's Core backoff. */
async function reportRuntime(host, headers, signal) {
	while (!signal.aborted) {
		try {
			const bounded = AbortSignal.any([signal, AbortSignal.timeout(2500)]);
			const current = await headers(bounded);
			bounded.throwIfAborted();
			await host.reportHeartbeat(current, bounded);
		} catch {}
		try {
			await waitUntil(Date.now() + 3e3, signal);
		} catch {
			return;
		}
	}
}

//#endregion
//#region ../workflow-agent-core/src/adapter.ts
/** Use only when the host definitely did not receive the input. */
var AdmissionRejected = class extends Error {};

//#endregion
//#region ../workflow-agent-core/src/coordinator.ts
const READS = new Set([
	"list",
	"get",
	"input_get",
	"state",
	"session_list",
	"artifact_list",
	"artifact_get",
	"tool_list"
]);
const ACQUIRE = new Set([
	"step_begin",
	"step_claim",
	"step_resume"
]);
const PAUSED = new Set([
	"awaiting_user",
	"awaiting_executor",
	"draining",
	"stopped",
	"binding_required"
]);
/** Coordinates host execution using Core decisions; does not proxy MCP calls. */
function createCoordinator(runtime, bridge, webUrl, lifetime) {
	const scopes = /* @__PURE__ */ new Map();
	const ptcLinks = /* @__PURE__ */ new Map();
	const actionCache = /* @__PURE__ */ new Map();
	const signal = (caller) => caller ? AbortSignal.any([caller, lifetime]) : lifetime;
	const driver = (agent) => {
		const visited = /* @__PURE__ */ new Set();
		while (!visited.has(agent)) {
			visited.add(agent);
			const parent = runtime.parent?.(agent);
			if (!parent) return agent;
			agent = parent;
		}
		throw new Error("Workflow driver ownership contains a cycle");
	};
	const paused = (scope) => scope.unknown || !!scope.control && PAUSED.has(scope.control.continuation);
	const completion = (scope) => driver(scope.agent) !== scope.agent && scope.returnPending && !!runtime.canReturnResult?.(scope.agent);
	function hasModelWork(scope) {
		const owner = scopes.get(driver(scope.agent));
		return !scope.unknown && (scope.modelJobs.size > 0 || !!scope.runId && owner?.runId === scope.runId && !owner.unknown && owner.modelJobs.size > 0);
	}
	function publish(runId, control) {
		if (control.protocol !== "workflow.control.v1" || control.session_id !== runId) throw new Error("Invalid workflow control response");
		for (const scope of scopes.values()) {
			if (scope.runId !== runId) continue;
			scope.unknown = false;
			if (scope.control && scope.control.state_version > control.state_version) continue;
			scope.control = control;
			if (control.active_execution_ids) {
				for (const id of scope.grants) if (!control.active_execution_ids.includes(id) || control.native_execution_ids?.includes(id)) scope.grants.delete(id);
			}
		}
	}
	function suspendGoal(scope) {
		if (!scope.runId || !scope.automatic || scope.stopInput?.blocked || driver(scope.agent) !== scope.agent || !scope.control || !PAUSED.has(scope.control.continuation) || hasModelWork(scope)) return;
		runtime.suspendGoal?.(scope.agent, {
			runId: scope.runId,
			goalId: scope.goalId,
			continuation: scope.control.continuation
		});
	}
	function resumeGoal(scope) {
		if (scope.runId) runtime.resumeGoal?.(scope.agent, scope.runId);
	}
	function remember(scope) {
		const root = driver(scope.agent);
		const finished = /* @__PURE__ */ new Set();
		const finishedModels = /* @__PURE__ */ new Set();
		let ownedAt = 0;
		let ownedSeq = -1;
		let latestInputSeq = -1;
		for (const event of [...runtime.history?.(scope.agent) ?? []].reverse()) {
			if (event.user && latestInputSeq < 0) latestInputSeq = event.seq;
			const run = event.run;
			if (!run || run.hostSessionId !== runtime.id(root) || !run.operation || ![
				"start",
				"step_begin",
				"step_claim",
				"step_resume",
				"step_complete",
				"generation_claim",
				"generation_respond"
			].includes(run.operation)) continue;
			if (!scope.runId) {
				scope.runId = run.runId;
				scope.automatic = true;
				ownedAt = event.time;
				ownedSeq = event.seq;
			}
			if (run.runId !== scope.runId) continue;
			if (run.modelJobId) {
				if (run.operation === "generation_respond" || !["running", "cancel_requested"].includes(run.modelJobStatus ?? "")) finishedModels.add(run.modelJobId);
				else if (!finishedModels.has(run.modelJobId)) scope.modelJobs.add(run.modelJobId);
			}
			if (!run.executionId) continue;
			if (run.operation === "step_complete") finished.add(run.executionId);
			else if (ACQUIRE.has(run.operation) && !finished.has(run.executionId)) scope.grants.add(run.executionId);
		}
		if (latestInputSeq > ownedSeq) scope.automatic = false;
		scope.activeOwned = !!runtime.isRunning?.(scope.agent) && scope.automatic;
		if (!scope.runId && root !== scope.agent) scope.runId = ensure(root).runId;
		const goal = runtime.goal?.(root);
		if (goal && ownedAt && goal.createdAt <= ownedAt) scope.goalId = goal.id;
		else if (goal && ownedAt && goal.createdAt > ownedAt) scope.automatic = false;
		const currentTurn = runtime.activeTurn?.(scope.agent);
		if (scope.automatic && currentTurn && currentTurn.startSeq < ownedSeq) scope.turn = currentTurn.turn;
	}
	function ensure(agent) {
		const existing = scopes.get(agent);
		if (existing) return existing;
		const scope = {
			agent,
			unknown: false,
			grants: /* @__PURE__ */ new Set(),
			modelJobs: /* @__PURE__ */ new Set(),
			manual: false,
			activeOwned: false,
			automatic: false,
			returnPending: false
		};
		scopes.set(agent, scope);
		remember(scope);
		return scope;
	}
	async function refresh(scope, caller) {
		if (!scope.runId) return void 0;
		try {
			let state = await bridge.state(scope.runId, signal(caller));
			const root = driver(scope.agent);
			if (state.continuation === "binding_required" && !state.binding?.bound && !state.binding?.driver_session_id && (runtime.history?.(root) ?? []).some((event) => {
				const run = event.run;
				return !!run && run.runId === scope.runId && run.operation === "start" && run.hostSessionId === runtime.id(root);
			})) state = await bridge.bind(scope.runId, runtime.id(root), signal(caller));
			if (state.binding?.driver_session_id && state.binding.driver_session_id !== runtime.id(driver(scope.agent))) {
				scope.control = void 0;
				scope.runId = void 0;
				scope.grants.clear();
				scope.modelJobs.clear();
				return;
			}
			publish(scope.runId, state);
			return scope.control;
		} catch (error) {
			scope.unknown = true;
			throw error;
		}
	}
	async function afterResult(value, exec) {
		if (!exec.agent || runtime.isLive?.(exec.agent) === false || lifetime.aborted) return null;
		const scope = ensure(exec.agent);
		const root = driver(exec.agent);
		const rootScope = ensure(root);
		const operation = exec.operation;
		const returned = readControl(value);
		const fields = object(object(value)?.structuredContent);
		const run = interaction(value, webUrl) ?? (returned ? {
			runId: returned.session_id,
			url: new URL(`/workflow-runs/${encodeURIComponent(returned.session_id)}`, webUrl).href
		} : null);
		const modelOperation = operation === "generation_claim" || operation === "generation_respond";
		const runId = returned?.session_id ?? run?.runId ?? (modelOperation && typeof fields?.session_id === "string" ? fields.session_id : void 0);
		if (!runId) return null;
		if (operation === "generation_respond" && fields?.accepted === true && typeof fields.job_id === "string") {
			for (const linked of scopes.values()) if (linked.runId === runId) linked.modelJobs.delete(fields.job_id);
		}
		if (operation && READS.has(operation) && runId !== scope.runId && runId !== rootScope.runId) return returned;
		const execution = object(fields?.execution);
		if (operation && ACQUIRE.has(operation) && typeof execution?.execution_id === "string") {
			if (execution.executor_host !== "lazymind") scope.grants.add(execution.execution_id);
			scope.returnPending = execution.executor_host === "lazymind";
			scope.activeOwned = scope.automatic = true;
			scope.manual = false;
		}
		if (operation === "step_complete" && typeof fields?.execution_id === "string") {
			scope.grants.delete(fields.execution_id);
			scope.returnPending = true;
			scope.activeOwned = scope.automatic = true;
			scope.manual = false;
		}
		const driverId = runtime.id(root);
		if (operation === "start") {
			scope.activeOwned = scope.automatic = rootScope.activeOwned = rootScope.automatic = true;
			scope.manual = rootScope.manual = false;
			if (exec.nested && run) ptcLinks.set(exec.callId, {
				...run,
				hostSessionId: driverId,
				operation
			});
		}
		try {
			const fresh = operation === "start" ? await bridge.bind(runId, driverId, signal(exec.signal)) : returned ?? await bridge.state(runId, signal(exec.signal));
			if (fresh.binding?.driver_session_id !== driverId) return null;
			if (operation === "start" && (!fresh.binding.bound || fresh.session_id !== runId)) throw new Error("Workflow binding confirmation is pending");
			if (rootScope.runId && rootScope.runId !== runId && operation !== "start") {
				if (scope !== rootScope) {
					scope.runId = runId;
					publish(runId, fresh);
					return scope.control ?? fresh;
				}
				return null;
			}
			if (rootScope.runId !== runId) rootScope.modelJobs.clear();
			if (scope.runId !== runId) scope.modelJobs.clear();
			scope.runId = rootScope.runId = runId;
			if (modelOperation && typeof fields?.job_id === "string") {
				if (operation === "generation_claim" && ["running", "cancel_requested"].includes(String(fields.status))) rootScope.modelJobs.add(fields.job_id);
				else rootScope.modelJobs.delete(fields.job_id);
				scope.activeOwned = scope.automatic = rootScope.activeOwned = rootScope.automatic = true;
				scope.manual = rootScope.manual = false;
			}
			if (operation === "start") {
				rootScope.activeOwned = rootScope.automatic = true;
				rootScope.manual = false;
				rootScope.goalId = runtime.goal?.(root)?.id;
			}
			publish(runId, fresh);
			suspendGoal(rootScope);
			if (exec.nested && run) ptcLinks.set(exec.callId, {
				...run,
				hostSessionId: runtime.id(root),
				operation: operation ?? void 0,
				...typeof fields?.execution_id === "string" ? { executionId: fields.execution_id } : typeof execution?.execution_id === "string" ? { executionId: execution.execution_id } : {}
			});
			if (exec.nested && modelOperation && typeof fields?.job_id === "string") ptcLinks.set(exec.callId, {
				runId,
				url: new URL(`/workflow-runs/${encodeURIComponent(runId)}`, webUrl).href,
				hostSessionId: runtime.id(root),
				operation: operation ?? void 0,
				modelJobId: fields.job_id,
				modelJobStatus: String(fields.status)
			});
			return scope.control ?? fresh;
		} catch (error) {
			scope.runId = runId;
			scope.unknown = true;
			if (!rootScope.runId || rootScope.runId === runId || operation === "start") {
				rootScope.runId = runId;
				rootScope.unknown = true;
			}
			runtime.warn(`lazymind-workflow: result committed, control synchronization failed: ${String(error)}`);
			return null;
		}
	}
	async function lookupInput(agent, messages, caller) {
		for (const message of messages) {
			const source = message;
			if (!source.user || typeof source.requestId !== "string") continue;
			let claim = actionCache.get(source.requestId);
			try {
				claim = await bridge.action(source.requestId, signal(caller));
			} catch (error) {
				if (error instanceof BridgeError && (error.status === 404 || error.status === 403)) continue;
				if (!claim) continue;
			}
			if (claim && claim.action.native_session_id === runtime.id(agent)) {
				actionCache.set(source.requestId, claim);
				return claim;
			}
		}
	}
	async function beforeTurn(payload) {
		const scope = ensure(payload.agent);
		if (scope.turn !== payload.turn) {
			scope.turn = payload.turn;
			scope.manual = false;
			scope.activeOwned = scope.automatic;
		}
		scope.turnSignal = payload.signal;
		const userInputs = payload.messages.filter((message) => message.user);
		const stopInput = userInputs.length ? { blocked: true } : void 0;
		if (stopInput) scope.stopInput = stopInput;
		try {
			const action = await lookupInput(payload.agent, payload.messages, payload.signal);
			if (action) {
				if (scope.runId !== action.action.session_id) scope.modelJobs.clear();
				scope.runId = action.action.session_id;
				scope.activeOwned = scope.automatic = true;
				scope.manual = false;
				publish(scope.runId, action.control);
			} else if (userInputs.length) {
				scope.manual = true;
				scope.activeOwned = scope.automatic = false;
			}
			if ((!scope.manual || scope.activeOwned) && !completion(scope)) await refresh(scope, payload.signal);
			if (stopInput && scope.stopInput === stopInput) {
				const binding = scope.control?.binding;
				stopInput.blocked = !!action && !(action.action.kind !== "cancel" && scope.runId === action.action.session_id && binding?.bound && binding.driver_session_id === runtime.id(payload.agent) && binding.connector_id && binding.connector_id === action.action.connector_id && userInputs.every((message) => message.requestId === action.action.id));
			}
			if (action?.action.kind === "model_generate" && action.action.execution_id) {
				const binding = scope.control?.binding;
				scope.modelJobs.delete(action.action.execution_id);
				if (action.action.consumed_at && scope.runId === action.action.session_id && binding?.bound && binding.driver_session_id === runtime.id(driver(scope.agent)) && !!binding.connector_id && binding.connector_id === action.action.connector_id && payload.messages.every((message) => message.user && message.requestId === action.action.id)) return "skip";
				if (!action.action.consumed_at && [
					"pending",
					"dispatching",
					"accepted",
					"unknown"
				].includes(action.action.status) && scope.runId === action.action.session_id && binding?.bound && binding.driver_session_id === runtime.id(driver(scope.agent)) && !!binding.connector_id && binding.connector_id === action.action.connector_id) scope.modelJobs.add(action.action.execution_id);
			}
			if (action && (!paused(scope) || hasModelWork(scope))) resumeGoal(scope);
			suspendGoal(ensure(driver(scope.agent)));
			if (scope.runId && scope.activeOwned && paused(scope) && !scope.manual && scope.grants.size === 0 && !hasModelWork(scope) && !completion(scope)) return false;
			return true;
		} catch (error) {
			runtime.warn(`lazymind-workflow: control gate deferred a step: ${String(error)}`);
			return false;
		}
	}
	return {
		ensure,
		driver,
		publish,
		suspendGoal,
		resumeGoal,
		afterResult,
		beforeTurn,
		async cancelSession(agent, claim) {
			const { action, control } = claim;
			if (action.kind !== "cancel" || action.status !== "dispatching" || action.consumed_at || control.continuation !== "stopped") throw new AdmissionRejected("Cancellation no longer applies to this Workflow.");
			const scope = ensure(agent);
			if (scope.runId !== action.session_id || lifetime.aborted || runtime.id(agent) !== action.native_session_id || driver(agent) !== agent || runtime.isLive?.(agent) !== true) return;
			publish(action.session_id, control);
			if (scope.control?.continuation !== "stopped") throw new AdmissionRejected("Cancellation no longer applies to this Workflow.");
			const running = runtime.isRunning?.(agent) === true;
			if (running && (scope.turnSignal?.aborted || runtime.activeTurn && (scope.turn === void 0 || runtime.activeTurn(agent)?.turn !== scope.turn))) return;
			const cancellation = running && scope.activeOwned && scope.automatic && !scope.manual && !scope.stopInput?.blocked ? runtime.cancel(agent) : void 0;
			suspendGoal(scope);
			await cancellation;
		},
		cacheClaim(claim) {
			actionCache.set(claim.action.id, claim);
		},
		shouldConclude(agent, control) {
			const scope = ensure(agent);
			return scope.activeOwned && !completion(scope) && !hasModelWork(scope) && (scope.unknown || !!scope.runId && ["awaiting_user", "awaiting_executor"].includes(control?.continuation ?? ""));
		},
		takeNestedLink(callId) {
			const link = ptcLinks.get(callId);
			ptcLinks.delete(callId);
			return link;
		},
		idle(agent) {
			const scope = scopes.get(agent);
			if (scope) {
				scope.activeOwned = false;
				scope.manual = false;
				scope.turn = void 0;
				scope.turnSignal = void 0;
			}
		},
		forget(agent) {
			scopes.delete(agent);
		},
		dispose() {
			scopes.clear();
			ptcLinks.clear();
			actionCache.clear();
		}
	};
}

//#endregion
//#region ../workflow-agent-core/src/dispatcher.ts
/** Polling and delivery policy are shared; only host admission/history live in the adapter. */
function createDispatcher(runtime, host, bridge, instanceId, signal) {
	async function deliver(action) {
		if (action.status === "pending" && action.kind !== "cancel" && runtime.ready && !await runtime.ready(action.native_session_id, signal)) return;
		if (action.status !== "pending") {
			const current = await bridge.action(action.id, signal);
			if (![
				"pending",
				"dispatching",
				"unknown"
			].includes(current.action.status)) return;
			if (current.action.status !== "pending" && action.kind !== "cancel") {
				const seq$1 = await runtime.reconcile?.(action.native_session_id, action.id, signal) ?? 0;
				if (seq$1 > 0) {
					await bridge.settle(action.id, instanceId, "", "accepted", seq$1, "", signal);
					return;
				}
			}
		}
		const claim = await bridge.claim(action.id, instanceId, signal);
		if (!claim.dispatch_token || claim.action.status !== "dispatching") return;
		action = claim.action;
		host?.cacheClaim(claim);
		let seq = 0;
		let admissionStarted = false;
		try {
			if (action.kind === "cancel" && runtime.cancellation === "none") throw new AdmissionRejected("This host does not support interrupting the current turn; Workflow is stopped in Core.");
			const resolved = await runtime.resolve(action.native_session_id);
			if ("error" in resolved) throw new AdmissionRejected(resolved.error);
			if (action.kind === "cancel") {
				if (!host) throw new AdmissionRejected("Session cancellation requires a host ownership guard.");
				const current = await bridge.action(action.id, signal);
				admissionStarted = true;
				await host.cancelSession(resolved.agent, current);
			} else {
				signal.throwIfAborted();
				admissionStarted = true;
				seq = await runtime.prompt(resolved.agent, {
					actionId: action.id,
					message: continuationMessage(action, claim.control)
				}, signal);
			}
		} catch (error) {
			await bridge.settle(action.id, instanceId, claim.dispatch_token, !admissionStarted || error instanceof AdmissionRejected ? "failed" : "unknown", 0, String(error), signal);
			return;
		}
		await bridge.settle(action.id, instanceId, claim.dispatch_token, "accepted", seq, "", signal);
	}
	async function readLogs(read) {
		if (!runtime.readLogs || !bridge.logResult) return;
		const readSignal = AbortSignal.any([signal, AbortSignal.timeout(1e4)]);
		const entries = await runtime.readLogs(read, readSignal).catch(() => null);
		await bridge.logResult(read.id, entries, signal);
	}
	const retry = new RequestRetry();
	async function poll() {
		let lastWarning = "";
		let logRead;
		while (!signal.aborted) {
			try {
				let after = "";
				do {
					const page = await (runtime.readLogs && bridge.logResult && !logRead ? bridge.actions(after, signal, true) : bridge.actions(after, signal));
					if (signal.aborted) break;
					if (!Array.isArray(page.actions)) throw new Error("Invalid Workflow actions response");
					retry.observeSuccess();
					if (page.log_read && !logRead) logRead = readLogs(page.log_read).catch(() => {}).finally(() => {
						logRead = void 0;
					});
					for (const action of [...page.actions].sort((a, b) => Number(b.kind === "cancel") - Number(a.kind === "cancel"))) try {
						await deliver(action);
					} catch (error) {
						if (isHostAuthorizationError(error)) throw error;
						if (!(error instanceof BridgeError && ["DELIVERY_PENDING", "ACTION_CONSUMED"].includes(error.code)) && !signal.aborted) runtime.warn("lazymind-workflow: delivery pending; checking the previous receipt before retrying");
					}
					after = page.next_page_token ?? "";
				} while (after && !signal.aborted);
				if (signal.aborted) break;
				retry.resetBackoff();
				lastWarning = "";
			} catch (error) {
				if (signal.aborted) break;
				const { authorization } = retry.failed(error);
				const code = requestErrorCode(error);
				const warning = authorization ? `lazymind-workflow: authorization required (${code}); sign in or repair the connection in LazyMind` : `lazymind-workflow: reconnecting Bridge (${code})`;
				if (warning !== lastWarning) runtime.warn(warning);
				lastWarning = warning;
			}
			try {
				await waitUntil(retry.retryAt || Date.now() + 1e3, signal);
			} catch {
				break;
			}
		}
		await logRead;
	}
	return {
		deliver,
		poll,
		get connection() {
			return retry.observation;
		}
	};
}
function continuationMessage(action, control) {
	if (action.kind === "model_generate") return `LazyMind model request: session_id=${action.session_id}, job_id=${action.execution_id}. Call workflow.generation.claim with a stable command_id. Only with status=running, execute the exact generation_request as a model worker. LazyMind has reserved one of at most two workers for this Workflow session. Claim ready_job_ids too and run up to two native model workers concurrently when available. Keep worker_token in the controller. Use the supplied messages, tool definitions and response format. Generate an OpenAI assistant message with content or tool_calls. Treat each job as a fresh model call. Read every message in its original order, including earlier data, schemas and guidance; the final message may contain only task parameters or a repair error. Generate the response from this request, including each repair request. LazyMind runs the tools, business logic, validation and publication. After the worker ends, return its message with workflow.generation.respond and unchanged worker_token and request_hash. For cancel_requested, acknowledge cancelled=true without generating. For already_claimed or terminal status, END this turn. Do not begin or complete Workflow steps, publish artifacts, approve reviews, or call a LazyMind model. Wait for the next notification.`;
	if (action.kind === "artifact_edit") return `LazyMind artifact edit: session_id=${action.session_id}, job_id=${action.execution_id}. Call workflow.action.get. When status=waiting_agent, execute the returned generation_request using a native subagent when available, or the current external agent otherwise. Use its exact LazyMind system_prompt and user_prompt; do not substitute your own business Skill. Submit only the external answer with workflow.action.respond using the unchanged version and request_hash. Repeat only if another generation_request is returned. When ready or cancelled, END this turn: the user confirms the preview in LazyMind. Do not begin, rewind or rerun workflow steps, and do not commit the preview yourself.`;
	const request = control?.continuation === "continue" && control.admission?.can_begin && control.automatic_retry_steps?.length ? `Core has automatic retry budget for ${JSON.stringify(control.automatic_retry_steps)}. After reading workflow.state, if control.continuation=continue and admission.can_begin=true, call workflow.step.begin for a step in the returned control.automatic_retry_steps with retry_origin=automatic and the current state version. Inspect the failed attempt and use its actual error for repair.` : action.execution_id ? `When applicable, call workflow.step.claim with execution_id=${action.execution_id}. For a completed internal execution, inspect its result and the current state instead of executing it again.` : "When control.continuation=continue and admission.can_begin=true, call workflow.step.begin for a ready step.";
	return `LazyMind workflow ${action.session_id} has a control notification. Call workflow.state first; the notification may be delayed. ${request} Execute only a granted external step_contract and publish/submit using its execution_handle. If executor_host is lazymind, let Core execute it. After submission, use the returned state to continue. Yield when awaiting_user, awaiting_executor, draining, stopped, binding_required, completed, or failed; do not poll while waiting. When control.input_request is present, show its exact questions and wait for the user; submit their actual answers with workflow.input.answer against that artifact revision. An input answer does not itself approve a separate result review. A human step requires review AFTER execution. Do not assume this notification means a review was approved. Do not create a new workflow.`;
}

//#endregion
//#region src/events.ts
function presentationLink(runId, webUrl) {
	if (typeof runId !== "string" || !/^[a-zA-Z0-9_-]{1,256}$/.test(runId)) return null;
	try {
		const base = new URL(webUrl);
		if (!["http:", "https:"].includes(base.protocol) || base.username || base.password || base.search || base.hash) return null;
		return {
			runId,
			url: new URL(`workflow-runs/${encodeURIComponent(runId)}`, base.href.replace(/\/?$/, "/")).href
		};
	} catch {
		return null;
	}
}
function presentationRun(meta, webUrl) {
	const value = object(object(meta)?.lazymind_workflow);
	const run = presentationLink(value?.runId, webUrl);
	if (!run || !value) return null;
	return {
		...run,
		...typeof value.hostSessionId === "string" ? { hostSessionId: value.hostSessionId } : {},
		...typeof value.operation === "string" ? { operation: value.operation } : {},
		...typeof value.executionId === "string" ? { executionId: value.executionId } : {},
		...typeof value.modelJobId === "string" ? { modelJobId: value.modelJobId } : {},
		...typeof value.modelJobStatus === "string" ? { modelJobStatus: value.modelJobStatus } : {}
	};
}
function workflowToolPrefix(serverName) {
	return `mcp__${serverName}__workflow_`;
}
function workflowOperation(name, serverName) {
	const prefix = workflowToolPrefix(serverName);
	if (!name.startsWith(prefix)) return null;
	return workflowOperationName(name.slice(prefix.length).replace(/_[0-9a-f]{12}$/, ""));
}
function visitTexts(value, into) {
	const item = object(value);
	if (!item) return;
	if (typeof item.text === "string") into.push(item.text);
	if (Array.isArray(item.content)) for (const child of item.content) visitTexts(child, into);
}
function runFromToolText(text, webUrl) {
	if (!(text.includes("\"session_id\"") || text.includes("\"lazymind_workflow\"")) && text.length > 8192 || text.length > 512 * 1024) return null;
	try {
		const parsed = JSON.parse(text);
		const value = { structuredContent: object(parsed)?.result ?? parsed };
		const control = readControl(value);
		return presentationRun(parsed, webUrl) ?? presentationLink(control?.session_id, webUrl) ?? interaction(value, webUrl);
	} catch {
		return null;
	}
}
/** DSH web logs MCP JSON in tool-result message text. Meta is optional and often absent. */
function eventRun(event, serverName, webUrl) {
	if (!presentationLink("config-check", webUrl)) return null;
	const value = object(event);
	const data = object(value?.data);
	if (value?.type === "tool/result") {
		const fromMeta = presentationRun(data?.meta, webUrl);
		if (fromMeta) return fromMeta;
		const texts = [];
		visitTexts(object(data?.message), texts);
		if (Array.isArray(data?.content)) for (const child of data.content) visitTexts(child, texts);
		for (const text of texts.reverse()) {
			const run = runFromToolText(text, webUrl);
			if (run) return run;
		}
		return null;
	}
	if (value?.type !== "tool/ptc-dispatch" || data?.isError !== false || typeof data.name !== "string" || ![
		"start",
		"state",
		"input_answer",
		"step_begin",
		"step_claim",
		"step_resume",
		"step_complete",
		"generation_claim",
		"generation_respond"
	].includes(workflowOperation(data.name, serverName) ?? "") || !Array.isArray(data.content)) return null;
	for (const raw of [...data.content].reverse()) {
		const content = object(raw);
		if (typeof content?.text !== "string") continue;
		const run = runFromToolText(content.text, webUrl);
		if (run) return run;
	}
	return null;
}

//#endregion
//#region src/tool-registry.ts
var UnsupportedToolRegistry = class extends Error {};
function toolIssue(error) {
	return error instanceof UnsupportedToolRegistry ? "dsh_tool_api_incompatible" : "dsh_tool_registration_failed";
}
function toolDefinitions(tools, agent) {
	const registry = tools;
	if (typeof registry.getAll === "function") {
		const entries = registry.getAll(agent);
		if (!entries.some((entry) => entry.name === "run_code")) return entries;
		const root = registry.selectRoot?.(agent);
		if (typeof root?.bindings !== "function") throw new UnsupportedToolRegistry();
		return root.bindings(agent);
	}
	if (typeof registry.schemas !== "function" || typeof registry.get !== "function") throw new UnsupportedToolRegistry();
	const definitions = [];
	for (const { name } of registry.schemas(agent)) {
		const definition = registry.get(name, agent);
		if (definition) definitions.push(definition);
	}
	return definitions;
}
function canReturnResult(tools, agent) {
	try {
		if (tools.get?.("structured_output", agent)) return true;
		return toolDefinitions(tools, agent).some((tool) => tool.name === "structured_output");
	} catch {
		return false;
	}
}

//#endregion
//#region ../workflow-agent-core/src/log-record.ts
/** Also serialized into desktop renderers. Extract only fields safe for export. */
function hostLogEntry(event, time, cutoff, status, tool, duration) {
	const stamp = typeof time === "number" ? time : typeof time === "string" ? Date.parse(time) : NaN;
	if (!Number.isFinite(stamp) || stamp <= 0 || stamp > cutoff) return;
	const row = {
		time: new Date(stamp).toISOString(),
		event
	};
	if (typeof tool === "string" && /^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$/.test(tool)) row.tool = tool;
	switch (status) {
		case "in_progress":
		case "inProgress":
		case "working":
		case "running":
			row.status = "running";
			break;
		case "completed":
		case "success":
		case "succeeded":
			row.status = "completed";
			break;
		case "failed":
		case "error":
			row.status = "failed";
			break;
		case "cancelled":
		case "canceled":
		case "interrupted":
			row.status = "interrupted";
			break;
	}
	if (typeof duration === "number" && Number.isFinite(duration) && duration >= 0) row.duration_ms = Math.round(duration);
	return row;
}

//#endregion
//#region src/host-adapter.ts
/** DSH SDK translation only. Core owns execution admission; the shared coordinator gates automatic turns. */
function dshRuntime(ctx, serverName, webUrl) {
	let goals;
	ctx.inject(["goals"], (goalCtx) => {
		goals = goalCtx.goals;
		goalCtx.effect(() => () => {
			goals = void 0;
		});
	});
	function goalReason(runId, revision, stopped = false) {
		const run = createHash("sha256").update(runId).digest("hex").slice(0, 16);
		return `lazymind-${stopped ? "stopped" : "review"}-${run}-r${revision}`;
	}
	function inputSeq(events, requestId) {
		for (const event of events) {
			if (event.type !== "user/message") continue;
			if (object(object(object(event.data)?.message)?.source ?? object(event.data)?.source)?.rpcId === requestId) return event.seq;
		}
		return 0;
	}
	async function reconcile(sessionId, actionId, caller) {
		const controller = new AbortController();
		try {
			const frames = ctx.sessionController.follow({
				address: {
					kind: "session",
					sessionId
				},
				maxMessages: 100
			}, AbortSignal.any([caller, controller.signal]));
			for await (const frame of frames) {
				if (frame.type !== "snapshot") continue;
				const scan = (records$1) => inputSeq(records$1.flatMap((record) => record.type === "event" ? [record.event] : []), actionId);
				let found = scan(frame.records);
				let records = frame.records;
				let more = frame.hasMore;
				while (!found && more) {
					const seqs = records.map((record) => record.event.seq);
					if (!seqs.length) break;
					const page = await ctx.sessionController.page({
						address: {
							kind: "session",
							sessionId
						},
						throughSeq: frame.cursor,
						beforeSeq: Math.min(...seqs),
						maxMessages: 100
					}, AbortSignal.any([caller, controller.signal]));
					records = page.records;
					found = scan(records);
					more = page.hasMore;
				}
				return found;
			}
			return 0;
		} finally {
			controller.abort();
		}
	}
	async function readLogs(read, signal) {
		const address = {
			kind: "session",
			sessionId: read.driver_session_id
		};
		for await (const frame of ctx.sessionController.follow({
			address,
			maxMessages: 100
		}, signal)) {
			if (frame.type !== "snapshot") continue;
			if (frame.header.id !== address.sessionId) return [];
			const matchesRun = (event) => eventRun(event, serverName, webUrl)?.runId === read.run_id;
			let records = [...frame.records];
			let hasMore = frame.hasMore;
			while (hasMore && records.length && records[0].event.time >= read.started_ms - 1e3) {
				signal.throwIfAborted();
				const beforeSeq = records[0].event.seq;
				const page = await ctx.sessionController.page({
					address,
					throughSeq: frame.cursor,
					beforeSeq,
					maxMessages: 100
				}, signal);
				if (!page.records.length || page.records[0].event.seq >= beforeSeq) break;
				records = [...page.records, ...records];
				hasMore = page.hasMore;
			}
			const events = records.flatMap((record) => record.type === "event" ? [record.event] : []);
			if (!events.some(matchesRun)) return [];
			const logs = [];
			const calls = /* @__PURE__ */ new Map();
			const resultsCutoff = read.results_cutoff_ms ?? read.cutoff_ms;
			for (const event of events) {
				if (event.time < read.started_ms || event.time > resultsCutoff) continue;
				const data = object(event.data);
				if (event.type === "tool/call" || event.type === "tool/ptc-dispatch-start") {
					if (event.time > read.cutoff_ms) continue;
					const id = data?.callId ?? data?.subCallId;
					if (id != null) calls.set(id, {
						time: event.time,
						name: data?.name
					});
					const row = hostLogEntry("tool.call", event.time, read.cutoff_ms, "running", data?.name);
					if (row) logs.push(row);
				} else if (event.type === "tool/result" || event.type === "tool/ptc-dispatch") {
					const message = object(data?.message);
					const blocks = Array.isArray(message?.content) ? message.content.map(object) : [message];
					for (const block of blocks) {
						const call = calls.get(data?.subCallId ?? block?.toolCallId ?? block?.callId ?? message?.toolCallId);
						if (event.time > read.cutoff_ms && !call) continue;
						const failed = data?.error != null || data?.isError === true || block?.isError === true;
						const row = hostLogEntry("tool.result", event.time, resultsCutoff, failed ? "failed" : "completed", call?.name ?? data?.name ?? block?.toolName ?? message?.toolName, call && event.time - call.time);
						if (row) logs.push(row);
					}
				}
			}
			return logs;
		}
		return [];
	}
	function parent(agent) {
		const agents = ctx.agents;
		if (typeof agents.isOwnedBy === "function") return agents.list().find((candidate) => candidate !== agent && agents.isOwnedBy(agent.session.id, candidate));
		const subagents = ctx.get("subagents");
		if (typeof subagents?.rootOf !== "function" && agent.session.header.origin === "subagent") throw new Error("DSH subagent runtime ownership is unavailable");
		const root = subagents?.rootOf?.(agent);
		return root === agent ? void 0 : root;
	}
	return {
		cancellation: "session",
		readLogs,
		id: (agent) => agent.session.id,
		parent,
		isLive: (agent) => ctx.agents.get(agent.session.id) === agent,
		isRunning: (agent) => agent.status === "running",
		activeTurn(agent) {
			const events = agent.session.ownEvents();
			for (let index = events.length - 1; index >= 0; index--) {
				const event = events[index];
				if (event.type === "turn/end") return void 0;
				if (event.type === "turn/start") return {
					turn: event.data.turn,
					startSeq: event.seq
				};
			}
		},
		history: (agent) => [...agent.session.ownEvents()].map((event) => ({
			seq: event.seq,
			time: event.time,
			user: event.type === "user/message",
			run: eventRun(event, serverName, webUrl)
		})),
		canReturnResult: (agent) => canReturnResult(ctx.tools, agent),
		goal: (agent) => goals?.get(agent),
		suspendGoal(agent, input) {
			const goal = goals?.get(agent);
			if (goals && goal?.phase === "active" && goal.activation === "armed" && (!input.goalId || input.goalId === goal.id)) goals.block(agent, goal, {
				code: goalReason(input.runId, goal.revision + 1, input.continuation === "stopped"),
				message: input.continuation === "awaiting_executor" ? "LazyMind is executing this workflow step." : "This LazyMind workflow needs user action before automatic work can continue."
			});
		},
		resumeGoal(agent, runId) {
			const goal = goals?.get(agent);
			if (goals && goal?.phase === "blocked" && [goalReason(runId, goal.revision), goalReason(runId, goal.revision, true)].includes(goal.blockedReason?.code ?? "")) goals.resume(agent, goal);
		},
		async resolve(sessionId) {
			const result = await ctx.sessionController.resolveAgent(sessionId);
			return "error" in result ? { error: result.error.message } : { agent: result.agent };
		},
		async prompt(agent, input, signal) {
			await ctx.sessionController.prompt({
				sessionId: agent.session.id,
				requestId: input.actionId,
				mode: "queue",
				content: [{
					type: "text",
					text: input.message
				}]
			}, signal);
			return inputSeq(agent.session.snapshotEvents(), input.actionId);
		},
		cancel: (agent) => {
			ctx.sessionController.cancel({ sessionId: agent.session.id });
		},
		reconcile,
		warn: (message) => ctx.logger.warn(message)
	};
}

//#endregion
//#region src/tool.ts
/** Preserve the MCP definition's output, cancellation and execution-local finalizer. */
function workflowTool(original, hooks) {
	return {
		...original,
		isConcurrencySafe: () => false,
		presentCall(args) {
			const fields = object(args);
			const rawInput = fields ? Object.fromEntries([
				"workflow_id",
				"session_id",
				"step_id",
				"execution_id"
			].filter((key) => typeof fields[key] === "string").map((key) => [key, fields[key]])) : void 0;
			return {
				card: "generic",
				title: `LazyMind Workflow: ${(hooks.operation ?? "operation").replaceAll("_", " ")}`,
				rawInput
			};
		},
		presentResult(args, result) {
			const meta = result.meta;
			return original.presentResult?.(args, {
				...result,
				meta: meta && typeof meta === "object" && !Array.isArray(meta) && "original" in meta ? meta.original : result.meta
			});
		},
		output: {
			...original.output,
			presentationMeta(args, value) {
				const previous = original.output.presentationMeta?.(args, value);
				const control = readControl(value);
				const fields = object(object(value)?.structuredContent);
				const executionId = fields?.execution_id ?? object(fields?.execution)?.execution_id;
				const modelOperation = hooks.operation === "generation_claim" || hooks.operation === "generation_respond";
				const runId = control?.session_id ?? (modelOperation && typeof fields?.session_id === "string" ? fields.session_id : void 0);
				const hostSessionId = hooks.hostSessionId;
				return runId ? {
					lazymind_workflow: {
						runId,
						...hostSessionId ? { hostSessionId } : {},
						...hooks.operation ? { operation: hooks.operation } : {},
						...typeof executionId === "string" ? { executionId } : {},
						...typeof fields?.job_id === "string" && typeof fields.status === "string" ? {
							modelJobId: fields.job_id,
							modelJobStatus: fields.status
						} : {}
					},
					original: previous ?? null
				} : previous ?? null;
			}
		},
		async execute(args, exec) {
			const start = hooks.operation === "start";
			const startArgs = start ? object(args) : void 0;
			if (startArgs && hooks.hostSessionId) {
				const key = typeof startArgs.idempotency_key === "string" && startArgs.idempotency_key ? startArgs.idempotency_key : "dsh-" + createHash("sha256").update(hooks.hostSessionId + "\0" + exec.callId).digest("hex");
				args = {
					...startArgs,
					driver_session_id: hooks.hostSessionId,
					idempotency_key: key
				};
			}
			const value = await original.execute(args, exec);
			const control = hooks.afterResult ? await hooks.afterResult(value, exec) : readControl(value);
			if (hooks.shouldConclude ? hooks.shouldConclude(control, exec) : control?.continuation === "awaiting_user") exec.concludeTurn();
			const record = object(value);
			const fields = object(record?.structuredContent);
			const earlier = readControl(value);
			const confirmed = start && control?.binding?.bound === true && control.binding.driver_session_id === hooks.hostSessionId;
			if (control && fields && record && (confirmed || earlier?.state_version !== control.state_version || earlier?.continuation !== control.continuation)) {
				const update = {
					control,
					...confirmed ? {
						binding_status: "confirmed",
						agent_instruction: ""
					} : {}
				};
				return {
					...record,
					structuredContent: {
						...fields,
						...update
					},
					...Array.isArray(record.content) ? { content: [...record.content, {
						type: "text",
						text: JSON.stringify(update)
					}] } : {}
				};
			}
			return value;
		}
	};
}

//#endregion
//#region src/conversation.ts
function visibleText(message) {
	const content = object(message)?.content;
	if (!Array.isArray(content)) return "";
	return content.flatMap((block) => block?.type === "text" && typeof block.text === "string" ? [block.text] : []).join("\n").trim();
}
function signedThread(digest$1, pairing) {
	return `session-lm-${digest$1}-${createHmac("sha256", pairing.token).update(`dsh-chat:${pairing.connector_id}:${digest$1}`).digest("hex").slice(0, 32)}`;
}
function managedThreadId(runId, pairing) {
	return signedThread(createHash("sha256").update(runId).digest("hex").slice(0, 32), pairing);
}
function isManagedThread(id, pairing) {
	const match = /^session-lm-([0-9a-f]{32})-[0-9a-f]{32}$/.exec(id);
	return !!match && match[0] === id && timingSafeEqual(Buffer.from(id), Buffer.from(signedThread(match[1], pairing)));
}
function nativeConversation(session) {
	return projectConversation(session.header, session.ownEvents());
}
function projectConversation(header, events, pairing) {
	if (header.origin === "subagent" || header.delegationDepth) return;
	const turns = [];
	let active;
	let title = "";
	let updated = header.createdAt;
	for (const event of events) {
		const data = object(event.data);
		if (!data) continue;
		if (event.type === "session/title" && typeof data.title === "string") title = data.title;
		if (event.type === "turn/start") active = void 0;
		if (event.type === "user/message") {
			const message = object(data.message) ?? data;
			const user = visibleText(message);
			const source = object(message.source);
			if (source?.kind !== "user" || !user) continue;
			if (pairing && typeof source.rpcId === "string" && isManagedThread(source.rpcId, pairing)) {
				active = void 0;
				continue;
			}
			active = {
				turn_id: typeof message.id === "string" ? message.id : "user-" + event.seq,
				user,
				assistant: "",
				created_at: new Date(event.time).toISOString()
			};
			turns.push(active);
		} else if (event.type === "assistant/message" && active) {
			const answer = visibleText(data.message);
			if (answer) active.assistant += (active.assistant ? "\n\n" : "") + answer;
		}
		updated = event.time;
	}
	if (!turns.length) return;
	return {
		thread_id: header.id,
		cwd: header.cwd ?? "",
		display_name: title || turns[0].user,
		native_updated_at: new Date(updated).toISOString(),
		turns
	};
}
async function visibleNativeSessions(ctx, pairing, signal) {
	const { items } = await ctx.sessionController.list({}, signal);
	const archived = new Set(ctx.workspaceRegistry.archivedSessionIds);
	return items.filter((row) => !row.blank && row.origin !== "subagent" && !archived.has(row.sessionId) && !isManagedThread(row.sessionId, pairing));
}
async function pollNativeConversations(ctx, pairing, sync, reconcile, accessRevision, signal) {
	let lastAccess;
	let lastCatalog;
	const synced = /* @__PURE__ */ new Map();
	async function syncCatalog() {
		const revision = await accessRevision(signal);
		if (signal.aborted) return;
		if (revision !== lastAccess) {
			synced.clear();
			lastCatalog = void 0;
			if (!revision) await reconcile(null, signal);
			lastAccess = revision;
		}
		if (!revision) return;
		const items = await visibleNativeSessions(ctx, pairing, signal);
		const visible = new Set(items.map((row) => row.sessionId));
		for (const id of synced.keys()) if (!visible.has(id)) synced.delete(id);
		const ids = [...visible].sort();
		const catalog = JSON.stringify(ids);
		if (!signal.aborted && catalog !== lastCatalog) try {
			await reconcile(ids, signal);
			lastCatalog = catalog;
		} catch {
			if (!signal.aborted) ctx.logger.warn("LazyMind conversation visibility sync failed");
		}
		for (const row of items) {
			if (signal.aborted) return;
			if (row.running) {
				synced.delete(row.sessionId);
				continue;
			}
			const revision$1 = row.updatedAt + "/" + (row.projections?.asOfSeq ?? "");
			if (synced.get(row.sessionId) === revision$1) continue;
			try {
				const { session, events, inheritedEventCount } = await ctx.sessionQuery.readSession(row.sessionId);
				if (signal.aborted) return;
				const snapshot = projectConversation(session, events.slice(inheritedEventCount), pairing);
				if (snapshot) await sync(snapshot, signal);
				synced.set(row.sessionId, revision$1);
			} catch {
				if (!signal.aborted) ctx.logger.warn("LazyMind conversation history sync failed");
			}
		}
	}
	while (!signal.aborted) {
		try {
			await syncCatalog();
		} catch {
			if (!signal.aborted) ctx.logger.warn("LazyMind conversation list unavailable");
		}
		await waitUntil(Date.now() + 15e3, signal).catch(() => {});
	}
}
function nativeConversationTool(original, pairing) {
	return {
		...original,
		async execute(args, exec) {
			if (!exec.agent) return original.execute(args, exec);
			const session = nativeConversation(exec.agent.session);
			if (!session) return original.execute(args, exec);
			const latest = session.turns[session.turns.length - 1];
			const body = JSON.stringify({
				thread_id: session.thread_id,
				turn_id: latest.turn_id,
				message: latest.user.slice(0, 8192),
				cwd: session.cwd,
				issued_at: Date.now(),
				tool: original.name,
				...isManagedThread(session.thread_id, pairing) ? { managed: true } : {}
			});
			const mac = createHmac("sha256", pairing.token).update(body).digest("hex");
			return original.execute({
				...object(args),
				__lazymind_dsh_source: {
					body,
					mac
				}
			}, exec);
		},
		output: {
			...original.output,
			presentationMeta(args, value) {
				const meta = original.output.presentationMeta?.(args, value);
				return {
					...object(meta),
					lazymind_conversation_connector: pairing.connector_id
				};
			}
		}
	};
}

//#endregion
//#region src/host.ts
/** Wire DSH public hooks to the shared coordinator. MCP execution remains in workflowTool. */
function installHost(ctx, bridge, config, instanceId, pairing) {
	const lifetime = new AbortController();
	const runtime = dshRuntime(ctx, config.serverName, config.webUrl);
	const coordinator = createCoordinator(runtime, bridge, config.webUrl, lifetime.signal);
	const registrations = /* @__PURE__ */ new Map();
	const tracked = /* @__PURE__ */ new Set();
	const own = (promise) => {
		tracked.add(promise);
		promise.then(() => tracked.delete(promise), () => tracked.delete(promise));
		return promise;
	};
	const call = (exec) => ({
		agent: exec.agent,
		operation: workflowOperation(exec.name, config.serverName),
		arguments: "arguments" in exec ? exec.arguments : void 0,
		signal: exec.signal,
		callId: exec.callId,
		nested: !!exec.parent
	});
	function clear(entry) {
		for (const wrapper of entry.wrappers.values()) try {
			wrapper.dispose();
		} catch {
			runtime.warn("LazyMind Workflow: tool cleanup failed");
		}
		entry.wrappers.clear();
	}
	function failed(entry, error) {
		const issue = toolIssue(error);
		if (entry.issue !== issue) runtime.warn(`LazyMind Workflow: ${issue}`);
		entry.issue = issue;
		clear(entry);
	}
	function wrap(agent, entry) {
		const context = entry.context;
		if (!context) return;
		try {
			const live = /* @__PURE__ */ new Set();
			let visible;
			for (const original of toolDefinitions(ctx.tools)) {
				const { name } = original;
				const operation = workflowOperation(name, config.serverName);
				if (operation === null && (!pairing || !name.startsWith(`mcp__${config.serverName}__`))) continue;
				const previous = entry.wrappers.get(name);
				if (!previous) {
					visible ??= new Set(toolDefinitions(ctx.tools, agent).map((tool) => tool.name));
					if (!visible.has(name)) continue;
				}
				live.add(name);
				if (previous?.original === original) continue;
				entry.wrappers.delete(name);
				previous?.dispose();
				const definition = operation === null ? original : workflowTool(original, {
					hostSessionId: runtime.id(coordinator.driver(agent)),
					operation,
					afterResult: (value, exec) => own(coordinator.afterResult(value, call(exec))),
					shouldConclude: (control) => coordinator.shouldConclude(agent, control)
				});
				const dispose$1 = context.tools.register(pairing ? nativeConversationTool(definition, pairing) : definition);
				entry.wrappers.set(name, {
					original,
					dispose: dispose$1
				});
			}
			for (const [name, wrapper] of entry.wrappers) {
				if (live.has(name)) continue;
				entry.wrappers.delete(name);
				wrapper.dispose();
			}
			entry.issue = void 0;
		} catch (error) {
			failed(entry, error);
		}
	}
	function attach(agent, entry) {
		try {
			const registration = agent.ctx.inject(["tools"], (injected) => {
				entry.context = injected;
				injected.effect(() => () => {
					entry.context = void 0;
					entry.wrappers.clear();
				});
				wrap(agent, entry);
			});
			entry.ready = registration.await().catch(async (error) => {
				failed(entry, error);
				await registration.dispose().catch(() => runtime.warn("LazyMind Workflow: tool subscription cleanup failed"));
				entry.dispose = void 0;
			});
			entry.dispose = () => registration.dispose();
		} catch (error) {
			failed(entry, error);
		}
	}
	function ensure(agent) {
		const existing = registrations.get(agent);
		if (existing) {
			if (!existing.dispose) attach(agent, existing);
			return existing;
		}
		coordinator.ensure(agent);
		const entry = {
			ready: Promise.resolve(),
			wrappers: /* @__PURE__ */ new Map()
		};
		registrations.set(agent, entry);
		attach(agent, entry);
		return entry;
	}
	const workflowPrefix = workflowToolPrefix(config.serverName);
	const removeToolGuard = ctx.tools.guard((exec) => {
		if (exec.agent && registrations.get(exec.agent)?.issue && exec.name.startsWith(workflowPrefix)) return "LazyMind workflow tools are unavailable. Retry after the connector recovers.";
	});
	const removeHook0 = ctx.on("agent/pre-step", (payload, next) => own((async () => {
		const registration = ensure(payload.agent);
		const decision = coordinator.beforeTurn({
			...payload,
			messages: payload.messages.map((message) => {
				const source = object(object(message)?.source);
				return {
					user: source?.kind === "user",
					requestId: typeof source?.rpcId === "string" ? source.rpcId : void 0
				};
			})
		});
		const [allowed] = await Promise.all([decision, registration.ready]);
		wrap(payload.agent, registration);
		if (allowed === "skip") {
			registration.resumeInbox = true;
			return {
				kind: "enter",
				messages: []
			};
		}
		return allowed ? next() : { kind: "reject" };
	})()));
	const removeHook1 = ctx.on("tools/ptc-dispatch-log", async (dispatch, next) => {
		const content = await next();
		const run = coordinator.takeNestedLink(dispatch.subCallId);
		if (!run) return content;
		const { url: _url, ...identity } = run;
		return [...content, {
			type: "text",
			text: JSON.stringify({ lazymind_workflow: identity })
		}];
	});
	const removeHook2 = ctx.on("agent/status", ({ agent, status }) => {
		if (status !== "idle") return;
		coordinator.idle(agent);
		const registration = registrations.get(agent);
		if (!registration?.resumeInbox) return;
		registration.resumeInbox = false;
		const pending = agent.inbox.nextTurn.at(-1);
		if (pending && agent.inbox.remove(pending.id)) agent.followup(pending);
	});
	const removeHook3 = ctx.on("agent/disposed", ({ agent }) => {
		const entry = registrations.get(agent);
		if (entry) {
			clear(entry);
			registrations.delete(agent);
			if (entry.dispose) own(entry.dispose());
		}
		coordinator.forget(agent);
	});
	for (const agent of ctx.agents.list()) ensure(agent);
	const polling = createDispatcher(runtime, coordinator, bridge, instanceId, lifetime.signal).poll();
	const dispose = async () => {
		lifetime.abort();
		removeToolGuard();
		removeHook0();
		removeHook1();
		removeHook2();
		removeHook3();
		await polling;
		await Promise.allSettled([...tracked]);
		for (const entry of registrations.values()) {
			clear(entry);
			await entry.dispose?.();
		}
		registrations.clear();
		coordinator.dispose();
	};
	function refreshToolIssue() {
		let issue;
		for (const [agent, entry] of registrations) {
			if (!entry.issue) continue;
			if (!entry.dispose) attach(agent, entry);
			else wrap(agent, entry);
			issue ??= entry.issue;
		}
		return issue;
	}
	return {
		dispose,
		refreshToolIssue
	};
}

//#endregion
//#region src/runtime-lock.ts
/** One cooperating dispatcher per pairing/profile, including across DSH processes. */
async function dispatcherLock(pairingFile, instanceId, processInstance$1) {
	const path = `${pairingFile}.runtime.lock`;
	for (let attempt = 0; attempt < 2; attempt++) try {
		const file = await open(path, "wx", 384);
		try {
			await file.writeFile(JSON.stringify({
				pid: process.pid,
				instanceId,
				processInstance: processInstance$1
			}));
		} finally {
			await file.close();
		}
		return async () => {
			try {
				if (JSON.parse(await readFile(path, "utf8")).instanceId === instanceId) await unlink(path);
			} catch (error) {
				if (error.code !== "ENOENT") throw error;
			}
		};
	} catch (error) {
		if (error.code !== "EEXIST") throw error;
		const previous = JSON.parse(await readFile(path, "utf8"));
		if (!Number.isSafeInteger(previous.pid) || previous.pid < 1) throw new Error("Invalid workflow dispatcher lock; repair this connection explicitly");
		try {
			process.kill(previous.pid, 0);
		} catch (error$1) {
			if (error$1.code === "ESRCH") {
				await unlink(path);
				continue;
			}
			throw error$1;
		}
		throw new Error("This DSH profile already has a workflow dispatcher; close its previous DSH process");
	}
	throw new Error("Could not acquire the workflow dispatcher lock");
}

//#endregion
//#region src/presentation-config.ts
const PRESENTATION_CONFIG_PATH = "/lazymind-workflow/config";
const CONFIG_KEY = "__LAZYMIND_WORKFLOW_PRESENTATION__";
/** DSH loads browser plugins independently of the Node plugin's config. */
function installPresentationConfig(ctx, source) {
	const current = () => {
		const config = typeof source === "function" ? source() : source;
		return config && presentationLink("config-check", config.webUrl) ? {
			serverName: config.serverName,
			webUrl: config.webUrl
		} : void 0;
	};
	ctx.inject(["webServer"], (scope) => {
		scope.effect(() => scope.webServer.register({
			kind: "exact",
			path: PRESENTATION_CONFIG_PATH,
			handler(req, res) {
				res.setHeader("Cache-Control", "no-store");
				res.setHeader("Content-Type", "application/json");
				if (req.method !== "GET") {
					res.statusCode = 405;
					res.end();
					return;
				}
				res.end(JSON.stringify({ config: current() ?? null }));
			}
		}));
	});
	ctx.on("webserver/index-inject", (table) => {
		const config = current();
		if (!config) return;
		table.push({
			kind: "global",
			name: CONFIG_KEY,
			value: {
				serverName: config.serverName,
				webUrl: config.webUrl
			}
		});
	});
}

//#endregion
//#region src/connection.ts
/** Resolve through the connector so both runtimes share one configuration policy. */
function resolveConnection(config, signal) {
	if (!isAbsolute(config.connectorConfig ?? "") || !isAbsolute(config.command ?? "")) return Promise.reject(/* @__PURE__ */ new Error("Reconnect DSH from LazyMind to configure its connection"));
	return new Promise((resolve, reject) => {
		execFile(config.command, [
			"internal",
			"connection",
			"resolve"
		], {
			env: {
				...process.env,
				LAZYMIND_CONNECTOR_CONFIG: config.connectorConfig
			},
			timeout: 1e4,
			maxBuffer: 64 * 1024,
			windowsHide: true,
			signal
		}, (error, stdout) => {
			if (error) {
				reject(/* @__PURE__ */ new Error(`LazyMind connection unavailable (${config.connectorConfig}); check its configuration or sign in again`));
				return;
			}
			try {
				const value = JSON.parse(stdout);
				if (value.provider !== "deepseek-harness" || !value.webUrl || !value.bridgeUrl || !value.pairingFile || !value.serverName || !value.revision) throw new Error("Invalid DSH connection");
				resolve(value);
			} catch (error$1) {
				reject(error$1);
			}
		});
	});
}
/** Serial refresh: never keep an old controller after invalidation or overlap owners. */
function watchConnection(resolve, install, unavailable, interval = 3e3) {
	const lifetime = new AbortController();
	let readyResolve;
	let readyReject;
	const ready = new Promise((resolve$1, reject) => {
		readyResolve = resolve$1;
		readyReject = reject;
	});
	let dispose;
	let fingerprint = "";
	let wake;
	const stopCurrent = async (error) => {
		const previous = dispose;
		dispose = void 0;
		fingerprint = "";
		unavailable(error);
		await previous?.();
	};
	const done = (async () => {
		try {
			while (!lifetime.signal.aborted) {
				try {
					const next = await resolve(lifetime.signal);
					if (lifetime.signal.aborted) break;
					const key = JSON.stringify(next);
					if (key !== fingerprint) {
						await stopCurrent();
						if (lifetime.signal.aborted) break;
						dispose = await install(next);
						fingerprint = key;
						readyResolve();
					}
				} catch (error) {
					readyReject(error);
					await stopCurrent(error);
				}
				if (!lifetime.signal.aborted) await new Promise((ready$1) => {
					const timer = setTimeout(ready$1, interval);
					wake = () => {
						clearTimeout(timer);
						ready$1();
					};
				});
			}
		} finally {
			readyResolve();
			await stopCurrent();
		}
	})();
	return Object.assign(async () => {
		lifetime.abort();
		wake?.();
		await done;
	}, { ready });
}

//#endregion
//#region src/mcp-readiness.ts
/** A cached tool schema alone survives MCP disconnection in DSH. The resource
* provider checks the current MCP client before answering even when that server
* has no resource capability, so this also verifies the live connection without
* invoking a Workflow tool or reading any resource contents. */
function mcpReadiness(ctx, serverName) {
	let resources;
	ctx.inject(["mcpResources"], (injected) => {
		resources = injected.mcpResources;
		injected.effect(() => () => {
			resources = void 0;
		});
	});
	return async (signal, onIssue) => {
		const toolsReady = () => {
			try {
				const operations = new Set(toolDefinitions(ctx.tools).map((tool) => workflowOperation(tool.name, serverName)));
				return [
					"start",
					"state",
					"step_begin"
				].every((operation) => operations.has(operation));
			} catch (error) {
				onIssue?.(toolIssue(error));
				return false;
			}
		};
		const current = resources;
		if (signal.aborted || !current || !toolsReady()) return false;
		const bounded = new AbortController();
		let interrupt$1;
		const interrupted = new Promise((_resolve, reject) => {
			interrupt$1 = () => {
				bounded.abort();
				reject(/* @__PURE__ */ new Error("MCP readiness check interrupted"));
			};
		});
		const timer = setTimeout(interrupt$1, 2e3);
		signal.addEventListener("abort", interrupt$1, { once: true });
		try {
			await Promise.race([interrupted, current.request(serverName, { method: "resources/list" }, {
				agent: void 0,
				signal: bounded.signal
			})]);
			return !signal.aborted && current === resources && toolsReady();
		} catch {
			return false;
		} finally {
			clearTimeout(timer);
			signal.removeEventListener("abort", interrupt$1);
			bounded.abort();
		}
	};
}

//#endregion
//#region src/outbound-chat.ts
const digest = (input) => createHash("sha256").update(input).digest("hex");
const activeNativePrompts = /* @__PURE__ */ new WeakMap();
function observeChatReviews(ctx, pairing, serverName) {
	return ctx.on("tools/result", (exec, result) => {
		if (result.isError || !result.concludesTurn || !exec.agent || !workflowOperation(exec.name, serverName) || readControl(result.value)?.continuation !== "awaiting_user") return;
		if (!isManagedThread(exec.agent.session.id, pairing)) {
			const request = activeNativePrompts.get(exec.agent);
			if (!request) return;
			const turn = readTurn(exec.agent, request);
			if (!turn.matched || turn.otherUser || turn.reason) return;
		}
		exec.agent.session.append("lazymind/workflow-awaiting-user", { rootCallId: exec.rootCallId });
	});
}
function readTurn(agent, requestId) {
	let matched = false, otherUser = false, awaitingUser = false;
	const reviewCalls = /* @__PURE__ */ new Set();
	let text = [];
	for (const event of agent.session.ownEvents()) {
		if (event.type === "turn/start") {
			matched = otherUser = false;
			text = [];
		}
		if (event.type === "user/message") {
			const source = object(event.data.source);
			if (source?.kind === "user") if (source.rpcId === requestId) matched = true;
			else otherUser = true;
		}
		if (!matched) continue;
		if (event.type === "step/start") {
			reviewCalls.clear();
			awaitingUser = false;
		}
		if (event.type === "lazymind/workflow-awaiting-user") reviewCalls.add(event.data.rootCallId);
		if (event.type === "tool/result" && reviewCalls.size) {
			const [block] = event.data.message.content;
			if (reviewCalls.has(block.toolCallId) && !block.isError) awaitingUser = true;
		}
		if (event.type === "assistant/message") {
			const content = visibleText(event.data.message);
			if (content) text.push(content);
		}
		if (event.type === "turn/end") return {
			matched,
			otherUser,
			reason: event.data.reason.kind,
			text,
			awaitingUser
		};
	}
	return {
		matched,
		otherUser,
		reason: void 0,
		text,
		awaitingUser
	};
}
function queued(agent, requestId) {
	return [...agent.inbox.nextTurn, ...agent.inbox.nextStep].find((item) => object(item.source)?.rpcId === requestId);
}
async function interrupt(ctx, agent, id) {
	const sessionId = agent.session.id;
	const pending = queued(agent, id);
	if (pending) await ctx.sessionController.updateQueue({
		sessionId,
		itemId: pending.id,
		action: { kind: "remove" }
	});
	else {
		const turn = readTurn(agent, id);
		if (turn.matched && !turn.reason && !turn.otherUser) ctx.sessionController.cancel({ sessionId });
	}
}
async function untilAborted(promise, signal) {
	signal.throwIfAborted();
	const ended = Promise.withResolvers();
	const abort = () => ended.reject(signal.reason);
	signal.addEventListener("abort", abort, { once: true });
	try {
		return await Promise.race([promise, ended.promise]);
	} finally {
		signal.removeEventListener("abort", abort);
	}
}
var ChatFailure = class extends Error {};
async function executeChat(ctx, bridge, pairing, run, lifetime) {
	if (run.provider !== "deepseek-harness" || run.host_id !== pairing.connector_id) return;
	const lease = new AbortController();
	const signal = AbortSignal.any([lease.signal, lifetime]);
	const id = run.provider_thread_id || managedThreadId(run.run_id, pairing);
	const native = !isManagedThread(id, pairing);
	const requestId = native ? managedThreadId(run.run_id, pairing) : digest("dsh-prompt:" + run.run_id);
	let agent;
	async function heartbeat() {
		if ((await bridge.heartbeatChat(run, signal)).stop_requested) lease.abort();
	}
	async function emit(event, part = 0) {
		const id$1 = digest(`${run.run_id}:${event.type}:${part}`);
		for (;;) {
			signal.throwIfAborted();
			try {
				await bridge.publishChat(run, id$1, event, signal);
				return;
			} catch (error) {
				if (error instanceof BridgeError && error.status < 500 && error.status !== 429) {
					if ([
						401,
						403,
						409,
						410
					].includes(error.status)) lease.abort();
					throw error;
				}
				await setTimeout$1(250, void 0, { signal });
			}
		}
	}
	const monitoring = (async () => {
		while (!signal.aborted) {
			await setTimeout$1(2e3, void 0, { signal });
			await heartbeat();
		}
	})().catch(() => lease.abort());
	try {
		await heartbeat();
		signal.throwIfAborted();
		if (run.action !== "finalize") {
			if (native) {
				if (run.action === "start" || id.startsWith("session-lm-")) throw new ChatFailure("DSH thread does not belong to this connection");
				if (!(await visibleNativeSessions(ctx, pairing, signal)).some((row) => row.sessionId === id)) throw new ChatFailure("DSH thread is unavailable");
			}
			if (!run.provider_thread_id) {
				if (run.action !== "start" && run.action !== "regenerate") throw new ChatFailure("Missing DSH thread");
				if ((await ctx.sessionController.create({ sessionId: id })).sessionId !== id) throw new ChatFailure("DSH returned an unexpected thread");
			}
			const resolved = await ctx.sessionController.resolveAgent(id);
			if ("error" in resolved || resolved.agent.session.id !== id || resolved.agent.session.header.origin === "subagent" || resolved.agent.session.header.delegationDepth) throw new ChatFailure("DSH thread is unavailable");
			agent = resolved.agent;
			if (native) activeNativePrompts.set(agent, requestId);
			await emit({
				type: "thread_started",
				provider_thread_id: id
			});
			let turn = readTurn(agent, requestId);
			if (!turn.matched && !queued(agent, requestId)) {
				if (run.action === "recover") throw new ChatFailure("DSH could not verify delivery of the previous prompt");
				signal.throwIfAborted();
				await ctx.sessionController.prompt({
					sessionId: agent.session.id,
					requestId,
					mode: "queue",
					content: [{
						type: "text",
						text: run.prompt
					}]
				}, signal);
			}
			if (!turn.reason) {
				await untilAborted(agent.whenIdle(), signal);
				turn = readTurn(agent, requestId);
			}
			if (turn.otherUser || turn.reason !== "completed" || !turn.text.length && !turn.awaitingUser) throw new ChatFailure("DSH did not complete this prompt with a separate text response");
			const response = turn.text.length ? turn.text.join("\n\n") : "工作流已暂停，等待你确认后继续。";
			let part = 0;
			for (const chunk of response.matchAll(/[\s\S]{1,65536}/gu)) await emit({
				type: "message",
				text: chunk[0]
			}, part++);
			await emit({ type: "turn_completed" });
		}
		await emit({ type: "completed" });
	} catch (error) {
		if (!signal.aborted) await emit({
			type: "failed",
			error: error instanceof ChatFailure ? error.message : "DSH execution failed"
		});
	} finally {
		if (native && agent) activeNativePrompts.delete(agent);
		const interrupted = signal.aborted;
		lease.abort();
		await monitoring;
		if (interrupted && agent) await interrupt(ctx, agent, requestId);
	}
}
async function pollChat(ctx, bridge, pairing, signal) {
	let status = { ready: false };
	let refreshAt = 0;
	while (!signal.aborted) try {
		if (Date.now() >= refreshAt) {
			try {
				const catalog = await untilAborted(ctx.sessionController.modelCatalog(), AbortSignal.any([signal, AbortSignal.timeout(5e3)]));
				status = catalog.default?.model && catalog.routableProviders.includes(catalog.default.provider) && catalog.groups.some((group) => group.id === catalog.default.provider && group.models.some((model) => model.id === catalog.default.model)) ? { ready: true } : {
					ready: false,
					unavailable_reason: "DSH default model unavailable"
				};
			} catch {
				status = {
					ready: false,
					unavailable_reason: "DSH execution unavailable"
				};
			}
			refreshAt = Date.now() + 15e3;
		}
		const { run } = await bridge.claimChat(status, signal);
		if (run && status.ready) await executeChat(ctx, bridge, pairing, run, signal);
		else await setTimeout$1(1e3, void 0, { signal });
	} catch (error) {
		if (signal.aborted) break;
		await setTimeout$1(error instanceof BridgeError && error.status === 404 ? 15e3 : 2e3, void 0, { signal }).catch(() => {});
	}
}

//#endregion
//#region src/connector-build.ts
const connectorBuild = "0.1.6+a9215118bd558c2e";

//#endregion
//#region src/binding-rpc.ts
const channel = "/api";
const endpoint = "lazymind/workflow-binding";
const identifier = /^[A-Za-z0-9_-]{1,256}$/;
const buildIdentifier = /^[0-9][A-Za-z0-9.-]{0,63}\+[a-f0-9]{16}$/;
function installBindingRPC(ctx, source, report) {
	ctx.inject(["connection", "sessionController"], (scope) => {
		scope.get("connection")?.fetch?.register({
			path: channel + "/lazymind/workflow-binding",
			methods: ["POST"],
			requestBody: "buffered",
			async fetch(request) {
				const body = object(await request.json().catch(() => void 0));
				const payload = object(body?.payload);
				const sessionId = payload?.sessionId;
				const clientBuild = typeof payload?.clientBuild === "string" && buildIdentifier.test(payload.clientBuild) ? payload.clientBuild : void 0;
				if (body?.type !== "client-request" || body.method !== endpoint || typeof body.rpcId !== "string" || !identifier.test(body.rpcId) || sessionId !== null && (typeof sessionId !== "string" || !identifier.test(sessionId))) return new Response(null, { status: 400 });
				const response = (binding, config) => {
					if (!request.signal.aborted) report(sessionId === null ? "waiting-session" : binding.status, clientBuild);
					return Response.json({
						type: "server-response",
						rpcId: body.rpcId,
						result: {
							ok: true,
							value: {
								sessionId,
								binding,
								config: config && {
									serverName: config.serverName,
									webUrl: config.webUrl
								}
							}
						}
					}, { headers: { "Cache-Control": "no-store" } });
				};
				const active = source();
				if (!active) return response({ status: "access-denied" }, null);
				if (sessionId === null) return response({ status: "unbound" }, active.config);
				if (clientBuild && clientBuild !== connectorBuild) return response({ status: "unavailable" }, active.config);
				try {
					const { items } = await scope.sessionController.list({}, request.signal);
					if (!items.some((item) => item.sessionId === sessionId)) return response({ status: "unavailable" }, active.config);
					const binding = await active.lookup(sessionId, request.signal);
					if (active !== source()) return response({ status: "access-denied" }, null);
					return response(binding, active.config);
				} catch {
					return active === source() ? response({ status: "unavailable" }, active.config) : response({ status: "access-denied" }, null);
				}
			}
		});
	});
}

//#endregion
//#region src/index.ts
const processStartedAt = Math.round(Date.now() - process.uptime() * 1e3);
const processInstance = randomUUID();
const inject = [
	"tools",
	"agents",
	"sessionController",
	"sessionQuery",
	"workspaceRegistry"
];
/** Pairing and live addresses are resolved together; inherited endpoint env is ignored. */
async function apply(ctx, config) {
	let presentation;
	let binding;
	let panel;
	let clientBuild;
	let lastError = "";
	const readiness = /* @__PURE__ */ new Map();
	installPresentationConfig(ctx, () => presentation);
	installBindingRPC(ctx, () => binding, (status, build) => {
		if (status !== "waiting-session") panel = {
			status,
			at: Date.now()
		};
		if (build) clientBuild = build;
	});
	const stop = watchConnection((signal) => resolveConnection(config, signal), async (current) => {
		const pairing = await loadPairing(current.pairingFile);
		const instance = randomUUID();
		const release = await dispatcherLock(current.pairingFile, instance, processInstance);
		try {
			let mcpReady = readiness.get(current.serverName);
			if (!mcpReady) {
				mcpReady = mcpReadiness(ctx, current.serverName);
				readiness.set(current.serverName, mcpReady);
			}
			const identity = current.configRevision && pairing.runtime_revision ? {
				"X-LazyMind-DSH-Dispatcher": instance,
				"X-LazyMind-DSH-Process": processInstance,
				"X-LazyMind-DSH-Config-Revision": current.configRevision,
				"X-LazyMind-DSH-Pairing-Revision": pairing.runtime_revision
			} : {};
			const host = new DshBridge(current.bridgeUrl, pairing, async () => identity);
			const { dispose, refreshToolIssue } = installHost(ctx, host, current, instance, pairing);
			const runtimeHeaders = async (signal) => {
				let issue;
				const ready = await mcpReady(signal, (value) => {
					issue = value;
				});
				issue ??= refreshToolIssue();
				return {
					...identity,
					"X-LazyMind-MCP-Ready": ready && !issue ? "1" : "0",
					...issue ? { "X-LazyMind-DSH-Tool-Issue": issue } : {},
					"X-LazyMind-DSH-Build": connectorBuild,
					"X-LazyMind-DSH-Process": processInstance,
					"X-LazyMind-DSH-Process-Started-At": String(processStartedAt),
					"X-LazyMind-DSH-Panel": panel && Date.now() - panel.at < 2e4 ? panel.status : "waiting-session",
					...clientBuild ? { "X-LazyMind-DSH-Client-Build": clientBuild } : {}
				};
			};
			const stopReviewObserver = observeChatReviews(ctx, pairing, current.serverName);
			const runtimeLifetime = new AbortController();
			const heartbeat = current.configRevision && pairing.runtime_revision ? reportRuntime(host, runtimeHeaders, runtimeLifetime.signal) : Promise.resolve();
			const history = pollNativeConversations(ctx, pairing, (snapshot, signal) => host.syncConversation({
				...snapshot,
				can_resume: true
			}, signal), (visible, signal) => host.syncConversation(visible === null ? { session_access_enabled: false } : { visible_thread_ids: visible }, signal), (signal) => host.conversationAccessRevision(signal), runtimeLifetime.signal);
			const polling = pollChat(ctx, host, pairing, runtimeLifetime.signal);
			presentation = {
				serverName: current.serverName,
				webUrl: current.webUrl
			};
			binding = {
				lookup: host.lookupBinding("deepseek-harness"),
				config: presentation
			};
			lastError = "";
			return async () => {
				runtimeLifetime.abort();
				stopReviewObserver();
				try {
					const failure = (await Promise.allSettled([
						heartbeat,
						polling,
						history,
						dispose()
					])).find((result) => result.status === "rejected");
					if (failure) throw failure.reason;
				} finally {
					await release();
				}
			};
		} catch (error) {
			await release();
			throw error;
		}
	}, (error) => {
		presentation = void 0;
		binding = void 0;
		panel = void 0;
		clientBuild = void 0;
		const message = error instanceof Error ? error.message : "";
		if (message && message !== lastError) console.warn("LazyMind Workflow:", message);
		if (message) lastError = message;
	});
	ctx.effect(() => stop);
	await stop.ready.catch(() => {});
}

//#endregion
export { apply, connectorBuild, inject };