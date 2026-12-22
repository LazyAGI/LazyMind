package desktopupdate

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

func cdcPin(raw []byte) (*Artifact, error) {
	var pin struct {
		Version int    `json:"version"`
		Size    int64  `json:"size"`
		SHA256  string `json:"sha256"`
	}
	if err := decodeStrict(raw, &pin); err != nil || pin.Version != 1 || pin.Size <= 0 || pin.Size > MaxCDCIndexBytes || !digestPattern.MatchString(pin.SHA256) {
		return nil, failure("delta_index_invalid", err)
	}
	return &Artifact{Size: pin.Size, SHA256: pin.SHA256}, nil
}

func cdcIndex(c Config, d Decision, raw []byte) (*Artifact, error) {
	pin, err := cdcPin(raw)
	if err != nil {
		return nil, err
	}
	if d.Status != "direct" || d.Next.Platform != c.Platform || d.Next.Arch != c.Arch || d.Next.Package.UnpackedBytes <= 0 {
		return nil, failure("offer_changed", nil)
	}
	base, err := ResolveURL(c, d.Next.Feed.URL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(base)
	if err != nil || u.RawQuery != "" || !strings.HasSuffix(u.Path, "/releases/"+d.Next.ID+"/feed.json") {
		return nil, failure("delta_index_invalid", err)
	}
	pin.URL = u.JoinPath("..", "cdc-manifest.json.gz").String()
	return pin, nil
}

type cdcRequest struct {
	CDCSpan
	id string
}

// Adjacent missing spans share a request. A server ignoring Range may return
// the complete pack; verify it once and use it for every remaining span.
func (s *cdcStore) download(ctx context.Context, c Config, client *http.Client, index Artifact, stats *DownloadStats, progress func(Progress)) error {
	base, err := url.Parse(index.URL)
	if err != nil {
		return failure("delta_index_invalid", err)
	}
	var needed []cdcRequest
	var total, done int64
	for id, span := range s.chunks {
		if _, ok := s.offsets[id]; !ok {
			needed = append(needed, cdcRequest{span, id})
			total += span.Length
		}
	}
	if len(needed) == 0 {
		// The Electron helper protocol requires a positive progress total.
		return ctx.Err()
	}
	sort.Slice(needed, func(i, j int) bool {
		a, b := needed[i], needed[j]
		if a.Pack == b.Pack {
			return a.Offset < b.Offset
		}
		return a.Pack < b.Pack
	})
	var last time.Time
	report := func() {
		if progress != nil && (done == total || time.Since(last) >= 250*time.Millisecond) {
			progress(Progress{Status: "downloading", DownloadedBytes: done, TotalBytes: total})
			last = time.Now()
		}
	}
	report()
	if client == nil {
		client = updateHTTPClient(c, nil)
		defer client.CloseIdleConnections()
	}
	for len(needed) > 0 {
		first := needed[0]
		end := first.Offset + first.Length
		for _, next := range needed[1:] {
			if next.Pack != first.Pack || next.Offset != end {
				break
			}
			end += next.Length
		}
		address := base.ResolveReference(&url.URL{Path: "../../packs/" + first.Pack + ".pack"}).String()
		data, start, err := fetchCDCRange(ctx, c, client, address, first.CDCSpan, end, stats)
		if err != nil {
			return err
		}
		for len(needed) > 0 && needed[0].Pack == first.Pack && needed[0].Offset < start+int64(len(data)) {
			if err := ctx.Err(); err != nil {
				return err
			}
			r := needed[0]
			at := r.Offset - start
			if err := s.inflate(r, data[at:at+r.Length]); err != nil {
				return err
			}
			done += r.Length
			needed = needed[1:]
		}
		report()
	}
	return ctx.Err()
}

func fetchCDCRange(ctx context.Context, c Config, client *http.Client, address string, first CDCSpan, end int64, stats *DownloadStats) ([]byte, int64, error) {
	var data []byte
	var start int64
	requested := fmt.Sprintf("%d-%d", first.Offset, end-1)
	err := withHTTPRange(ctx, c, client, address, "bytes="+requested, func(_ context.Context, r *http.Response) error {
		start = 0
		size := first.PackSize
		if r.StatusCode == http.StatusPartialContent {
			want := fmt.Sprintf("bytes %s/%d", requested, first.PackSize)
			if len(r.Header.Values("Content-Range")) != 1 || r.Header.Get("Content-Range") != want {
				return failure("artifact_size", nil)
			}
			start, size = first.Offset, end-first.Offset
		} else if len(r.Header.Values("Content-Range")) != 0 {
			return failure("artifact_size", nil)
		}
		if r.ContentLength >= 0 && r.ContentLength != size {
			return failure("artifact_size", nil)
		}
		var err error
		data, err = io.ReadAll(io.LimitReader(r.Body, size+1))
		stats.NetworkBytes += int64(len(data))
		if err != nil {
			return failure("network_unavailable", err)
		}
		if int64(len(data)) != size {
			return failure("artifact_size", nil)
		}
		if r.StatusCode == http.StatusOK && CDCDigest(data) != first.Pack {
			return failure("artifact_hash", nil)
		}
		return nil
	})
	return data, start, err
}

func (s *cdcStore) inflate(r cdcRequest, compressed []byte) error {
	stream := bytes.NewReader(compressed)
	z, err := zlib.NewReader(stream)
	if err != nil {
		return failure("delta_archive_invalid", err)
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, r.Size+1))
	if err != nil || stream.Len() != 0 || int64(len(raw)) != r.Size || CDCDigest(raw) != r.id {
		return failure("artifact_hash", err)
	}
	return s.put(r.id, raw)
}
