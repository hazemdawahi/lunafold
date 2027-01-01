package sync

import (
	"bytes"
	"context"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ReviewChange is what a change that waits for review does to its file. Old is the text here and New the one that waits, "" where
// there is none; that of a link or a folder says what it is.
type ReviewChange struct {
	ReviewItem
	Old, New []byte
	// Whole: Old and New are all of it. More than maxRuleBytes is not read.
	Whole bool
}

// ReviewChange reads the change of ns that waits at path, New from the hub and checked against the content that the change names.
func (s *Syncer) ReviewChange(ctx context.Context, ns, path string) (c ReviewChange, err error) {
	e := s.engine(ns)
	if e == nil {
		return c, unknownNamespace(ns)
	}
	var en *contract.Entry
	err = e.callFirst(ctx, func(context.Context) error {
		if slices.Contains(e.recovered(), path) {
			return contract.NewError(contract.CodeInvalidState, "it is from before you used your recovery code, and nobody signed it")
		}
		r, err := e.reviewItem(path)
		if err != nil {
			return err
		}
		en = r.Entry
		c.ReviewItem = ReviewItem{Namespace: ns, Path: path, Kind: r.Kind, Writer: r.Writer, Seq: r.Seq, Entry: en, Stamp: r.K.Stamp}
		c.Old, c.Whole, err = e.reviewedHere(r)
		return err
	})
	switch {
	case err != nil || en == nil:
		return c, err
	case en.Kind == contract.EntryDir:
		c.New = folderText
	case !wholeEntry(*en):
		return c, contract.NewError(contract.CodeDigestMismatch, "what came from your hub is not what the change names")
	case en.Kind == contract.EntrySymlink:
		c.New = shownLink(en.Target)
	case en.Size > maxRuleBytes:
		c.Whole = false
	default:
		var buf bytes.Buffer
		err = copyChunks(ctx, s.deps.Storage, &buf, en.Chunks, func(n int64) { e.downloaded.Add(n) })
		c.New = buf.Bytes()
	}
	return c, err
}

var folderText = []byte("a folder")

func shownLink(target string) []byte { return []byte("a link to " + target) }

// reviewedHere is the text of this computer that r would change; whole false: it is too long to read.
func (e *engine) reviewedHere(r reviewItem) (text []byte, whole bool, err error) {
	if r.Kind == reviewRules { // the change is on the disk already, and the own rules lie beside it
		own, _ := e.ownCopy(r.Path)
		return []byte(own.Data), true, nil
	}
	st, err := e.lstatPath(r.Path)
	switch {
	case err != nil || st.Kind == kindNone:
		return nil, true, err
	case st.Kind == kindSymlink:
		target, err := e.fs.readlink(e.localPath(r.Path))
		return shownLink(target), true, err
	case st.Kind != kindFile:
		return folderText, true, nil
	case st.Size > maxRuleBytes:
		return nil, false, nil
	}
	text, err = e.fs.readFile(e.localPath(r.Path), maxRuleBytes)
	return text, true, err
}
