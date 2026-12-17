package doc

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"sync"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

// Cache only immutable searchable text. No original bytes, queries, answers,
// credentials or permission decisions. Source verification and the final
// account, ACL and membership checks still run on every request.
type evidenceLine struct {
	page              int
	kind, raw, folded string
}
type evidenceStamp struct {
	key   [32]byte
	files map[string]os.FileInfo
}

func evidenceVersion(row orm.Document, source, digest string, jobs []orm.AsyncJob) (evidenceStamp, bool) {
	var s evidenceStamp
	if len(jobs) > 32 {
		return s, false
	}
	h := sha256.New()
	enc := json.NewEncoder(h)
	if enc.Encode([]string{row.DatasetID, row.ID, source, digest}) != nil {
		return s, false
	}
	s.files = make(map[string]os.FileInfo)
	track := func(name string) bool {
		if name == "" {
			return true
		}
		if len(name) > 4096 {
			return false
		}
		info, err := os.Stat(name)
		if err != nil && !os.IsNotExist(err) {
			return false
		}
		s.files[name] = info
		return true
	}
	for _, model := range []string{"vlm", "pipeline"} {
		path := pdfir.CachePath(source, digest, model)
		if path == "" {
			return s, false
		}
		for _, candidate := range sharedArchivePaths(source, path) {
			if !track(candidate) {
				return s, false
			}
		}
	}
	for _, job := range jobs {
		if enc.Encode([]string{job.ID, job.Status, string(job.PayloadJSON), string(job.ResultJSON)}) != nil {
			return s, false
		}
		if job.Status != "succeeded" {
			continue
		}
		var artifact pdfIRResult
		if json.Unmarshal(job.ResultJSON, &artifact) != nil || !track(artifact.IRPath) || !track(artifact.RawPath) {
			return s, false
		}
	}
	copy(s.key[:], h.Sum(nil))
	return s, true
}
func (s evidenceStamp) same(other evidenceStamp) bool {
	if s.key != other.key || len(s.files) != len(other.files) {
		return false
	}
	for name, f := range s.files {
		g, ok := other.files[name]
		if !ok || (f == nil) != (g == nil) {
			return false
		}
		if f != nil && (!os.SameFile(f, g) || f.Size() != g.Size() || !f.ModTime().Equal(g.ModTime()) || f.Mode() != g.Mode()) {
			return false
		}
	}
	return true
}

type evidenceEntry struct {
	stamp evidenceStamp
	lines []evidenceLine
	size  int
	until time.Time
}
type evidenceCache struct {
	sync.Mutex
	used, limit int
	order       list.List
	entries     map[[32]byte]*list.Element
}

var originalTexts = evidenceCache{limit: 96 << 20}

func (c *evidenceCache) remove(e *list.Element) {
	v := c.order.Remove(e).(*evidenceEntry)
	delete(c.entries, v.stamp.key)
	c.used -= v.size
}
func (c *evidenceCache) get(s evidenceStamp) []evidenceLine {
	c.Lock()
	defer c.Unlock()
	e := c.entries[s.key]
	if e == nil {
		return nil
	}
	v := e.Value.(*evidenceEntry)
	if !v.stamp.same(s) || time.Now().After(v.until) {
		c.remove(e)
		return nil
	}
	c.order.MoveToFront(e)
	return v.lines
}
func (c *evidenceCache) put(s evidenceStamp, lines []evidenceLine, size int) {
	size += 1024 + cap(lines)*64
	for path := range s.files {
		size += len(path) + 512
	}
	if len(lines) == 0 || size > c.limit {
		return
	}
	c.Lock()
	defer c.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]*list.Element)
	}
	if e := c.entries[s.key]; e != nil {
		c.remove(e)
	}
	for c.used+size > c.limit {
		c.remove(c.order.Back())
	}
	c.entries[s.key] = c.order.PushFront(&evidenceEntry{s, lines, size, time.Now().Add(15 * time.Minute)})
	c.used += size
}

func (out *OriginalEvidenceResult) searchCurrent(ctx context.Context, row orm.Document, source string, terms []string) {
	jobs, err := pdfIRJobs(ctx, row)
	if err != nil {
		return
	}
	stamp, cacheable := evidenceVersion(row, source, out.SHA, jobs)
	if cacheable {
		if lines := originalTexts.get(stamp); lines != nil {
			out.Status = "ready"
			for _, line := range lines {
				out.matchLine(line, terms)
			}
			return
		}
	}
	state := pdfIRStatusFromJobsWithProjection(row, out.SHA, jobs, false)
	state.addSearchRegions()
	var lines []evidenceLine
	size := 0
	out.visit(state, func(line evidenceLine) {
		out.matchLine(line, terms)
		if !cacheable {
			return
		}
		size += len(line.raw) + len(line.folded)
		if size+64*(len(lines)+1) > 4<<20 {
			cacheable = false
			lines = nil
			return
		}
		lines = append(lines, line)
	})
	if cacheable && out.Status == "ready" && ctx.Err() == nil {
		if after, ok := evidenceVersion(row, source, out.SHA, jobs); ok && stamp.same(after) {
			originalTexts.put(stamp, lines, size)
		}
	}
}
