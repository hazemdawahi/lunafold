package events

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const minPreview = 1024

// offload moves images to blobs and cuts data over eventPayloadMaxBytes (stream.md §8.7).
func (s *Sink) offload(ctx context.Context, data json.RawMessage) (json.RawMessage, bool, error) {
	if !bytes.Contains(data, []byte(`"image"`)) && len(data) <= contract.EventPayloadMaxBytes {
		return nil, false, nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, false, contract.NewError(contract.CodeInvalidRequest, "event data is not JSON")
	}
	changed := false
	if s.cfg.Storage != nil {
		var err error
		v, changed, err = s.offloadImages(ctx, v)
		if err != nil {
			return nil, false, err
		}
	}
	cur := data
	if changed {
		out, err := contract.Marshal(v)
		if err != nil {
			return nil, false, err
		}
		cur = out
	}
	if len(cur) <= contract.EventPayloadMaxBytes {
		return cur, changed, nil
	}
	if s.cfg.Storage == nil {
		return nil, false, contract.Errorf(contract.CodeTooLarge, "event data of %d bytes and no blob storage", len(cur))
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, false, contract.NewError(contract.CodeTooLarge, "event data is not an object")
	}
	ref, err := s.putBlob(ctx, cur, "application/json")
	if err != nil {
		return nil, false, err
	}
	for preview := contract.EventTextPreviewBytes; preview >= minPreview; preview /= 2 {
		cut, _ := cutStrings(deepCopy(obj), preview)
		m := cut.(map[string]any)
		m["truncated"] = contract.Truncation{OriginalBytes: int64(len(cur)), Ref: ref}
		out, err := contract.Marshal(m)
		if err != nil {
			return nil, false, err
		}
		if len(out) <= contract.EventPayloadMaxBytes {
			return out, true, nil
		}
	}
	return nil, false, contract.Errorf(contract.CodeTooLarge, "event data stays over %d bytes after cutting", contract.EventPayloadMaxBytes)
}

// putBlob stores b for an event that names it, as an upload that cannot wait (state.md §2.5). An event waits for no room
// on the router: without its picture or its full text, a question of the agent still reaches the phone.
func (s *Sink) putBlob(ctx context.Context, b []byte, contentType string) (contract.BlobRef, error) {
	sum := contract.SHA256Hex(b)
	err := s.cfg.Storage.PutBlobs(contract.WithUpload(ctx, true), []contract.BlobSource{{SHA256: sum, Size: int64(len(b)), Open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}}})
	if err != nil && !contract.IsNoRoom(err) {
		return contract.BlobRef{}, err
	}
	return contract.BlobRef{SHA256: sum, Size: int64(len(b)), ContentType: contentType}, nil
}

// offloadImages replaces base64 image blocks by lunafold-blob: URIs.
func (s *Sink) offloadImages(ctx context.Context, v any) (any, bool, error) {
	switch x := v.(type) {
	case []any:
		changed := false
		for i, e := range x {
			ne, ok, err := s.offloadImages(ctx, e)
			if err != nil {
				return nil, false, err
			}
			if ok {
				x[i], changed = ne, true
			}
		}
		return x, changed, nil
	case map[string]any:
		if t, _ := x["type"].(string); t == "image" {
			if d, _ := x["data"].(string); d != "" {
				raw, err := base64.StdEncoding.DecodeString(d)
				if err != nil {
					return x, false, nil
				}
				mime, _ := x["mimeType"].(string)
				ref, err := s.putBlob(ctx, raw, mime)
				if err != nil {
					return nil, false, err
				}
				x["data"] = ""
				x["uri"] = contract.BlobURIScheme + ref.SHA256
				return x, true, nil
			}
		}
		changed := false
		for k, e := range x {
			ne, ok, err := s.offloadImages(ctx, e)
			if err != nil {
				return nil, false, err
			}
			if ok {
				x[k], changed = ne, true
			}
		}
		return x, changed, nil
	}
	return v, false, nil
}

// cutStrings cuts every string longer than n bytes on a UTF-8 boundary.
func cutStrings(v any, n int) (any, bool) {
	switch x := v.(type) {
	case string:
		if len(x) <= n {
			return x, false
		}
		cut := n
		for cut > 0 && !utf8.RuneStart(x[cut]) {
			cut--
		}
		return x[:cut], true
	case []any:
		changed := false
		for i, e := range x {
			if ne, ok := cutStrings(e, n); ok {
				x[i], changed = ne, true
			}
		}
		return x, changed
	case map[string]any:
		changed := false
		for k, e := range x {
			if ne, ok := cutStrings(e, n); ok {
				x[k], changed = ne, true
			}
		}
		return x, changed
	}
	return v, false
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = deepCopy(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = deepCopy(e)
		}
		return out
	}
	return v
}
