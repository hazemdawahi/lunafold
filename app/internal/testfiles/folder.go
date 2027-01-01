package testfiles

import (
	"bufio"
	"math/rand"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Names that people give their files, without the ending. The two with accents are spelled in the two ways of Unicode: one
// letter with its accent (NFC), as Windows and Linux write it, and the letter and then the accent (NFD), as old Macs do.
var Names = struct{ Spaces, NFC, NFD, Arabic, Emoji, Long string }{
	Spaces: "Budget 2026  (final, v2)",
	NFC:    norm.NFC.String("Übersicht für März"),
	NFD:    norm.NFD.String("Résumé d'été"),
	Arabic: "ميزانية العائلة ٢٠٢٦",
	Emoji:  "Ferien 🏖️ mit 👩‍👩‍👧‍👦",
	Long:   strings.Repeat("Minutes of the meeting ", 9)[:195], // 200 letters with ".xlsx"
}

// Folder is what an ordinary folder holds, by path: loose files of every kind beside folders without Git, from 0 bytes to 20 MB,
// and names of every sort. There is no project in it.
func Folder(seed int64) map[string][]byte {
	files := map[string][]byte{
		"empty.txt":                     {},
		"Office/not started yet.xlsx":   {},
		"Videos/Vacation.mp4":           Make(MP4, seed+100, 20_000_000),
		"Videos/" + Names.Long + ".mp4": Make(MP4, seed+101, 3_000_000),
	}
	names := []string{Names.Spaces, Names.NFC, Names.NFD, Names.Arabic, Names.Emoji, Names.Long, "plain"}
	dirs := []string{"", "Office/", "Fotos & Musik/", "العمل/" + Names.Arabic + "/"}
	for i, kind := range Kinds {
		for j, dir := range dirs {
			n := i*len(dirs) + j
			files[dir+names[(i+j)%len(names)]+"."+string(kind)] = Make(kind, seed+int64(n), 1000<<(n%9)) // up to 256 KB
		}
	}
	return files
}

// Write puts files, by path, below dir.
func Write(dir string, files map[string][]byte) error {
	for p, b := range files {
		at := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(at, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// WriteVideo writes a video of size bytes to p, up to several GB, and holds little of it in memory. After its head the same
// 37 pieces of 8 MiB come again and again, so that a hub that keeps each piece once needs 300 MB for all of it.
func WriteVideo(p string, seed, size int64) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	left := size - mp4HeadLen
	if _, err := w.Write(mp4Head(seed, uint64(left))); err != nil {
		return err
	}
	const pieces, piece = 37, 8 << 20
	body := make([]byte, piece)
	for i := int64(0); left > 0; i++ {
		rand.New(rand.NewSource(seed + i%pieces)).Read(body)
		n := min(left, piece)
		if _, err := w.Write(body[:n]); err != nil {
			return err
		}
		left -= n
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
