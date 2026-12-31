// Package testfiles makes the files that people have beside their code, for tests: sheets, letters, slides, photos, music and
// videos. They are real ones, made here from a seed: a program opens them, and the same seed gives the same bytes. Nothing of
// the product uses it.
package testfiles

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"path"
	"strings"
)

// Kind is what a file is, and the ending of its name.
type Kind string

// The kinds.
const (
	XLSX Kind = "xlsx"
	DOCX Kind = "docx"
	PPTX Kind = "pptx"
	PDF  Kind = "pdf"
	JPG  Kind = "jpg"
	PNG  Kind = "png"
	MP3  Kind = "mp3"
	MP4  Kind = "mp4"
	ZIP  Kind = "zip"
	CSV  Kind = "csv"
)

// Kinds are all of them.
var Kinds = []Kind{XLSX, DOCX, PPTX, PDF, JPG, PNG, MP3, MP4, ZIP, CSV}

// Make is a file of about size bytes. No two seeds give the same one.
func Make(kind Kind, seed int64, size int) []byte {
	rnd := rand.New(rand.NewSource(seed))
	switch kind {
	case XLSX:
		return office(xlsxParts, "xl/worksheets/sheet1.xml", sheet(rnd, seed, size))
	case DOCX:
		return office(docxParts, "word/document.xml", letter(rnd, seed, size))
	case PPTX:
		return office(pptxParts, "ppt/slides/slide1.xml", slide(rnd, seed, size))
	case PDF:
		return pdf(rnd, seed, size)
	case JPG, PNG:
		return photo(kind, rnd, seed, size)
	case MP3:
		return song(rnd, seed, size)
	case MP4:
		return append(mp4Head(seed, uint64(max(size-mp4HeadLen, 0))), noise(rnd, max(size-mp4HeadLen, 0))...)
	case ZIP:
		return pack([]part{{"README.txt", fmt.Sprintf("Number %d\n", seed)}, {"data/numbers.bin", string(noise(rnd, size))}})
	case CSV:
		var b strings.Builder
		fmt.Fprintf(&b, "id,name,amount\n%d,\"the first, with a comma\",0\n", seed)
		for i := 0; b.Len() < size; i++ {
			fmt.Fprintf(&b, "%d,row %d,%d.%02d\n", i, rnd.Intn(1e6), rnd.Intn(1e5), rnd.Intn(100))
		}
		return []byte(b.String())
	}
	panic("testfiles: no kind " + string(kind))
}

func noise(rnd *rand.Rand, n int) []byte {
	b := make([]byte, n)
	rnd.Read(b)
	return b
}

// ---- Excel, Word and PowerPoint: a zip file with the parts that the program asks for ----

type part struct{ name, text string }

// pack is a zip file with these parts, in this order and without a time.
func pack(parts []part) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, p := range parts {
		w, err := z.Create(p.name)
		if err == nil {
			_, err = io.WriteString(w, p.text)
		}
		if err != nil {
			panic(err) // a buffer takes everything
		}
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func office(parts []part, name, text string) []byte {
	return pack(append(parts[:len(parts):len(parts)], part{name, text}))
}

const (
	xmlHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	relsNS   = `xmlns="http://schemas.openxmlformats.org/package/2006/relationships"`
	typesNS  = `xmlns="http://schemas.openxmlformats.org/package/2006/content-types"`
	officeNS = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
	mainType = `application/vnd.openxmlformats-officedocument.`
	drawNS   = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="` + officeNS + `" xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`
)

// types is the list of the parts of a file, each "path type", with the type's end after mainType.
func types(parts ...string) part {
	b := xmlHead + `<Types ` + typesNS + `><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`
	for _, p := range parts {
		name, kind, _ := strings.Cut(p, " ")
		b += `<Override PartName="/` + name + `" ContentType="` + mainType + kind + `+xml"/>`
	}
	return part{"[Content_Types].xml", b + `</Types>`}
}

// rels says what the part at name leads to, each "kind target": rId1, rId2 and so on.
func rels(name string, to ...string) part {
	b := xmlHead + `<Relationships ` + relsNS + `>`
	for i, t := range to {
		kind, target, _ := strings.Cut(t, " ")
		b += fmt.Sprintf(`<Relationship Id="rId%d" Type="%s/%s" Target="%s"/>`, i+1, officeNS, kind, target)
	}
	dir, base := path.Split(name) // "" is the file itself
	return part{dir + "_rels/" + base + ".rels", b + `</Relationships>`}
}

var xlsxParts = []part{
	types("xl/workbook.xml spreadsheetml.sheet.main", "xl/worksheets/sheet1.xml spreadsheetml.worksheet"),
	rels("", "officeDocument xl/workbook.xml"),
	{"xl/workbook.xml", xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + officeNS + `"><sheets><sheet name="Budget" sheetId="1" r:id="rId1"/></sheets></workbook>`},
	rels("xl/workbook.xml", "worksheet worksheets/sheet1.xml"),
}

// sheet has its seed in A1 and random numbers below. A row takes about 20 bytes of the file.
func sheet(rnd *rand.Rand, seed int64, size int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `%s<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1"><v>%d</v></c></row>`, xmlHead, seed)
	for r := 2; r < 2+max(size-1200, 0)/20; r++ {
		fmt.Fprintf(&b, `<row r="%d"><c r="A%d"><v>%d</v></c><c r="B%d"><v>%d.%02d</v></c></row>`, r, r, rnd.Int31(), r, rnd.Intn(1e6), rnd.Intn(100))
	}
	return b.String() + `</sheetData></worksheet>`
}

var docxParts = []part{
	types("word/document.xml wordprocessingml.document.main"),
	rels("", "officeDocument word/document.xml"),
}

// words is text of random letters, of about n bytes when it is packed.
func words(rnd *rand.Rand, n int) string {
	b := make([]byte, 0, n*8/5)
	for len(b) < n*8/5 {
		if b = append(b, byte('a'+rnd.Intn(26))); rnd.Intn(7) == 0 {
			b = append(b, ' ')
		}
	}
	return string(b)
}

func letter(rnd *rand.Rand, seed int64, size int) string {
	return fmt.Sprintf(`%s<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Letter %d</w:t></w:r></w:p><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:body></w:document>`,
		xmlHead, seed, words(rnd, max(size-900, 0)))
}

const (
	noShapes = `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
	oneFill  = `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	oneLine  = `<a:ln>` + oneFill + `</a:ln>`
	noEffect = `<a:effectStyle><a:effectLst/></a:effectStyle>`
	oneFont  = `<a:latin typeface="Arial"/><a:ea typeface=""/><a:cs typeface=""/>`
)

var pptxParts = []part{
	types("ppt/presentation.xml presentationml.presentation.main", "ppt/slides/slide1.xml presentationml.slide",
		"ppt/slideLayouts/slideLayout1.xml presentationml.slideLayout", "ppt/slideMasters/slideMaster1.xml presentationml.slideMaster", "ppt/theme/theme1.xml theme"),
	rels("", "officeDocument ppt/presentation.xml"),
	{"ppt/presentation.xml", xmlHead + `<p:presentation ` + drawNS + `><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst><p:sldId id="256" r:id="rId2"/></p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`},
	rels("ppt/presentation.xml", "slideMaster slideMasters/slideMaster1.xml", "slide slides/slide1.xml"),
	rels("ppt/slides/slide1.xml", "slideLayout ../slideLayouts/slideLayout1.xml"),
	{"ppt/slideLayouts/slideLayout1.xml", xmlHead + `<p:sldLayout ` + drawNS + ` type="blank"><p:cSld><p:spTree>` + noShapes + `</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`},
	rels("ppt/slideLayouts/slideLayout1.xml", "slideMaster ../slideMasters/slideMaster1.xml"),
	{"ppt/slideMasters/slideMaster1.xml", xmlHead + `<p:sldMaster ` + drawNS + `><p:cSld><p:spTree>` + noShapes + `</p:spTree></p:cSld><p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`},
	rels("ppt/slideMasters/slideMaster1.xml", "slideLayout ../slideLayouts/slideLayout1.xml", "theme ../theme/theme1.xml"),
	{"ppt/theme/theme1.xml", theme()},
}

func theme() string {
	colours := ""
	for i, name := range strings.Fields("dk1 lt1 dk2 lt2 accent1 accent2 accent3 accent4 accent5 accent6 hlink folHlink") {
		colours += fmt.Sprintf(`<a:%s><a:srgbClr val="%06X"/></a:%s>`, name, []int{0, 0xFFFFFF, 0x222244, 0xEEEEEE}[i%4], name)
	}
	three := func(s string) string { return strings.Repeat(s, 3) }
	return xmlHead + `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Plain"><a:themeElements><a:clrScheme name="Plain">` + colours +
		`</a:clrScheme><a:fontScheme name="Plain"><a:majorFont>` + oneFont + `</a:majorFont><a:minorFont>` + oneFont + `</a:minorFont></a:fontScheme><a:fmtScheme name="Plain"><a:fillStyleLst>` + three(oneFill) +
		`</a:fillStyleLst><a:lnStyleLst>` + three(oneLine) + `</a:lnStyleLst><a:effectStyleLst>` + three(noEffect) + `</a:effectStyleLst><a:bgFillStyleLst>` + three(oneFill) + `</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`
}

func slide(rnd *rand.Rand, seed int64, size int) string {
	return fmt.Sprintf(`%s<p:sld %s><p:cSld><p:spTree>%s<p:sp><p:nvSpPr><p:cNvPr id="2" name="Text"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="500000" y="500000"/><a:ext cx="8000000" cy="5000000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr/><a:p><a:r><a:t>Slide %d</a:t></a:r></a:p><a:p><a:r><a:t>%s</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`,
		xmlHead, drawNS, noShapes, seed, words(rnd, max(size-3800, 0)))
}

// ---- The others ----

// pdf has one page with its seed, and random bytes in a part that no page shows.
func pdf(rnd *rand.Rand, seed int64, size int) []byte {
	show := fmt.Sprintf("BT /F1 24 Tf 72 720 Td (Page %d) Tj ET", seed)
	body := noise(rnd, max(size-800, 0))
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	var at []int
	for _, o := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(show), show),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(body), body),
	} {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(at), o)
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, o := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return b.Bytes()
}

// photo is a picture of random dots, and the first ones are its seed.
func photo(kind Kind, rnd *rand.Rand, seed int64, size int) []byte {
	dots, wide := max(size, 400), 16
	if kind == PNG {
		dots /= 3 // a dot of random colours takes three bytes there, and about one in a jpg
	}
	for wide*wide*3/4 < dots {
		wide += 8
	}
	m := image.NewNRGBA(image.Rect(0, 0, wide, wide*3/4))
	rnd.Read(m.Pix)
	for i := 3; i < len(m.Pix); i += 4 {
		m.Pix[i] = 255
	}
	for i := range 64 { // each bit is a block of its own, dark or bright, so that it also shows in a jpg
		for x := range 2 {
			at := m.PixOffset(i%8*2+x, i/8)
			v := byte(seed >> i & 1 * 255)
			m.Pix[at], m.Pix[at+1], m.Pix[at+2] = v, v, v
		}
	}
	var b bytes.Buffer
	var err error
	if kind == PNG {
		err = png.Encode(&b, m)
	} else {
		err = jpeg.Encode(&b, m, &jpeg.Options{Quality: 75})
	}
	if err != nil {
		panic(err)
	}
	return b.Bytes()
}

const mp3Frame = 417 // MPEG 1 layer 3, 128 kbit/s at 44.1 kHz

// song has its seed as its title, and frames of random bytes.
func song(rnd *rand.Rand, seed int64, size int) []byte {
	title := fmt.Sprintf("\x00Song %d", seed)
	b := []byte("ID3\x03\x00\x00")
	b = append(b, 0, 0, 0, byte(10+len(title)))
	b = append(b, "TIT2"...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(title)))
	b = append(append(b, 0, 0), title...)
	for ok := true; ok; ok = len(b) < size {
		b = append(append(b, 0xff, 0xfb, 0x90, 0x00), noise(rnd, mp3Frame-4)...)
	}
	return b
}

const mp4HeadLen = 24 + 8 + 8 + 100 + 16

// mp4Head is all of a video but its pictures and sounds, of which body bytes follow.
func mp4Head(seed int64, body uint64) []byte {
	be := binary.BigEndian
	b := append(be.AppendUint32(nil, 24), "ftypisom\x00\x00\x02\x00isommp42"...)
	b = append(be.AppendUint32(b, 8+8+100), "moov"...)
	b = append(be.AppendUint32(b, 8+100), "mvhd"...)
	film := make([]byte, 100)
	be.PutUint32(film[4:], uint32(seed)) // when it was made
	be.PutUint32(film[8:], uint32(seed>>32))
	be.PutUint32(film[12:], 1000) // parts of a second
	be.PutUint32(film[16:], 60_000)
	be.PutUint32(film[20:], 0x10000)
	be.PutUint16(film[24:], 0x100)
	for i, v := range []uint32{0x10000, 0, 0, 0, 0x10000, 0, 0, 0, 0x40000000} {
		be.PutUint32(film[36+4*i:], v)
	}
	be.PutUint32(film[96:], 1)
	b = append(b, film...)
	return be.AppendUint64(append(be.AppendUint32(b, 1), "mdat"...), body+16)
}

// ---- Is it whole? ----

// officeParts are what a program looks for first.
var officeParts = map[Kind]string{XLSX: "xl/worksheets/sheet1.xml", DOCX: "word/document.xml", PPTX: "ppt/slides/slide1.xml"}

// Check reads a file of Make as the programs do. A file that is empty, cut, or put together from two does not pass; one that
// has only other random bytes in it can.
func Check(kind Kind, b []byte) error {
	r := bytes.NewReader(b)
	switch kind {
	case XLSX, DOCX, PPTX, ZIP:
		z, err := zip.NewReader(r, int64(len(b)))
		if err != nil {
			return err
		}
		names := map[string]bool{}
		for _, f := range z.File {
			names[f.Name] = true
			in, err := f.Open()
			if err != nil {
				return err
			}
			text, err := io.ReadAll(in) // with its check sum
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
			if kind != ZIP {
				for d := xml.NewDecoder(bytes.NewReader(text)); err == nil; {
					_, err = d.Token()
				}
				if err != io.EOF {
					return fmt.Errorf("%s: %w", f.Name, err)
				}
			}
		}
		if p := officeParts[kind]; p != "" && !(names[p] && names["[Content_Types].xml"] && names["_rels/.rels"]) {
			return fmt.Errorf("%s has only %v", kind, names)
		}
		return nil
	case PNG:
		_, err := png.Decode(r)
		return err
	case JPG:
		if !bytes.HasSuffix(b, []byte{0xff, 0xd9}) {
			return errors.New("the picture has no end")
		}
		_, err := jpeg.Decode(r)
		return err
	case PDF:
		var at int
		i := bytes.LastIndex(b, []byte("startxref\n"))
		if i < 0 || !bytes.HasPrefix(b, []byte("%PDF-")) || !bytes.HasSuffix(b, []byte("\n%%EOF\n")) {
			return errors.New("no head or no end of a pdf")
		}
		if _, err := fmt.Sscan(string(b[i+10:]), &at); err != nil || at >= len(b) || !bytes.HasPrefix(b[at:], []byte("xref\n")) {
			return fmt.Errorf("the list of its parts is not at %d", at)
		}
		for n, line := range strings.Split(string(b[at:i]), "\n")[2:] { // after the head of the list, a line for each part
			var part, long int
			if n == 0 || !strings.HasSuffix(line, " n ") {
				continue
			}
			if _, err := fmt.Sscanf(line, "%d", &part); err != nil || part >= at || !bytes.HasPrefix(b[part:], fmt.Appendf(nil, "%d 0 obj\n", n)) {
				return fmt.Errorf("part %d is not where the list says", n)
			}
			_, rest, stream := bytes.Cut(b[part:min(part+60, at)], []byte(" 0 obj\n<< /Length "))
			if !stream {
				continue
			}
			if _, err := fmt.Sscanf(string(rest), "%d", &long); err != nil {
				return err
			}
			body := part + bytes.Index(b[part:], []byte("stream\n")) + 7
			if body+long > at || !bytes.HasPrefix(b[body+long:], []byte("\nendstream")) {
				return fmt.Errorf("part %d does not have its %d bytes", n, long)
			}
		}
		return nil
	case MP3:
		if len(b) < 10 || string(b[:3]) != "ID3" {
			return errors.New("no title")
		}
		rest := b[10+min(int(b[9]), len(b)-10):]
		for ; len(rest) >= mp3Frame && rest[0] == 0xff && rest[1] == 0xfb; rest = rest[mp3Frame:] {
		}
		if len(rest) > 0 || len(b) < mp3Frame {
			return fmt.Errorf("%d bytes are no whole frame", len(rest))
		}
		return nil
	case MP4:
		seen := ""
		for rest := b; len(rest) > 0; {
			if len(rest) < 16 {
				return errors.New("cut in a box")
			}
			n := uint64(binary.BigEndian.Uint32(rest))
			if n == 1 {
				n = binary.BigEndian.Uint64(rest[8:])
			}
			if n < 8 || n > uint64(len(rest)) {
				return fmt.Errorf("a box %q of %d bytes, and %d are left", rest[4:8], n, len(rest))
			}
			seen += string(rest[4:8]) + " "
			rest = rest[n:]
		}
		if seen != "ftyp moov mdat " {
			return fmt.Errorf("the boxes are %q", seen)
		}
		return nil
	case CSV:
		if !bytes.HasSuffix(b, []byte("\n")) {
			return errors.New("the last line has no end")
		}
		_, err := csv.NewReader(r).ReadAll() // every row has as many fields as the first one
		return err
	}
	return fmt.Errorf("no kind %q", kind)
}
