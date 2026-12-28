package contract

import (
	"context"
	"fmt"
	"io"
	"iter"
	"strings"
)

// Seams of the data layer (data.md): what is data and its versions (app/internal/data), its bytes on a disk
// (app/internal/data/disk), who uses a file (app/internal/data/inuse) and the data pipe (app/internal/runtime/datapipe).
// The rules at the top of seams.go hold here too.

// DataStat is what the data layer compares of a file (state.md §8.1). The zero value: no such file.
type DataStat struct {
	Size    int64
	MtimeNs int64
	Ino     uint64
	// BirthNs is when the file was made, 0 where the disk does not say. A disk can give the number of a file that is gone to
	// the next one, and files of an archive have its times.
	BirthNs int64
	// Mounted: on another disk than the space's folder, one that is mounted inside it.
	Mounted bool
	Exec    bool
	// Locked: nobody may write, replace or remove it (Finder's "Locked", chattr +i).
	Locked bool
}

// SameFile reports whether nothing wrote the file since: size, time, inode and birth are the same.
func (s DataStat) SameFile(o DataStat) bool {
	return s.Size == o.Size && s.MtimeNs == o.MtimeNs && s.Ino == o.Ino && s.BirthNs == o.BirthNs
}

// DataOpen is a file or a folder that a process holds.
type DataOpen struct {
	Path    string // absolute, as the kernel names it
	Writing bool   // a file open for writing
	Folder  bool   // a process's working folder
}

// DataUse lists what processes hold at or below the absolute folder root, symlinks resolved. Lunafold's own are left out, and
// programs that let nobody look (data.md §5.7). An error means nobody knows: whoever puts something in the place of a file takes it as in use.
type DataUse func(ctx context.Context, root string) ([]DataOpen, error)

// SyncData is what the Syncer asks the data layer, so that every file is with exactly one of the two (data-moves.md §4.5). A
// scan calls it for each big file: only Release may take its time.
type SyncData interface {
	// On reports whether the router of this device keeps big files. known is false until the first welcome since the start, and while
	// the records of the data layer are not open: then a file that is data by the rules waits, and nobody syncs it. So does one that the
	// data layer may have for all that the file sync knows (data-moves.md §4.5).
	On() (on, known bool)
	// Has returns the data set that the file at a space path belongs to, as the router answered it: the file itself, or a
	// pack with this file in it. ok is false for a file that the router has not heard of.
	Has(spaceID, path string) (set DataSet, ok bool)
	// Release ends the data layer's part of the file at a space path, since the index has a newer, ordinary version of it, or
	// since a commit with fromData went through. ended is the version of that end, or the last one before it; 0: the router had none.
	// The file stays where it is, and its bytes are kept in the trash when they
	// can be. was is the file as the data layer left it: a file on the disk with another stat was edited here since, and
	// becomes a conflict copy as any other. locked while a step or a transfer has the path: ask again later. conflict when Has names a
	// newer version than ended: a program wrote the file here since, the router took it, and it stays with the data layer.
	Release(ctx context.Context, spaceID, path string, ended int64) (was DataStat, err error)
	// Scanned says that a scan went through all of the space, Changed that these files and folders of it changed (space paths; none:
	// it can be anything).
	Scanned(spaceID string)
	Changed(spaceID string, paths []string)
}

// SyncDataRuns is what a SyncData can answer besides (state.md §8.1): whether a command of the owner's other computers runs in the
// project of a file on a Windows PC. A file of it over singleChunkMaxBytes then counts as one that a program holds.
type SyncDataRuns interface {
	Runs(spaceID, path string) bool
}

// SyncerData is what the data layer asks the Syncer. The one that got SyncDeps.Data implements it.
type SyncerData interface {
	// Entry names the version of the index entry that this device has of the file at a space path, for DataChange.Entry: nil
	// when it never had one. now is the file as the data layer read it, for Same. The entry of a folder or a link is named when
	// none is on the disk here: a rule left it in the index, and no device deletes it there.
	Entry(spaceID, path string, now DataStat) *DataEntryRef
	// Known reports an index entry that says data: whatever its size is now, the file belongs to the data layer.
	Known(spaceID, path string) bool
	// Leaves reports a file that is data only since the router has no room for it (DataFacts.NoRoom): the last scan of the file
	// sync decided so for a file of this size. The data layer never decides that by itself.
	Leaves(spaceID, path string, size int64) bool
	// Elsewhere reports a path that is no part of this server's projects (server-projects.md §4): what is there stays, and the
	// data layer says nothing of it. dir: it is a folder. Always false where the device has the whole linked folder.
	Elsewhere(spaceID, path string, dir bool) bool
	// Waits reports a path in a folder that a program took out of a project here, to a place that stays out (server-projects.md §4):
	// nobody may say that a file there changed or went. Always false where the device has the whole linked folder.
	Waits(spaceID, path string) bool
	// TakeBack hands over files that are no data any more (Look.Ordinary): the Syncer commits each with fromData, and calls
	// SyncData.Release once that went through. Until then the data layer keeps them and says no delete of them. Never blocks.
	TakeBack(spaceID string, paths []string)
}

// ComingFile is a big file, or a folder that appears whole, on its way to this device.
type ComingFile struct {
	Path string // space path
	Size int64
	Left int64 // bytes still to come
}

// ComingFilesText is the sentence, after a space, that tells an agent which big files are not here yet (handoff.md §11 rule 8):
// "" for none. It names the first pendingPathsMax of them.
func ComingFilesText(files []ComingFile) string {
	if len(files) == 0 {
		return ""
	}
	var names []string
	for _, f := range files[:min(len(files), PendingPathsMax)] {
		names = append(names, fmt.Sprintf("%s (%s)", f.Path, dataSizeText(f.Size)))
	}
	text := " Big files are still on their way to this machine, and each one appears only once it is whole: " + strings.Join(names, ", ")
	if more := len(files) - len(names); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text + ". Wait for those you need, and do not make them again."
}

func dataSizeText(bytes int64) string {
	if bytes >= 1e9 {
		return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
	}
	return fmt.Sprintf("%d MB", max(1, bytes/1e6))
}

// DataSource reads one version for whoever sends it. One goroutine uses it.
type DataSource interface {
	// Manifest writes the manifest's text.
	Manifest(w io.Writer) error
	// Pieces calls fn with count pieces from number from on, in the manifest's order; fn must not keep the slice. Each is
	// hashed again as it is read: conflict when it is no longer what the manifest says.
	Pieces(ctx context.Context, from, count int64, fn func(piece []byte) error) error
	Close() error
}

// DataSink takes one version, from any path, and keeps what it has across cuts and restarts (data.md §5.3). One goroutine
// uses it.
type DataSink interface {
	// NeedsManifest is false once the text is on this device; then TakeManifest is not called.
	NeedsManifest() bool
	// TakeManifest reads the text, finds what this device has already and takes the room for the rest: invalid_request, a
	// path error of DataSet.CheckPath, forbidden for a path that this device's own rules keep to itself, or
	// insufficient_storage.
	TakeManifest(ctx context.Context, r io.Reader) error
	// Next returns the next batch of missing pieces that were not returned before, one after another from number from on:
	// at most dataBatchBytes together (one piece at least) and dataBatchPieces; none when nothing is left.
	Next(ctx context.Context) (from int64, pieces []Chunk, err error)
	// Take checks and writes the oldest piece Next returned and nobody brought yet: digest_mismatch, and it stays the oldest
	// one; insufficient_storage when other programs took the room.
	Take(ctx context.Context, piece []byte) error
	// Finish forces everything to disk once the last piece is taken: the version is whole here. Others may give up their
	// copies on this word.
	Finish(ctx context.Context) error
	// Close saves what was taken. The room stays promised until the version is placed or given up, or brought nothing for
	// dataShortLivedMs.
	Close() error
}

// DataStore opens this device's end of a transfer. The data pipe uses it.
type DataStore interface {
	// Source: not_found when this device does not hold t.Set's version, forbidden when its own rules keep a path of it here.
	Source(ctx context.Context, t DataTransfer) (DataSource, error)
	// Sink: conflict when this device has a newer version, forbidden as for Source. A sink of the same version that is still
	// open ends, and the new one goes on where it was: a laptop comes back long before a machine knows that a line is dead.
	Sink(ctx context.Context, t DataTransfer) (DataSink, error)
}

// DataKeeper is what finding data sets needs of the disk side.
type DataKeeper interface {
	// Keep reads and hashes the file at a space path, keeps its bytes where the file system can and has the room (data.md
	// §5.2), and returns its manifest entry (Path empty) with the stat it had: conflict when it changed meanwhile.
	Keep(ctx context.Context, spaceID, path string) (DataFile, DataStat, error)
	// SaveManifest writes the text of files, in the order of their paths; ReadManifest reads the one of set back.
	SaveManifest(files iter.Seq2[DataFile, error]) (DataManifest, error)
	ReadManifest(set DataSet, fn func(DataFile) error) error
	// Past puts a version into the trash that a program on this device changed or deleted, or that a new tree lacks. The same
	// version can come twice. not_found: its manifest is not here, so nobody can keep it.
	Past(ctx context.Context, old DataSet, deleted bool) error
}

// DataStepOp is what Lunafold is about to do to a copy.
type DataStepOp string

const (
	DataStepPlace DataStepOp = "place" // a version
	DataStepTrash DataStepOp = "trash" // a version deleted elsewhere
	DataStepDrop  DataStepOp = "drop"
	DataStepMove  DataStepOp = "move"
)

// DataStep is one of Lunafold's own changes of the disk. The records hold it before the disk changes and until it shows the
// result (data.md §4.3, §5.4).
type DataStep struct {
	Op   DataStepOp `json:"op"`
	Set  DataSet    `json:"set"`            // the version to place, or the one that goes
	From string     `json:"from,omitempty"` // move
}

// DataRecords is what this device knows of its copies. The disk side uses it. It says which version was put here, and not that
// its bytes are still there.
type DataRecords interface {
	// InTree reports whether the records of a space are about the folder with this identity (state.md §9). While they have no
	// version in it, they take the folder for theirs.
	InTree(spaceID, identity string) (bool, error)
	// Here returns the version this device holds at a path, as the record keeper knows it. Held yields all of them, and those
	// that settled here and are not answered yet (Version 0): their bytes are needed too. A set with DeletedAt needs only its
	// manifest.
	Here(spaceID, path string) (DataSet, bool)
	Held() iter.Seq[DataSet]
	// Stat is the file at a space path as the version Here left it, and the path of the data set it belongs to; ok is false
	// for a file that no such version has. A change that settled since and is not answered does not show.
	Stat(spaceID, file string) (st DataStat, set string, ok bool)
	// Made reports whether a program of this device wrote that file, so that no other device has to have it.
	Made(spaceID, file string) bool
	// Begin saves steps that belong together, all of them or none. Until End, a look at the space takes nothing at a step's
	// paths for a change of a program.
	Begin(steps ...DataStep) error
	// End saves what the disk shows, in one transaction, and closes the step. here is the version held now, nil for none.
	// files are the files the step touched, by space path, a zero DataStat for one that is gone; copies are the conflict
	// copies it made, by space path.
	End(s DataStep, here *DataSet, files iter.Seq2[string, DataStat], copies map[string]ConflictOf) error
	// Steps are the steps a crash left open.
	Steps() ([]DataStep, error)
}
