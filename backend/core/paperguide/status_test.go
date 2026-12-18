package paperguide

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type unavailableGuideSource struct {
	SourceLoader
	err error
}

func (s unavailableGuideSource) Load(context.Context, Scope, bool) (SourceState, error) {
	return SourceState{PrecisionUnavailable: true}, s.err
}

func TestDisabledStatusRetainsReasonWhenSourceIsUnavailable(t *testing.T) {
	svc, scope, _, _ := fastFixture(t)
	svc.Authorize = func(_ context.Context, _ Scope, generate bool) error {
		if generate {
			return ErrDisabled
		}
		return nil
	}
	for _, sourceErr := range []error{nil, ErrSourceChanged} {
		svc.Source = unavailableGuideSource{err: sourceErr}
		status, err := svc.Status(t.Context(), scope)
		if err != nil || !status.CanRead || status.CanGenerate || status.UnavailableReason != ErrDisabled.Error() {
			t.Fatalf("status with source error %v: %+v, %v", sourceErr, status, err)
		}
	}
}

func TestInvalidCurrentEvidenceAllowsOnlyVerifiedHistoryUntilReparsed(t *testing.T) {
	svc, scope, rev, job := fastFixture(t)
	ctx := t.Context()
	svc.Call = func(_ context.Context, task string, input map[string]any, _ map[string]any) (json.RawMessage, error) {
		if task == "paper.explainer.plan" {
			return json.Marshal(fastFixturePlan())
		}
		return json.Marshal(fastFixtureChapter(input["chapter_id"].(string)))
	}
	if _, err := svc.Run(ctx, job, testFence{svc.Repo.DB}); err != nil {
		t.Fatal(err)
	}
	source := svc.Source.(*fixtureSource)
	evidenceID := source.s.Evidence[0].ID
	source.err = ErrEvidence
	status, err := svc.Status(ctx, scope)
	if err != nil || !status.CanRead || status.CanGenerate || status.UnavailableReason != ErrEvidence.Error() ||
		status.SourceSHA256 != rev.SourceSHA256 || status.CurrentIRDigest != "" ||
		status.PublishedRevision == nil || status.PublishedRevision.ID != rev.ID {
		t.Fatalf("missing repair status or historical guide: %+v, %v", status, err)
	}
	article, err := svc.Revision(ctx, scope, rev.ID, 0)
	if err != nil || article.SourceCurrent || len(article.Sections) == 0 {
		t.Fatalf("verified article unavailable or unexpectedly current: %v", err)
	}
	ev, err := svc.Evidence(ctx, scope, rev.ID, evidenceID)
	if err != nil || ev.SourceCurrent || ev.OriginalDisplay != nil || ev.Evidence.Locator.Kind != "page" {
		t.Fatalf("unverified location exposed: %+v, %v", ev, err)
	}
	if _, _, err := svc.Generate(ctx, scope, GenerateRequest{ExpectedSourceHash: rev.SourceSHA256, Regenerate: true}); !errors.Is(err, ErrEvidence) {
		t.Fatalf("generation bypassed validation: %v", err)
	}
	// The original tiny fixture has no body. Supply a new, usable projection
	// for the same PDF and keep the old frozen snapshot independent.
	doc, id := fixture(t)
	doc.Blocks[1].Page = 0
	reparsed, err := BuildSourceSnapshot(doc, id)
	if err != nil {
		t.Fatal(err)
	}
	svc.Source = &fixtureSource{s: reparsed}
	status, err = svc.Status(ctx, scope)
	if err != nil || !status.CanGenerate || status.UnavailableReason != "" || status.CurrentIRDigest != reparsed.IRDigest {
		t.Fatalf("repair did not unblock generation: %+v, %v", status, err)
	}
	svc.Source = source
	source.err = ErrForbidden
	if _, err = svc.Status(ctx, scope); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unexpected source authorization result: %v", err)
	}
	source.err = ErrEvidence
	source.s.Identity.OwnerID = "other"
	if _, err = svc.Revision(ctx, scope, rev.ID, 0); !errors.Is(err, ErrEvidence) {
		t.Fatalf("invalid frozen source accepted: %v", err)
	}
}
