package common

import "net/http"

func init() {
	registerAdditionalErrorAlias("预切片正文尚未导入完成", "Prebuilt text import is still in progress", http.StatusServiceUnavailable, 2005800)
	registerAdditionalError("scope must be index", http.StatusBadRequest, 2005801)
	registerAdditionalError("indexed confirmation requires a prebuilt install", http.StatusBadRequest, 2005802)
	registerAdditionalError("could not verify prebuilt knowledge release", http.StatusBadGateway, 2005803)
	registerAdditionalError("could not read prebuilt knowledge release", http.StatusBadGateway, 2005804)
	registerAdditionalError("processing_level requires a prebuilt install", http.StatusBadRequest, 2005805)
	registerAdditionalError("prebuilt install preview is not available for this item", http.StatusNotFound, 2005806)
	registerAdditionalError("prebuilt installation is not ready for update", http.StatusConflict, 2005807)
	registerAdditionalError("prebuilt documents are not ready for update", http.StatusConflict, 2005808)
	registerAdditionalError("could not verify the prebuilt release for update", http.StatusBadGateway, 2005809)
	registerAdditionalError("prebuilt update preview is unavailable for this installation", http.StatusConflict, 2005810)
	registerAdditionalError("prebuilt documents are not ready for update preview", http.StatusConflict, 2005811)
	registerAdditionalError("knowledge market update preview changed", http.StatusConflict, 2005812)
	registerAdditionalError("install confirmation is no longer current; preview again", http.StatusConflict, 2005813)
	registerAdditionalError("confirmation_token is required for indexed installation", http.StatusBadRequest, 2005814)
	registerAdditionalError("processing_level must be chunked or indexed", http.StatusBadRequest, 2005815)
	registerAdditionalError("knowledge base source changed; retry installation", http.StatusConflict, 2005816)
	registerAdditionalError("could not verify current prebuilt knowledge release for indexing", http.StatusBadGateway, 2005817)

	for _, source := range []string{
		"--catalog, --item-id, --source-dir and --output-dir are required",
		"tabular prebuilt publication requires stable_id_fields",
		"no source files matched the catalog adapter",
		"the catalog adapter produced no documents",
		"source-dir must be a directory, not a symbolic link",
		"output-dir must be outside the source snapshot",
		"output-dir already exists",
		"catalog adapter produced an unsafe file path",
		"catalog adapter produced a document without a source or title",
		"prebuilt update requires a markdown preview",
		"prebuilt release url must be https or loopback http",
		"stable_id_fields must contain distinct nonempty column names",
	} {
		registerAdditionalErrorAlias(source, "Invalid request", http.StatusBadRequest, ErrCodeInvalidParams)
	}

	for _, source := range []string{
		"catalog item %q has no source adapter",
		"duplicate catalog item %q",
		"unknown catalog item %q",
		"unsafe source path %q",
		"source path %q is not a regular file",
		"tabular document in %q needs a nonempty stable_id_fields key",
		"unsafe or duplicate document path %q for source %q",
		"knowledge market catalog item %q must set prebuilt_release_url at the item level",
		"knowledge market catalog item %q",
	} {
		registerAdditionalErrorPattern(source, "Invalid request", http.StatusBadRequest, ErrCodeInvalidParams)
	}

	for _, source := range []string{
		"prebuilt dataset identity does not match",
		"prebuilt market reembed batch is no longer available to send",
		"the confirmed market embedding model is no longer available",
		"prebuilt market index retry target changed before dispatch",
		"prebuilt market library no longer accepts this index request",
		"prebuilt market document no longer has its imported text binding",
		"prebuilt market text import is not ready to index",
		"prebuilt market library changed before indexing",
		"prebuilt market document changed before indexing",
		"current document is not a prebuilt market import",
		"existing prebuilt update candidate differs from its verified package",
		"waiting for prebuilt update worker",
		"prebuilt update no longer matches the installed document",
		"previous market task was not the document import",
		"prebuilt document changed before update publication",
		"previous prebuilt import task changed during publication",
		"prebuilt document processing state disappeared before publication",
		"prebuilt addition no longer matches the installed knowledge base",
		"waiting for prebuilt text import to finish",
		"prebuilt index dispatch has already started for this job",
		"prebuilt index install lease was lost before dispatch could be registered",
		"prebuilt index dispatch job lease expired",
		"no confirmed prebuilt index failure to retry",
		"installed original-source dataset cannot be replaced by a prebuilt install",
		"prebuilt update job lease expired",
		"metadata changes to unchanged prebuilt objects are not supported",
		"prebuilt installation does not match its manifest",
		"prebuilt release identity was reused",
	} {
		registerAdditionalErrorAlias(source, "Conflict", http.StatusConflict, ErrCodeConflict)
	}

	registerAdditionalErrorAlias("rag component is required for prebuilt market indexing", "Enable the RAG component before indexing", http.StatusConflict, 2004972)

	for _, source := range []string{
		"prebuilt update worker did not import the candidate",
		"docserver did not confirm the prebuilt update candidate",
		"submit prebuilt document retry",
		"prebuilt download redirected outside its configured origin",
		"http request failed",
		"download prebuilt release",
		"prebuilt download exceeds the size limit",
		"prebuilt manifest checksum mismatch",
		"prebuilt manifest size or chunk count mismatch",
		"prebuilt release exceeds the decoded size limit",
		"decoded size, format or chunk checksum mismatch",
		"prebuilt node metadata cannot hide a text node",
		"node source does not match its manifest",
		"missing text or unexpected chunk count",
		"could not verify the confirmed prebuilt indexing model",
		"import prebuilt documents",
		"could not verify the installed prebuilt manifest",
		"could not verify the target prebuilt manifest",
	} {
		registerAdditionalErrorAlias(source, "Upstream service error", http.StatusBadGateway, ErrCodeBadGateway)
	}

	for _, source := range []string{
		"invalid or duplicate prebuilt document %q",
		"prebuilt object %q size or checksum mismatch",
		"invalid prebuilt object %q",
		"could not download changed prebuilt object %q",
	} {
		registerAdditionalErrorPattern(source, "Upstream service error", http.StatusBadGateway, ErrCodeBadGateway)
	}

	for _, source := range []string{
		"prebuilt market reembed submission has no confirmed receipt",
		"prebuilt market document processing state is missing",
		"reserve prebuilt update candidate",
		"stage prebuilt update files",
		"find previous prebuilt update submission",
		"submit prebuilt update candidate",
		"observe prebuilt update worker",
		"find previous prebuilt import task",
		"store prebuilt chunks",
		"prebuilt retry attempt is missing",
		"indexed install payload is missing its confirmed prebuilt release or model",
		"the prebuilt text import bindings are incomplete",
		"the prebuilt text import has no docserver binding",
		"the prebuilt text import receipts are incomplete",
		"the prebuilt text import receipt does not match its document",
		"save prebuilt install failure",
		"prebuilt text import requires the rag component",
		"prebuilt installation is missing document tasks",
		"prebuilt installation has an invalid document task mapping",
	} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusInternalServerError, ErrCodeInternal)
	}
}
