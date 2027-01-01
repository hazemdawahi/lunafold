package values

import (
	"context"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// have tells the router of the files here that it has from another computer and not from this one, so that the count is true
// (values.md §10.5): what is in each, and which stay out here as they do there.
func (l *look) have(ctx context.Context, found []project) error {
	if !l.counted() {
		return nil
	}
	var files []contract.ValuesHere
	for _, v := range l.view.Files {
		if v.By == l.c.DeviceID || onOf(v, l.c.DeviceID) != nil {
			continue
		}
		for _, p := range found {
			if p.Project != v.ValuesProject || outside([]contract.LocalSpace{p.space}, v.ValuesFileRef) {
				continue
			}
			if i := slices.IndexFunc(p.found, func(f envfile.Found) bool { return f.Name == v.Name }); i >= 0 && len(v.Names) > 0 {
				edited := l.newest(v.ValuesFileRef)
				files = append(files, contract.ValuesHere{ValuesFileRef: v.ValuesFileRef, Names: envfile.Listed(p.found[i].Names), Edited: &edited})
			} else if v.Left != "" && slices.ContainsFunc(p.Left, func(f envfile.Left) bool { return f.Name == v.Name && stands(f.Why) }) {
				files = append(files, contract.ValuesHere{ValuesFileRef: v.ValuesFileRef})
			}
		}
	}
	spaces := make([]contract.LocalSpace, len(found))
	for i, p := range found {
		spaces[i] = p.space
	}
	return l.tellHave(ctx, spaces, files, nil)
}

// tellHave says what is on this disk, and for which places this computer is done with what was there before. Nothing of a folder that is
// private by now.
func (l *look) tellHave(ctx context.Context, spaces []contract.LocalSpace, files []contract.ValuesHere, ended []contract.ValuesFileRef) (failed error) {
	for {
		files = slices.DeleteFunc(files, func(f contract.ValuesHere) bool { return outside(spaces, f.ValuesFileRef) })
		if len(files) == 0 {
			break
		}
		n := 0 // as many as one request may name, and it stays far below the size of one with their names
		for size := 0; n < min(len(files), contract.ValueHaveFilesMax) && size < contract.JsonBodyMaxBytes/2; n++ {
			data, _ := contract.Marshal(files[n])
			size += len(data)
		}
		if err := l.c.API.HaveValues(ctx, contract.ValuesHaveRequest{Files: files[:n]}); err != nil {
			failed = errors.Join(failed, err)
		} else {
			for _, f := range files[:n] {
				if f.Names != nil {
					l.seen.file(f.ValuesFileRef).Told = told(f.Names)
				}
			}
		}
		files = files[n:]
	}
	ended = slices.DeleteFunc(slices.Clone(ended), func(f contract.ValuesFileRef) bool { return outside(spaces, f) })
	for part := range slices.Chunk(ended, contract.ValueHaveFilesMax) {
		failed = errors.Join(failed, l.c.API.HaveValues(ctx, contract.ValuesHaveRequest{Files: []contract.ValuesHere{}, Ended: part}))
	}
	return failed
}
