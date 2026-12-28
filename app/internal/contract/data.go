package contract

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"iter"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Big files (data.md, contracts/schema/data.json): which files are data, the manifest, the records and what both ends of
// a transfer say. The capability data switches them on (data-moves.md §2).

// ---------------------------------------------------------------------------------------------
// Which files are data (data.md §2)
// ---------------------------------------------------------------------------------------------

// DataNames are the names of data.md §2.2, compared folded.
type DataNames struct {
	InputFolders      []string `json:"inputFolders"`
	ResultFolders     []string `json:"resultFolders"`
	OtherFolders      []string `json:"otherFolders"`
	WeightsExtensions []string `json:"weightsExtensions"`
}

// DataNameLists equal contracts/examples/data/DataNames.json.
var DataNameLists = DataNames{
	InputFolders:  []string{"data", "dataset", "datasets"},
	ResultFolders: []string{"checkpoints", "ckpt", "ckpts", "runs", "outputs", "output", "results", "wandb", "mlruns", "lightning_logs"},
	OtherFolders:  []string{"weights", "models"},
	WeightsExtensions: []string{".pt", ".pth", ".ckpt", ".safetensors", ".bin", ".gguf", ".onnx", ".h5", ".hdf5", ".keras", ".tflite",
		".pkl", ".joblib", ".npy", ".npz"},
}

// IsDataFolder reports whether a folder of this name is a data folder.
func IsDataFolder(name string) bool {
	name, l := strings.ToLower(name), DataNameLists
	return slices.Contains(l.InputFolders, name) || slices.Contains(l.ResultFolders, name) || slices.Contains(l.OtherFolders, name)
}

// IsInputFolder reports whether the folder at a path has a name for a dataset, which is of use only as a whole.
func IsInputFolder(p string) bool {
	return slices.Contains(DataNameLists.InputFolders, strings.ToLower(path.Base(p)))
}

// IsWeightsFile reports a file over singleChunkMaxBytes whose extension says weights, checkpoint or array.
func IsWeightsFile(name string, size int64) bool {
	return size > SingleChunkMaxBytes && slices.Contains(DataNameLists.WeightsExtensions, strings.ToLower(path.Ext(name)))
}

// IsSmallDataFile reports a file of a data folder that a pack may hold (data.md §2.3).
func IsSmallDataFile(name string, size int64) bool {
	return size < DataMinBytes && !IsWeightsFile(name, size)
}

// DataGit is how git knows a file.
type DataGit int

const (
	DataGitUntracked DataGit = iota // also: in no repository
	DataGitTracked
	DataGitLFS    // tracked, and .gitattributes gives it filter=lfs
	DataGitUnsure // its repository's index cannot be read for certain
)

// DataFacts are what a walk found out about a regular file.
type DataFacts struct {
	Path string // space path
	Size int64
	// Excluded: a built-in default, a .lunafoldignore or the list of git's own files leaves it out.
	Excluded bool
	// Ignored: git ignores it, or the data folder it is in.
	Ignored bool
	// InDataFolder: a folder above it is a data folder.
	InDataFolder bool
	Git          DataGit
	// Known: the file is data already.
	Known bool
	// NoRoom: the router has no room for the file (bigFilesPercent), so it cannot carry it (SyncerData.Leaves).
	NoRoom bool
}

// DataClass is what a file is.
type DataClass string

const (
	DataOrdinary DataClass = "ordinary" // state.md decides
	DataStays    DataClass = "stays"    // on its device
	DataYes      DataClass = "data"
	DataNeeded   DataClass = "needed" // data that a session waits for
)

// DataRule is the table of data.md §2.1: the first row that fits, and what it says. The never-synced list and the
// protected paths are compared with the widest fold here, so no spelling makes a secret or a hook data.
func DataRule(f DataFacts) (row int, class DataClass) {
	key := WideKey(f.Path)
	switch over := f.Size > MaxFileBytes; {
	case f.Excluded || IsNeverSyncedFold(f.Path, FoldWide):
		return 1, DataOrdinary
	case inLFSStore(key, f.Path):
		return 2, DataYes
	case over && inGitStore(key, f.Path):
		return 3, DataNeeded
	case steers(key) || IsProtectedFold(f.Path, FoldWide):
		return 3, DataOrdinary
	case f.Git == DataGitLFS && (over || f.Known || f.NoRoom):
		return 4, DataYes
	case over && f.Git == DataGitTracked:
		return 5, DataNeeded
	case f.Ignored && f.Git != DataGitUnsure: // the file sync leaves it, also when git tracks it
	case f.Git == DataGitLFS:
		return 4, DataOrdinary
	case f.Git != DataGitUntracked:
		return 6, DataOrdinary
	}
	switch weights := IsWeightsFile(f.Path, f.Size); {
	case f.Ignored && (f.InDataFolder || weights) && !IsPrivateData(f.Path):
		return 7, DataYes
	case f.Ignored:
		return 8, DataStays
	case f.Known || f.Size > MaxFileBytes || f.NoRoom && (f.Size >= DataMinBytes || weights):
		return 9, DataYes
	}
	return 10, DataOrdinary
}

// below reports whether a folded path is inside the folders dir, at any depth.
func below(key, dir string) bool { return strings.Contains("/"+key, "/"+dir+"/") }

// The names that git gives a pack below .git/objects/, and Git LFS a file below .git/lfs/objects/. A data set takes nothing
// else there: another name could lead git out of the repository (info/alternates), or be a repository of its own.
var (
	gitPackName = regexp.MustCompile(`^pack/pack-([0-9a-f]{40}|[0-9a-f]{64})\.[a-z]+$`)
	lfsFileName = regexp.MustCompile(`^[0-9a-f]{2}/[0-9a-f]{2}/[0-9a-f]{64}$`)
)

func inGitStore(key, p string) bool { return stored(key, p, ".git/objects", gitPackName) }
func inLFSStore(key, p string) bool { return stored(key, p, ".git/lfs/objects", lfsFileName) }

// stored reports whether path p, folded key, has a name of this form in the store dir of the first .git folder on it.
func stored(key, p, dir string, form *regexp.Regexp) bool {
	if !below(key, dir) {
		return false
	}
	segs, n := strings.Split(p, "/"), strings.Count(dir, "/")+1
	for i, seg := range segs {
		if WideKey(seg) == ".git" {
			return i+n < len(segs) && WideKey(strings.Join(segs[i:i+n], "/")) == dir && form.MatchString(strings.Join(segs[i+n:], "/"))
		}
	}
	return false
}

// IsDataObject reports a path in one of git's stores, where a name stands for its content: a file that is there is never
// replaced or renamed (state.md §12).
func IsDataObject(p string) bool {
	key := WideKey(p)
	return inGitStore(key, p) || inLFSStore(key, p)
}

// steers reports a folded path that can steer git, the sync or an agent.
func steers(key string) bool {
	switch path.Base(key) {
	case ".git", ".gitignore", ".gitattributes", ".lunafoldignore":
		return true
	}
	return below(key, ".git") || below(key, ".lunafold") || agentFiles().match(key)
}

// agentFiles are the files of an agent in a project, as the profiles name them (D-466), folded: of every agent, also of one that
// is not shown yet.
var agentFiles = sync.OnceValue(func() rules {
	var names []string
	for _, p := range shippedProfiles() {
		names = append(append(names, p.ProjectFiles.ForceInclude...), p.ProjectFiles.Protect...)
	}
	slices.Sort(names)
	return compileRules(slices.Compact(names), nil, true)
})

// ---------------------------------------------------------------------------------------------
// Records and transfers (data.md §4, §6.5)
// ---------------------------------------------------------------------------------------------

// DataKind (data.json DataKind).
type DataKind string

const (
	DataFileSet DataKind = "file" // one big file
	DataPack    DataKind = "pack" // the small files of a data folder
)

// DataSet is the record of a data set (data.md §4.1).
type DataSet struct {
	SpaceID    string   `json:"spaceId"`
	Path       string   `json:"path"`
	Kind       DataKind `json:"kind"`
	Version    int64    `json:"version"`
	ManifestID string   `json:"manifestId"`
	Size       int64    `json:"size"`
	Files      int64    `json:"files"`
	Origin     string   `json:"origin"`
	Home       string   `json:"home"`
	ChangedAt  int64    `json:"changedAt"`
	// GoneIn is the last version that a laptop or the origin made. Only such a one takes files out of a pack.
	GoneIn int64 `json:"goneIn"`
	// DeletedAt: deleted everywhere.
	DeletedAt *int64 `json:"deletedAt,omitzero"`
	// Entry, with DeletedAt: not deleted, but an ordinary file again since this version of its index entry (data-moves.md §4.5).
	Entry *int64 `json:"entry,omitempty"`
	// ConflictOf: a conflict copy, which stays on its device until somebody asks for it.
	ConflictOf *ConflictOf `json:"conflictOf,omitzero"`
}

// FilePath is the space path of a file of the set's manifest.
func (s DataSet) FilePath(rel string) string {
	if s.Kind == DataFileSet {
		return s.Path
	}
	return s.Path + "/" + rel
}

// Check refuses a record that no device may act on: invalid_request, or CheckPath's error for its own path. A device names
// files after its ids and believes its sums, so it checks a record before it does anything with it.
func (s DataSet) Check() error {
	if !isSHA256(s.ManifestID) || s.Kind != DataFileSet && s.Kind != DataPack || s.Version < 1 || s.Size < 0 || s.Files < 1 ||
		s.Kind == DataFileSet && s.Files != 1 {
		return NewError(CodeInvalidRequest, "this is not the record of a data set")
	}
	rel := "x"
	if strings.HasSuffix("/"+WideKey(s.Path), "/.git/lfs/objects") {
		rel = "00/00/" + strings.Repeat("0", 64) // that folder takes no other names
	}
	return s.CheckPath(rel)
}

// CheckPath refuses a file of the set's manifest that no data set may write (data.md §3): invalid_path, never_synced_path
// or protected_path. A name need not be NFC, since a data set keeps the names of its files.
func (s DataSet) CheckPath(rel string) error {
	p := s.FilePath(rel)
	bad := func(code ErrorCode) error {
		return NewError(code, "a data set cannot hold this path").WithDetails(map[string]any{"path": p})
	}
	if p == "" || len(p) > PathMaxBytes || !utf8.ValidString(p) || strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }) {
		return bad(CodeInvalidPath)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || len(seg) > SegmentMaxBytes {
			return bad(CodeInvalidPath)
		}
	}
	store, key := WideKey(s.Path)+"/", WideKey(p)
	switch {
	case IsNeverSyncedFold(p, FoldWide):
		return bad(CodeNeverSyncedPath)
	case below(store, ".git/objects") && inGitStore(key, p), below(store, ".git/lfs/objects") && inLFSStore(key, p):
		return nil
	case steers(key), IsProtectedFold(p, FoldWide):
		return bad(CodeProtectedPath)
	}
	return nil
}

// DataOp is what happened to a copy.
type DataOp string

const (
	DataPut    DataOp = "put"
	DataMove   DataOp = "move"
	DataDelete DataOp = "delete"
	DataDrop   DataOp = "drop" // Lunafold's own removal
)

// DataChange is what a device says about its copy (data.md §4.2).
type DataChange struct {
	SpaceID string   `json:"spaceId"`
	Path    string   `json:"path"`
	Kind    DataKind `json:"kind"`
	Op      DataOp   `json:"op"`
	// Base is the version the copy was; 0: none.
	Base int64 `json:"base"`
	// ManifestID, Size and Files are set for put and move.
	ManifestID string `json:"manifestId,omitempty"`
	Size       *int64 `json:"size,omitzero"`
	Files      *int64 `json:"files,omitzero"`
	// From is the path before a move.
	From       string      `json:"from,omitempty"`
	ConflictOf *ConflictOf `json:"conflictOf,omitzero"` // put
	// ChangedAt is the time of the file itself, of a pack the youngest one's: put and move. The newest result comes home first.
	ChangedAt *int64 `json:"changedAt,omitzero"`
	// Entry is the index entry at the path of a put, as this device knows it (data-moves.md §4.5); nil: it knows none.
	Entry *DataEntryRef `json:"entry,omitzero"`
	// AgeMs is how long ago the youngest file of a put last changed on this device's disk (DataSet.AgeMs); nil counts as just now.
	AgeMs *int64 `json:"ageMs,omitempty"`
}

// AgeMs is how long ago a version changed, by the clock of now.
func (s DataSet) AgeMs(now time.Time) int64 { return max(now.UnixMilli()-s.ChangedAt, 0) }

// DataEntryRef names a version of an index entry. Same: the file still has its bytes, as the file sync wrote or sent them.
type DataEntryRef struct {
	Version int64 `json:"version"`
	Same    bool  `json:"same,omitempty"`
}

// DataTransfer is what both ends of a transfer know beforehand. Never log Secret or write it to disk.
type DataTransfer struct {
	TransferID string  `json:"transferId"`
	Set        DataSet `json:"set"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	Secret     string  `json:"secret"`
}

// DataPipeType is the type of a message on the data pipe.
type DataPipeType string

const (
	DataPipeHello DataPipeType = "hello"
	DataPipeProof DataPipeType = "proof"
	DataPipeWant  DataPipeType = "want"
	DataPipeDone  DataPipeType = "done"
	DataPipeFail  DataPipeType = "fail"
)

// DataPipeMessage is a message frame of the data pipe (data.md §6.4), the union of its types.
type DataPipeMessage struct {
	Type       DataPipeType `json:"type"`
	V          *int64       `json:"v,omitzero"`           // hello: 1
	TransferID string       `json:"transferId,omitempty"` // hello
	Challenge  string       `json:"challenge,omitempty"`  // hello; proof of the machine
	Mac        string       `json:"mac,omitempty"`        // proof
	Manifest   bool         `json:"manifest,omitempty"`   // want: the manifest's text
	From       *int64       `json:"from,omitzero"`        // want: the number of the first piece
	Count      *int64       `json:"count,omitzero"`       // want
	Whole      *bool        `json:"whole,omitzero"`       // done
	Code       ErrorCode    `json:"code,omitempty"`       // fail
	Message    *string      `json:"message,omitzero"`     // fail
}

// DataPipeMAC is the proof of data.md §6.5 for one side of the pipe.
func DataPipeMAC(secret string, side DeviceKind, transferID, laptopChallenge, machineChallenge string) (string, error) {
	key, err := hex.DecodeString(secret)
	if err != nil || len(key) != 32 {
		return "", errors.New("contract: a transfer's secret is 32 bytes in hex")
	}
	h := hmac.New(sha256.New, key)
	fmt.Fprintf(h, "lunafold data pipe 1\n%s\n%s\n%s\n%s\n", side, transferID, laptopChallenge, machineChallenge)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// DataVectors are the test vectors of examples/data/DataVectors.json.
type DataVectors struct {
	Manifests []DataManifestVector `json:"manifests"`
	Proofs    []DataProofVector    `json:"proofs"`
}

// DataManifestVector is a manifest's text and what follows from it.
type DataManifestVector struct {
	Name       string   `json:"name"`
	Kind       DataKind `json:"kind"`
	Text       string   `json:"text"`
	ManifestID string   `json:"manifestId"`
	Size       int64    `json:"size"`
	Files      int64    `json:"files"`
	Pieces     int64    `json:"pieces"`
}

// DataProofVector is a DataPipeMAC of each side.
type DataProofVector struct {
	Secret           string `json:"secret"`
	TransferID       string `json:"transferId"`
	LaptopChallenge  string `json:"laptopChallenge"`
	MachineChallenge string `json:"machineChallenge"`
	LaptopMac        string `json:"laptopMac"`
	MachineMac       string `json:"machineMac"`
}

// ---------------------------------------------------------------------------------------------
// The manifest (data.md §3)
// ---------------------------------------------------------------------------------------------

// DataFile is one file of a manifest.
type DataFile struct {
	Path    string // relative to the pack's folder; "." for a data set that is one file
	Size    int64
	Exec    bool
	MtimeMs int64
	Pieces  []Chunk // cut as every file's chunks (state.md §2.3)
}

// ContentID names the file's bytes.
func (f DataFile) ContentID() string { return ContentID(f.Pieces) }

// DataManifest is what a manifest's text adds up to.
type DataManifest struct {
	ID                  string
	Size, Files, Pieces int64
}

// DataPieceSize is the size of piece n of a file of size bytes, 0 past its last one.
func DataPieceSize(size, n int64) int64 {
	full := int64(WorkerChunkBytes)
	if size <= SingleChunkMaxBytes {
		full = size
	}
	return max(0, min(full, size-n*full))
}

// WriteDataManifest writes the text for files, which come in the byte order of their paths, and returns its sums.
func WriteDataManifest(w io.Writer, files iter.Seq2[DataFile, error]) (DataManifest, error) {
	bw := bufio.NewWriter(w)
	sum := newManifestSum()
	bw.WriteString(manifestHead)
	for f, err := range files {
		if err == nil {
			err = sum.add(f)
		}
		if err != nil {
			return DataManifest{}, err
		}
		fmt.Fprintf(bw, "file %d %s %d %s\n%s", f.Size, manifestMode(f.Exec), f.MtimeMs, f.Path, pieceLines(f.Pieces))
	}
	return sum.total(), bw.Flush()
}

// ReadDataManifest reads the text of set's manifest and calls fn with each file. It stops with invalid_request at the
// first line that breaks a rule of data.md §3 or cannot belong to set, and with CheckPath's error at a path that may not be
// written, so what fn has seen may be used only once ReadDataManifest returned nil. An error of r comes back as it is.
func ReadDataManifest(r io.Reader, set DataSet, fn func(DataFile) error) (DataManifest, error) {
	return readDataManifest(r, set, set.CheckPath, fn)
}

// RereadDataManifest is ReadDataManifest for a text that this device wrote or has read before. Its id says that it is the same one,
// so its paths are not checked again: that is most of the work for a pack of a million files.
func RereadDataManifest(r io.Reader, set DataSet, fn func(DataFile) error) (DataManifest, error) {
	return readDataManifest(r, set, func(string) error { return nil }, fn)
}

func readDataManifest(r io.Reader, set DataSet, check func(rel string) error, fn func(DataFile) error) (DataManifest, error) {
	bad := func(why string) (DataManifest, error) {
		return DataManifest{}, NewError(CodeInvalidRequest, "manifest: "+why)
	}
	br := bufio.NewReaderSize(r, 2*PathMaxBytes)
	line := func() (string, error) {
		b, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || errors.Is(err, io.EOF) && len(b) > 0 {
			return "", NewError(CodeInvalidRequest, "manifest: a line without its end")
		}
		return string(b), err
	}
	if head, err := line(); err != nil && !errors.Is(err, io.EOF) {
		return DataManifest{}, err
	} else if head != manifestHead {
		return bad("it does not start with lfm1")
	}
	sum := newManifestSum()
	for {
		l, err := line()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return DataManifest{}, err
		}
		f, ok := parseFileLine(l)
		if !ok || f.Size > set.Size-sum.m.Size || sum.m.Files == set.Files || (set.Kind == DataFileSet) != (f.Path == ".") {
			return bad("a file line that is not in order, or more than the data set holds")
		}
		if err := check(f.Path); err != nil {
			return DataManifest{}, err
		}
		for n := int64(0); DataPieceSize(f.Size, n) > 0; n++ {
			l, err := line()
			if err != nil && !errors.Is(err, io.EOF) {
				return DataManifest{}, err
			}
			hash, size, _ := strings.Cut(strings.TrimSuffix(l, "\n"), " ")
			k, ok := decimal(size)
			if !ok || k != DataPieceSize(f.Size, n) || !isSHA256(hash) {
				return bad("the pieces of a file do not add up")
			}
			f.Pieces = append(f.Pieces, Chunk{SHA256: hash, Size: k})
		}
		if err := sum.add(f); err != nil {
			return DataManifest{}, err
		}
		if err := fn(f); err != nil {
			return DataManifest{}, err
		}
	}
	m := sum.total()
	if m.ID != set.ManifestID || m.Size != set.Size || m.Files != set.Files {
		return bad("it is not the data set's")
	}
	return m, nil
}

const manifestHead = "lfm1\n"

func manifestMode(exec bool) string {
	if exec {
		return "x"
	}
	return "-"
}

func pieceLines(pieces []Chunk) string {
	var b strings.Builder
	for _, c := range pieces {
		fmt.Fprintf(&b, "%s %d\n", c.SHA256, c.Size)
	}
	return b.String()
}

func parseFileLine(l string) (DataFile, bool) {
	f := strings.SplitN(strings.TrimSuffix(l, "\n"), " ", 5)
	if len(f) != 5 || f[0] != "file" || f[2] != "x" && f[2] != "-" {
		return DataFile{}, false
	}
	size, ok1 := decimal(f[1])
	mtime, ok2 := decimal(f[3])
	return DataFile{Path: f[4], Size: size, Exec: f[2] == "x", MtimeMs: mtime}, ok1 && ok2 && size >= 0
}

// decimal parses a number written the one way strconv writes it.
func decimal(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && strconv.FormatInt(n, 10) == s
}

func isSHA256(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

// manifestSum adds up files and the id: the SHA-256 of the text without the times.
type manifestSum struct {
	h    hash.Hash
	m    DataManifest
	last string
}

func newManifestSum() *manifestSum {
	s := &manifestSum{h: sha256.New()}
	io.WriteString(s.h, manifestHead)
	return s
}

func (s *manifestSum) add(f DataFile) error {
	if s.m.Files > 0 && f.Path <= s.last {
		return NewError(CodeInvalidRequest, "manifest: the files are not in the order of their paths")
	}
	s.last = f.Path
	s.m.Files++
	s.m.Size += f.Size
	s.m.Pieces += int64(len(f.Pieces))
	_, err := fmt.Fprintf(s.h, "file %d %s %s\n%s", f.Size, manifestMode(f.Exec), f.Path, pieceLines(f.Pieces))
	return err
}

func (s *manifestSum) total() DataManifest {
	s.m.ID = hex.EncodeToString(s.h.Sum(nil))
	return s.m
}
