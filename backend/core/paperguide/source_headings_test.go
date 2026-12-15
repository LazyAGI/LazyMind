package paperguide

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

func TestJointConclusionHeadings(t *testing.T) {
	for _, title := range []string{"8 CONCLUSION AND FUTURE WORK", "6 Discussion and Conclusion", "6. Conclusion and Outlook", "7 Conclusions and Future Work"} {
		_, kind := SourceHeading(pdfir.Block{Type: "text", Text: title})
		if kind != "conclusion" {
			t.Errorf("%q: got %q", title, kind)
		}
	}
	for _, title := range []string{"6. Conclusion and Outlook ........ 15", "6 Discussion and Conclusion 16", "Our discussion and conclusion", "A Large Model", "A. Smith, J. Doe. 2021."} {
		if _, kind := SourceHeading(pdfir.Block{Type: "text", Text: title}); kind != "" {
			t.Errorf("false heading: %q", title)
		}
	}
}

func TestSourceHeadingHistory(t *testing.T) {
	d, id := fixture(t)
	d.Blocks = nil
	for _, line := range []string{"A Large Model", "6. Conclusion and Outlook", "We conclude.", "References", "A. Smith, J. Doe. 2021.", "A Survey of Learning. 2022.", "A. Appendix", "Training details.", "B Experimental details", "More details."} {
		d.Blocks = append(d.Blocks, pdfir.Block{ID: pdfir.Digest(line), Type: "text", Text: line, Page: 0})
	}
	old, err := buildSourceSnapshot(d, id, "paper-guide-source-v6")
	if err != nil {
		t.Fatal(err)
	}
	now, err := BuildSourceSnapshot(d, id)
	if err != nil {
		t.Fatal(err)
	}
	if old.Coverage.Appendix || old.Coverage.Conclusion || len(old.Sections) != 2 {
		t.Fatal("v6 grouping changed")
	}
	if !now.Coverage.Appendix || !now.Coverage.Conclusion || len(now.Sections) != 5 || now.Sections[3].Title != "A. Appendix" || now.Sections[4].Title != "B Experimental details" {
		t.Fatalf("sections: %+v", now.Sections)
	}
	if old.SnapshotFilename() == now.SnapshotFilename() || old.Evidence[0].ID == now.Evidence[0].ID {
		t.Fatal("cross-version cache alias")
	}
	for _, s := range []GuideSourceSnapshot{old, now} {
		if !s.MatchesSnapshotFilename(s.SnapshotFilename()) || s.MatchesSnapshotFilename("wrong.json") || (GuideSourceSnapshot{}).MatchesSnapshotFilename(s.SnapshotFilename()) {
			t.Fatal("proof filename binding lost")
		}
		if err := ValidateSnapshot(s, id, s.IRDigest); err != nil {
			t.Fatal(err)
		}
		s.Sections[0].Title = "tampered"
		if ValidateSnapshot(s, id, s.IRDigest) == nil {
			t.Fatal("section change accepted")
		}
	}
}

func TestFrozenV6Contract(t *testing.T) {
	m := ModelIdentity{ID: "m"}
	r := orm.PaperGuideRevision{SourceSHA256: "hash", IRDigest: "ir", ModelJSON: string(mustJSON(m)), SnapshotPath: "old"}
	r.Fingerprint = digest([]any{"hash", "ir", "paper-guide-source-v6", TaskVersion, m})
	repo := Repository{}
	if err := repo.CheckContract(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	r.Fingerprint = digest([]any{"hash", "ir", "paper-guide-source-v6", "different-task", m})
	if repo.CheckContract(t.Context(), r) != ErrRegenerate {
		t.Fatal("accepted mismatched task")
	}
}

// Optional local replay reads frozen catalogs only. No PDF text is exported.
func TestReplayFrozenV6Headings(t *testing.T) {
	paths := os.Getenv("LAZYMIND_HEADING_REPLAY")
	if paths == "" {
		t.Skip("set LAZYMIND_HEADING_REPLAY to a path list of v6 snapshots")
	}
	for _, path := range filepath.SplitList(paths) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var old GuideSourceSnapshot
		if err := json.Unmarshal(raw, &old); err != nil {
			t.Fatal(err)
		}
		if old.CatalogVersion != "paper-guide-source-v6" || old.SnapshotFilename() != filepath.Base(path) {
			t.Fatal("unexpected v6 path")
		}
		if err := ValidateSnapshot(old, old.Identity, old.IRDigest); err != nil {
			t.Fatal(err)
		}
		d := pdfir.Document{Precision: old.Precision, Version: old.IRVersion, ProjectionVersion: old.ProjectionVersion, SourceSHA256: old.Identity.SourceSHA256, Parser: old.Parser, CoordinateSpace: old.CoordinateSpace, Pages: old.Pages, Blocks: old.Blocks, Warnings: old.SourceWarnings}
		now, err := BuildSourceSnapshotWithFigureProofs(d, old.Identity, old.FigureProofs)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateSnapshot(now, old.Identity, old.IRDigest); err != nil {
			t.Fatal(err)
		}
		if len(now.Evidence) != len(old.Evidence) {
			t.Fatal("evidence count changed")
		}
		for j, e := range old.Evidence {
			if e.Text != now.Evidence[j].Text || e.SourceBlockID != now.Evidence[j].SourceBlockID {
				t.Fatal("evidence changed")
			}
		}
		names := []string{}
		for _, s := range now.Sections {
			if s.Kind == "appendix" {
				names = append(names, strings.Fields(s.Title)[0])
			}
		}
		t.Logf("%.10s conclusion %t -> %t appendix %t -> %t sections %d -> %d appendix labels %v evidence %d", old.Identity.SourceSHA256, old.Coverage.Conclusion, now.Coverage.Conclusion, old.Coverage.Appendix, now.Coverage.Appendix, len(old.Sections), len(now.Sections), names, len(now.Evidence))
	}
}

func TestFrozenV6ReadAndResume(t *testing.T) {
	d, id := fixture(t)
	old, err := buildSourceSnapshot(d, id, sourceCatalogV6)
	if err != nil {
		t.Fatal(err)
	}
	current, err := BuildSourceSnapshot(d, id)
	if err != nil {
		t.Fatal(err)
	}
	repo := Repository{DB: guideDB(t)}
	scope := Scope{OwnerID: id.OwnerID, DatasetID: id.DatasetID, DocumentID: id.DocumentID, Language: "zh"}
	model := ModelIdentity{ID: "m"}
	rev, err := repo.Create(t.Context(), CreateRevision{Scope: scope, SourceSHA256: id.SourceSHA256, IRDigest: old.IRDigest, SnapshotPath: old.SnapshotFilename(), Model: model})
	if err != nil {
		t.Fatal(err)
	}
	rev.Fingerprint = digest([]any{id.SourceSHA256, old.IRDigest, sourceCatalogV6, TaskVersion, model})
	if err := repo.DB.Model(&rev).Update("fingerprint", rev.Fingerprint).Error; err != nil {
		t.Fatal(err)
	}
	src := &historicalSource{fixtureSource{current, nil}, old}
	svc := Service{Repo: repo, Source: src, Authorize: func(context.Context, Scope, bool) error { return nil },
		ResolveModel: func(context.Context, Scope, string) (ModelIdentity, map[string]any, error) { return model, nil, nil }}
	x := execution{s: svc, scope: scope, rev: rev, model: model, steps: map[string]orm.PaperGuideStep{}}
	if err := x.prepare(t.Context()); err != nil || x.snap.CatalogVersion != sourceCatalogV6 {
		t.Fatalf("resume v6: %v", err)
	}
	src.legacy = current
	if err := x.prepare(t.Context()); err != ErrRegenerate {
		t.Fatalf("version mismatch: %v", err)
	}
	src.legacy = old
	section := teachingSection(RoleBackground)
	section.Version = 1
	section.PublicationStatus = "published"
	section.Blocks[0].EvidenceIDs = []string{old.Evidence[1].ID}
	for _, step := range []StepWrite{{Key: "plan", InputHash: "old-plan", Output: mustJSON(baselinePlan(old))}, {Key: "section:background:v1", InputHash: "old-section", Output: mustJSON(section), Published: true}} {
		if err := repo.PutStep(t.Context(), testFence{repo.DB}, rev.ID, rev.Epoch, step); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Transition(t.Context(), testFence{repo.DB}, rev.ID, rev.Epoch, "completed", ""); err != nil {
		t.Fatal(err)
	}
	article, err := svc.Revision(t.Context(), scope, rev.ID, 0)
	if err != nil || !article.SourceCurrent || len(article.Sections) != 1 {
		t.Fatalf("read v6: %v", err)
	}
	proof, err := svc.Evidence(t.Context(), scope, rev.ID, old.Evidence[1].ID)
	if err != nil || !proof.SourceCurrent || proof.Evidence.ID != old.Evidence[1].ID {
		t.Fatalf("v6 evidence: %v", err)
	}
}
