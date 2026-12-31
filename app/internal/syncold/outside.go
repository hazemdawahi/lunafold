package sync

// What of the linked folder is not for this disk. A folder that its owner keeps on one computer is private: its records
// stay as they are, and nothing of it goes up or comes down (contracts/keep-here.md). A project that was not used on this
// server is elsewhere: it has no record and no file here (contracts/server-projects.md).

type place uint8

const (
	placeHere place = iota
	placePrivate
	placeElsewhere
)

// outside holds one question for each of the two reasons; a nil one is never the reason.
type outside struct {
	private   func(p string) bool
	elsewhere func(p string, dir bool) bool
}

func (o *outside) at(p string, dir bool) place {
	switch {
	case o.private != nil && o.private(p):
		return placePrivate
	case o.elsewhere != nil && o.elsewhere(p, dir):
		return placeElsewhere
	}
	return placeHere
}

// skip takes a change from the router that is not for this disk: nothing is written, moved or deleted for it.
func (e *engine) skip(it applyItem) bool {
	switch e.outside.at(it.path, it.isDir()) {
	case placePrivate:
		return true
	case placeElsewhere:
		return e.recs[it.path] == nil // a delete does not say what it deletes: the record of a folder above a project does
	}
	return false
}
