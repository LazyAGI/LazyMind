package common

// Authoring and reuse errors retain distinct causes in public responses.
func init() {
	registerAdditionalErrorAlias("task context requires conversation and requests", "Task context requires a conversation and requests", 400, 2006120)
	registerAdditionalErrorAlias("read conversation failed", "Conversation could not be read", 500, 2006121)
	registerAdditionalErrorAlias("read source history failed", "Source history could not be read", 500, 2006122)
	registerAdditionalErrorAlias("task context requires idempotency_key", "Task context requires an idempotency key", 400, 2006123)
	registerAdditionalErrorAlias("idempotency key already used for a different or deleted draft", "This creation operation belongs to a different or deleted draft", 409, 2006124)
	registerAdditionalErrorAlias("read operation failed", "Authoring operation could not be read", 500, 2006125)
	registerAdditionalErrorAlias("files or task_context required", "Draft files or task context are required", 400, 2006126)
	registerAdditionalErrorAlias("read failed", "Resource could not be read", 500, 2006127)
	registerAdditionalErrorAlias("task context already bound", "This draft already has a different task context", 409, 2006128)
	registerAdditionalErrorAlias("reuse response is missing", "Reuse assessment response is missing", 502, 2006129)
	registerAdditionalErrorAlias("evaluation wait requires incomplete evidence and no actionable gap or amendment", "Evaluation can wait only for missing evidence without an actionable gap or amendment", 400, 2006130)
	registerAdditionalErrorAlias("evaluation wait requires unique unexecuted evidence producers", "Deferred evaluation requires distinct unexecuted evidence steps", 400, 2006131)
	registerAdditionalErrorPattern("reuse witness does not match material %s", "Reuse evidence does not match its material", 400, 2006132)
	registerAdditionalErrorAlias("cannot plan reuse for an invalid graph", "Reuse cannot be planned for an invalid workflow graph", 400, 2006133)
	registerAdditionalErrorAlias("reuse response must cover every candidate exactly once", "Reuse assessment must cover each candidate exactly once", 400, 2006134)
	registerAdditionalErrorAlias("workflow is disabled", "Workflow execution is disabled", 403, 2006135)
	registerAdditionalErrorAlias("input must name an external material", "Input must refer to an external workflow material", 400, 2006136)
	registerAdditionalErrorAlias("multiple resources require a list material", "Multiple resources require a list material", 400, 2006137)
}
