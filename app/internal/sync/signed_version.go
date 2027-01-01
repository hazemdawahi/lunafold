package sync

import (
	"io"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// SignedVersion says which machine of the list made a version that the hub keeps, and when by that machine's own clock (state.md
// §18.9): the checks of §18.4 without its stamps, since an older version is what the person asks for. en is the whole entry with
// its pieces (Storage.EntryAt); nil: the version is a delete, and gone its signature. After an error it never goes into the folder.
func SignedVersion(book contract.ChangeBook, ns, path string, en *contract.Entry, gone *contract.ChangeSigned) (by contract.Machine, at int64, err error) {
	in := incoming{Path: path, Entry: en, Signed: gone}
	if en != nil {
		in.Signed = en.Signed
	}
	c := (signedRules{ns: ns, book: syncBook{book}, why: signedWhy}).check(in)
	if c.Why != "" {
		return contract.Machine{}, 0, contract.NewError(contract.CodeForbidden, "no machine of the list signed this version ("+string(c.Why)+")")
	}
	return c.By, c.K.Stamp, nil
}

// KeepVersion puts a version into kept/files/, where nobody takes it for a file of the folder: one that does not check out, or
// what is here before an older version takes its place. write gives its bytes. It returns the file's own place.
func KeepVersion(stateDir string, clock contract.Clock, path string, exec bool, mtimeMs int64, write func(w io.Writer) error) (string, error) {
	return newKeptFiles(stateDir, false, clock).add(path, exec, mtimeMs, write)
}
