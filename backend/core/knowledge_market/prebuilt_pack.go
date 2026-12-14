package knowledge_market

import (
	"context"
	"fmt"
	"net/url"
)

const (
	prebuiltPackedTotalLimit   = 2 << 30
	prebuiltPackedDecodedLimit = 8 << 30
	prebuiltPackedChunkLimit   = 18_000_000
)

type prebuiltPackLocation struct {
	hash         string
	offset, size int64
}

// Install and update visit documents in manifest order. Keep just the current part.
type prebuiltPackCache struct {
	hash string
	data []byte
}

func (r *prebuiltRelease) decodedLimit() int64 {
	if r.Schema == 2 {
		return prebuiltPackedDecodedLimit
	}
	return prebuiltTotalLimit
}

func (c *prebuiltPackCache) readObject(ctx context.Context, base *url.URL, d prebuiltDocument) ([]byte, error) {
	p := d.pack
	if p.hash == "" {
		return getPrebuilt(ctx, base.ResolveReference(&url.URL{Path: d.ObjectPath}), d.Size, d.ObjectSHA256)
	}
	if c.hash != p.hash {
		data, err := getPrebuilt(ctx, base.ResolveReference(&url.URL{Path: "part-" + p.hash + ".jsonl.gz"}), p.size, p.hash)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != p.size || !matchesPrebuiltHash(data, p.hash) {
			return nil, fmt.Errorf("invalid prebuilt part size or checksum")
		}
		c.hash, c.data = p.hash, data
	}
	if int64(len(c.data)) != p.size || p.offset < 0 || d.Size > p.size-p.offset {
		return nil, fmt.Errorf("invalid prebuilt object range")
	}
	return c.data[p.offset : p.offset+d.Size], nil
}
