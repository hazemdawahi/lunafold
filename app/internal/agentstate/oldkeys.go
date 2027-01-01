package agentstate

import (
	"bytes"
	"encoding/base64"
	"math/bits"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Keys out of old conversations (D-812). An old conversation can have printed any key, and a device knows only its own
// secrets. ReplaceKeys and ReplaceKeysText put the placeholder of state.md §15.1 in the place of every value that has
// the form of a maker's key or stands beside a secret name. They run once, before the first upload, and after the
// Tokenizer: that one escapes "@@LF_", so a placeholder made before it would arrive as text. Sync.filter calls
// them for the older sessions of a computer.

// ReplaceKeys takes the keys out of one line of a transcript (without its newline), as Tokenizer.TokenizeLine returns
// it. n counts the new placeholders. A line without a key comes back as it is, a line that is no JSON is text, and a
// second run changes nothing.
//
// Strings that a maker signed or encrypted stay. But a thinking block is signed for all text before it: whoever sends
// a conversation on after n > 0 has to leave out every thinking and redacted_thinking block from this line on, or the
// newest models refuse it.
func ReplaceKeys(line []byte) (out []byte, n int) {
	spans, ok := scanJSON(line)
	if !ok || !utf8.Valid(line) {
		s, n := ReplaceKeysText(string(line))
		if n == 0 {
			return line, 0
		}
		out, more := ReplaceKeys([]byte(s)) // without the key it can be JSON
		return out, n + more
	}
	for {
		var known []string
		next, k := changeStrings(line, spans, func(s, name string, lines bool) (string, int) {
			return replaceKeys(s, name, lines, &known)
		})
		if len(known) > 0 {
			spans, _ = scanJSON(next)
			replace, more := knownReplacer(known), 0
			next, more = changeStrings(next, spans, func(s, name string, _ bool) (string, int) {
				if strings.HasSuffix(strings.ToLower(name), "id") {
					return s, 0 // the ids hold a transcript together
				}
				return replace(s)
			})
			k += more
		}
		if k == 0 {
			return line, n
		}
		line, n = next, n+k
		spans, _ = scanJSON(line)
	}
}

// ReplaceKeysText does the same for the text of a tool result, as Tokenizer.TokenizeFile returns it.
func ReplaceKeysText(s string) (string, int) {
	for n := 0; ; {
		var known []string
		next, k := replaceKeys(s, "", false, &known)
		if len(known) > 0 {
			var more int
			next, more = knownReplacer(known)(next)
			k += more
		}
		if k == 0 {
			return s, n
		}
		s, n = next, n+k
	}
}

// knownReplacer returns what puts the placeholders of the values in known into a text, and counts them. The longest value
// goes first: a line can show only the beginning of a key.
func knownReplacer(known []string) func(s string) (string, int) {
	slices.SortFunc(known, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, v := range known {
		pairs = append(pairs, v, SecretToken(v))
	}
	r := strings.NewReplacer(pairs...)
	return func(s string) (string, int) {
		out := r.Replace(s)
		return out, strings.Count(out, secretTokenPre) - strings.Count(s, secretTokenPre)
	}
}

// changeStrings puts change(s, name, lines) in the place of the strings of a line, and adds up its counts. name is the
// one that s stands under. A list whose strings are the lines of a text, as in the patch of an edit, comes as one text,
// with lines set. Pictures stay, and what a maker signed or encrypted.
func changeStrings(line []byte, spans []strSpan, change func(s, name string, lines bool) (string, int)) (out []byte, n int) {
	done, aws := 0, 0
	key, name := "", "" // of the next value: what it stands under, and its name, which another field can give it
	put := func(sp strSpan, s string) {
		out = encodeJSONString(append(out, line[done:sp.start]...), s)
		done = sp.end
	}
	for i := 0; i < len(spans); i++ {
		sp := spans[i]
		tok := line[sp.start:sp.end]
		if isObjectKey(line, sp.end) {
			key = decodeJSONString(tok, sp.escaped)
			s, k := change(key, "", false)
			if k > 0 {
				put(sp, s)
				key, n = s, n+k
			}
			if name = key; valueNameRe.MatchString(key) && !secretName(key) {
				name = nameBeside(line, spans, i)
			}
			continue
		}
		if i > 0 && bytes.ContainsAny(line[spans[i-1].end:sp.start], "{}]") {
			key, name = "", "" // only the values of a list share the name before it
		}
		if isSigned(line, spans, i, key) || isPicture(tok, sp.escaped) && !secretName(name) {
			continue
		}
		if texts := linesOfList(line, spans, i); texts != nil {
			s, k := change(strings.Join(texts, "\n"), name, true)
			if k > 0 {
				for j, t := range strings.Split(s, "\n") {
					if t != texts[j] {
						put(spans[i+j], t)
					}
				}
			}
			i, n = i+len(texts)-1, n+k
			continue
		}
		text := decodeJSONString(tok, sp.escaped)
		if i < aws && len(text) == 40 && awsSecretRe.MatchString(text) && !isHex(text) {
			name = "aws_secret_access_key"
		}
		if awsWholeIDRe.MatchString(text) {
			aws = i + 5
		}
		if s, k := change(text, name, false); k > 0 {
			put(sp, s)
			n += k
		}
	}
	if n == 0 {
		return line, 0
	}
	return append(out, line[done:]...), n
}

// linesOfList returns the strings of the list that begins with spans[i], when there is more than one and each is a line.
func linesOfList(line []byte, spans []strSpan, i int) (texts []string) {
	if !bytes.HasSuffix(bytes.TrimRight(line[:spans[i].start], " \t\r\n"), []byte("[")) {
		return nil
	}
	for k := i; k < len(spans) && (k == i || len(bytes.Trim(line[spans[k-1].end:spans[k].start], ", \t\r\n")) == 0); k++ {
		tok := line[spans[k].start:spans[k].end]
		text := decodeJSONString(tok, spans[k].escaped)
		if strings.IndexByte(text, '\n') >= 0 || isPicture(tok, spans[k].escaped) {
			return nil
		}
		texts = append(texts, text)
	}
	if len(texts) < 2 {
		return nil
	}
	return texts
}

var (
	valueNameRe = regexp.MustCompile(`(?i)^(?:\w{0,20}value|text|default)$`)
	ownNameRe   = regexp.MustCompile(`(?i)(?:name|key|element|field|label|selector)$`)
)

// nameBeside returns the name that the field spans[i] called "value" has from a field before it, or from its object:
// {"name": "API_KEY", "type": "x", "value": ".."}, {"db_password": {"type": "x", "value": ".."}}
func nameBeside(line []byte, spans []strSpan, i int) string {
	text := func(k int) string { return decodeJSONString(line[spans[k].start:spans[k].end], spans[k].escaped) }
	for k := i - 1; k >= 0 && k > i-20; k-- {
		between := line[spans[k].end:spans[k+1].start]
		s := text(k)
		if bytes.IndexByte(between, '{') >= 0 { // the object begins
			if isObjectKey(line, spans[k].end) {
				return s
			}
			return ""
		}
		if bytes.IndexByte(between, '}') >= 0 {
			return ""
		}
		if len(s) < 64 && !isObjectKey(line, spans[k].end) && secretName(s) && (strings.IndexByte(s, ' ') < 0 || ownNameRe.MatchString(text(k-1))) {
			return s
		}
	}
	return ""
}

func isObjectKey(line []byte, i int) bool {
	for i < len(line) && line[i] <= ' ' {
		i++
	}
	return i < len(line) && line[i] == ':'
}

// isSigned: a string that its maker refuses when it has changed. Encrypted "data" stands beside the type of its block.
func isSigned(line []byte, spans []strSpan, i int, name string) bool {
	redacted := func(k int) bool {
		return k > 0 && k < len(spans) && string(line[spans[k].start:spans[k].end]) == `"redacted_thinking"`
	}
	return strings.HasPrefix(name, "encrypted_") || strings.HasSuffix(strings.ToLower(name), "signature") ||
		name == "data" && (redacted(i-2) || redacted(i+2))
}

// isPicture: a long string of nothing but base64. This looks once at each byte, a search would look for keys at each.
func isPicture(tok []byte, escaped bool) bool {
	if escaped || len(tok) < 1024 || bytes.HasPrefix(tok[1:], []byte(keyBlock64)) {
		return false
	}
	for _, b := range tok[1 : len(tok)-1] {
		if !isBase64[b] {
			return false
		}
	}
	return true
}

// replaceKeys goes once through a text, from left to right. name is the one it stands under in its line, or "", and known
// gets the values that went.
func replaceKeys(s, name string, lines bool, known *[]string) (string, int) {
	c := keyCutter{s: s, lines: lines, known: known}
	if p, ok := pairOf(name, 0); ok {
		for from := 0; from < len(s); {
			to := len(s)
			if k := strings.IndexByte(s[from:], '\n'); lines && k >= 0 {
				to = from + k
			}
			c.literal(p, from, to)
			from = to + 1
		}
	}
	c.run()
	if c.n == 0 {
		return s, 0
	}
	return c.out.String() + s[c.last:], c.n
}

type keyCutter struct {
	s       string
	lines   bool            // s is a list of lines, and each one keeps its place
	out     strings.Builder // s[:last] with the placeholders
	last, n int
	named   int // the names before this place are done
	known   *[]string
	cuts    []string // the values that went
}

// cut puts a placeholder in the place of s[from:to] and of what a terminal broke off. In a list each line gets its own.
func (c *keyCutter) cut(from, to int) {
	if from < c.last {
		return
	}
	v, end := c.unbroken(from, to, len(c.s))
	c.cuts = append(c.cuts, v)
	c.out.WriteString(c.s[c.last:from])
	parts := []string{v}
	if c.lines {
		parts = strings.Split(v, "\n")
	}
	for i, part := range parts {
		if i > 0 {
			c.out.WriteByte('\n')
			if part != "" && strings.IndexByte("+- ", part[0]) >= 0 { // the sign of a line in a patch
				c.out.WriteByte(part[0])
				part = part[1:]
			}
		}
		if part != "" {
			c.out.WriteString(SecretToken(part))
			c.n++
		}
	}
	c.last = end
	if !strings.HasPrefix(v, "-----BEGIN ") {
		c.remember(v)
		return
	}
	for _, m := range keyLineRe.FindAllStringSubmatch(v, -1) {
		c.remember(m[1])
	}
}

var (
	keyLineRe = regexp.MustCompile(`(?:^|[^\w+/\\]|\\+[nrt])([A-Za-z0-9+/]{16,}={0,2})`)
	uuidRe    = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

// remember: the value v goes from every other place of the text or the line too, where nothing may tell what it is: a
// patch can show the middle of a private key. A search for a very long one would take the square of its length.
func (c *keyCutter) remember(v string) {
	if len(v) >= 16 && len(v) <= 1024 && !isWords(v) && !uuidRe.MatchString(v) {
		*c.known = append(*c.known, v)
	}
}

// unbroken returns the value s[from:to] with what a terminal broke off, up to limit bytes, and where that ends.
func (c *keyCutter) unbroken(from, to, limit int) (string, int) {
	pieces := []string{c.s[from:to]}
	for !c.lines && to-from < limit {
		start, end := c.wraps(to)
		if end == 0 {
			break
		}
		pieces, to = append(pieces, c.s[start:end]), end
	}
	return strings.Join(pieces, ""), to
}

var (
	// a line break in a value, with the backslash of a shell, an indent, the border of a box or the mark of a quotation
	breakRe   = regexp.MustCompile(`^(?:\\|` + blanks + `(?:│[ \t]*)?)\r?\n` + blanks + `(?:[│>][ \t]+)?`)
	wrappedRe = regexp.MustCompile(`^([\w+/.-]+={0,2})[ \t]*(?:$|[\r\n\x1b"'\x60,;│\\])`)
)

// wraps returns where the next line begins and ends when a terminal broke a value at i: a line of 40 characters or more
// ends there, and the next one is one more piece, no longer than that. Else it returns 0.
func (c *keyCutter) wraps(i int) (start, end int) {
	br := breakRe.FindStringIndex(c.s[i:min(len(c.s), i+200)])
	if br == nil {
		return 0, 0
	}
	line := c.s[max(0, i-400):i]
	width := len(line) - 1 - strings.LastIndexByte(line, '\n')
	start = i + br[1]
	m := wrappedRe.FindStringSubmatchIndex(c.s[start:min(len(c.s), start+1+width)])
	if width < 40 || m == nil || m[3] < 4 || m[3] > width || isWords(c.s[start:start+m[3]]) { // a short one can be a command
		return 0, 0
	}
	return start, start + m[3]
}

// ---- where a search starts

// An anchor is what every key or its name begins with. find gets its place: text stands at s[i:end].
type anchor struct {
	text string
	fold bool // text is in small letters and stands for capitals too
	find func(c *keyCutter, i, end int)
}

// What the keys of the makers begin with: the forms of state.md §14.3, GitHub's "Supported secret scanning patterns",
// the rules of gitleaks, the makers' own pages.
const (
	// No other text begins like these.
	sureForms = `sk-ant- sk-proj- sk-svcacct- sk-admin- sk-or-v1- sk_live_ sk_test_ sk_prod_ rk_live_ rk_test_ rk_prod_
		whsec_ oat01- oat02- AIza ya29. GOCSPX- ghp_ gho_ ghu_ ghs_ ghr_ github_pat_ glpat- gldt- glrt- glrtr- glcbt- glptt-
		glft- glimt- glagent- gloas- glsoat- glffct- xoxa- xoxb- xoxc- xoxd- xoxe- xoxo- xoxp- xoxr- xoxs- xapp- fm1a_
		fm1r_ fm2_ fo1_ dop_v1_ doo_v1_ dor_v1_ lfd_ lfa_ lfb_ lfs_ lfe_ lfp- AGE-SECRET-KEY-1 ATATT3 ATCTT3 CCIPAT_
		CCIPRJ_ CFPAT- CLOJARS_ FLWSECK GR1348941 HRKU- NRAK- NRII- NRJS- PMAK- cfk_ cfut_ cfat_ cfoat_ dckr_pat_
		dckr_oat_ dp.pt. dp.st. dp.ct. dp.sa. dp.scim. dp.audit. dt0c01. figd_ glsa_ lin_api_ lin_oauth_
		lsv2_ ops_eyJ pcsk_ pplx- pscale_tkn_ pscale_pw_ pscale_oauth_ rdme_ rubygems_ sb_secret_ shippo_ shpat_ shpca_
		shppa_ shpss_ shptka_ sk.eyJ sntrys_ sntryu_ sq0atp- sq0csp- tk-us- tvly- vercel_blob_rw_ xkeysib- xsmtpsib-
		IQoJb3JpZ2lu FwoGZXIvYXdz FQoGZXIvYXdz mdb_sa_sk_ wandb_v1_ npg_`
	// Other text does: the rest has to be long and no words.
	otherForms = `sk- sk_ hf_ npm_ pypi- SG. 1//0 api_org_ secret_ re_ fw_ r8_ AQ. ABSK bedrock-api-key- EZAK EZTK AKCp hvs. hvb. hvr.
		cmVmd ATBB duffel_ glc_ ico- ntn_ pnu_ sgp_ tfp_ vcp_ vci_ vca_ vcr_ vck_ sbp_ gsk_ xai- csk- e2b_ rpa_ phx_ phs_
		tskey- napi_ nfp_ polar_ pdl_ mlsn. p8e- fio-u- access-production- access-development- pat-na1- pat-na2- pat-eu1-
		sqa_ sqp_ squ_ nvapi- rnd_ jina_ llx- bkua_ bkct_ aio_ sm_aat_ sm_pat_ sm_sat_ s-s4t2ud- s-s4t2af- sha256~ eyJrIjoi
		ZXlK cio oy2 sl. AQVN tgp_v1_ tr_dev_ tr_prod_ sess- essu_ signkey- dtn_ rt_ nsec1 xprv9 amzn1.oa2-cs.v1.`
	keyBlock64 = `LS0tLS1CRUdJTi` // "-----BEGIN " in base64
	nameWords  = `key token secret pass pwd credential auth cookie mnemonic seed creds pw= pw:`
)

// exactForms are the ones that a beginning alone does not show. back is how much of the key stands before it.
var exactForms = []struct {
	begin string
	back  int
	re    *regexp.Regexp
}{
	{"eyJ", 0, regexp.MustCompile(`^eyJ[\w-]{8,}\.(?:[\w-]{8,}\.|[\w-]*\.[\w-]{8,})`)},                    // a JWT, also an encrypted one
	{"LTAI", 0, regexp.MustCompile(`^LTAI[A-Za-z0-9]{12,20}`)},                                            // Alibaba
	{"EAA", 0, regexp.MustCompile(`^EAA(?:[B-Za-z0-9][A-Za-z0-9]{100,}|A[B-Za-z0-9_-][\w-]{58,60}\b)`)},   // Facebook, Square
	{"key- fc- pul-", 0, regexp.MustCompile(`^(?:key|fc|pul)-[0-9a-f]{32,40}`)},                           // Mailgun, Firecrawl, Pulumi
	{"dapi", 0, regexp.MustCompile(`^dapi[0-9a-f]{32}`)},                                                  // Databricks
	{"pat sat.", 0, regexp.MustCompile(`^(?:pat\w{14}\.[0-9a-f]{64}|[ps]at\.[\w-]{22}\.\w{24}\.\w{20})`)}, // Airtable, Harness
	{"A3-", 0, regexp.MustCompile(`^A3-[A-Z0-9]{6}-[A-Z0-9]{6}-?[A-Z0-9]{5}(?:-[A-Z0-9]{5}){3}`)},         // 1Password
	{"v1.0-", 0, regexp.MustCompile(`^v1\.0-[0-9a-f]{24}-[0-9a-f]{146}`)},                                 // Cloudflare
	{"API-", 0, regexp.MustCompile(`^API-[A-Z0-9]{26}\b`)},                                                // Octopus
	{"4b1d", 0, regexp.MustCompile(`^4b1d[A-Za-z0-9]{38}\b`)},                                             // ClickHouse
	{"_mmk", 36, regexp.MustCompile(`^\w{6}_\w{29}_mmk`)},                                                 // MaxMind
	{"-us", 32, regexp.MustCompile(`^[0-9a-f]{32}-us\d{1,2}`)},                                            // Mailchimp
	{":AA", 10, regexp.MustCompile(`^\d{10}:AA[\w-]{33}`)},                                                // a Telegram bot
	{":AA", 9, regexp.MustCompile(`^\d{9}:AA[\w-]{33}`)},
	{".atlasv1.", 14, regexp.MustCompile(`^\w{14}\.atlasv1\.[\w=-]{60,70}`)},                            // Terraform
	{"0Q~ 1Q~ 2Q~ 3Q~ 4Q~ 5Q~ 6Q~ 7Q~ 8Q~ 9Q~", 3, regexp.MustCompile(`^[\w.~-]{3}\dQ~[\w.~-]{31,34}`)}, // Azure
	{"sig=", 1, regexp.MustCompile(`^[?&]sig=[\w%+/-]{40,}`)},                                           // the signature of an Azure address
	// Azure's keys with a mark: storage, Cosmos DB, Batch, API Management; Service Bus, Event Hubs, Relay, IoT; Functions;
	// Search, the container registry; AI services
	{"+ASt ACDb +ABa APIM", 76, regexp.MustCompile(`^[A-Za-z0-9+/]{76}(?:\+ASt|ACDb|\+ABa|APIM)[A-Za-z0-9+/]{5}[AQgw]==`)},
	{"+ASb +AEh +ARm AIoT", 33, regexp.MustCompile(`^[A-Za-z0-9+/]{33}(?:\+ASb|\+AEh|\+ARm|AIoT)[A-Za-z0-9+/]{6}=`)},
	{"AzFu", 44, regexp.MustCompile(`^[\w-]{44}AzFu[\w-]{5}[AQgw]==`)},
	{"AzSe +ACR", 42, regexp.MustCompile(`^[A-Za-z0-9+/]{42}(?:AzSe|\+ACR)[A-D][A-Za-z0-9+/]{5}`)},
	{"JQQJ99", 52, regexp.MustCompile(`^[A-Za-z0-9]{52}JQQJ99[A-Za-z0-9]{26}`)},
}

var (
	anchors = func() (list []anchor) {
		add := func(texts []string, fold bool, find func(c *keyCutter, i, end int)) {
			for _, t := range texts {
				list = append(list, anchor{t, fold, find})
			}
		}
		add(append(strings.Fields(sureForms), "FlyV1 "), false, (*keyCutter).sureForm)
		add(strings.Fields(otherForms), false, (*keyCutter).otherForm)
		for _, f := range exactForms {
			add(strings.Fields(f.begin), false, func(c *keyCutter, i, _ int) { c.exactForm(i, f.back, f.re) })
		}
		add([]string{"AKIA", "ASIA", "ABIA", "ACCA"}, false, (*keyCutter).awsKey)
		add([]string{"-----BEGIN "}, false, (*keyCutter).keyBlock)
		add([]string{"-----END "}, false, (*keyCutter).keyBlockTail)
		add([]string{keyBlock64}, false, (*keyCutter).keyBlockInBase64)
		add([]string{"://"}, false, (*keyCutter).url)
		add([]string{"hooks.slack.com/", "/api/webhooks/", ".webhook.office.com/"}, false, (*keyCutter).webhook)
		add([]string{"@tcp(", "@unix("}, false, (*keyCutter).goAddress)
		add([]string{"login(", "run("}, false, (*keyCutter).discordToken)
		add([]string{" -u", "--user"}, false, (*keyCutter).userFlag)
		add([]string{" -p", " -P ", " -N ", " -a ", " -w ", "pass:"}, false, (*keyCutter).passFlag)
		add([]string{"echo ", "printf "}, false, (*keyCutter).echo)
		add([]string{"<<<"}, false, (*keyCutter).hereText)
		add([]string{"send "}, false, (*keyCutter).answer)
		add([]string{" -b "}, false, (*keyCutter).cookieFlag)
		add([]string{"bearer ", "identified by "}, true, (*keyCutter).bearer)
		add([]string{"basic "}, true, (*keyCutter).basic)
		add(strings.Fields(nameWords), true, (*keyCutter).name)
		return list
	}()

	// anchorBits[n][b] has a bit for each group of anchors whose character n can be b. A group shares its first three
	// characters, so three looks at a place tell whether anything can begin there.
	anchorBits, anchorGroups = func() (at [3][256]uint64, groups [64][]anchor) {
		number := map[string]int{}
		for _, a := range anchors {
			head := a.text[:3]
			g, ok := number[head]
			if !ok {
				g = len(number) % 64
				number[head] = g
			}
			groups[g] = append(groups[g], a)
			for n := range at {
				at[n][head[n]] |= 1 << g
				if a.fold && isLower(head[n]) {
					at[n][head[n]-0x20] |= 1 << g
				}
			}
		}
		return at, groups
	}()
)

func (c *keyCutter) run() {
	s := c.s
	for i := c.last; i+2 < len(s); i++ {
		for m := anchorBits[0][s[i]] & anchorBits[1][s[i+1]] & anchorBits[2][s[i+2]]; m != 0; m &= m - 1 {
			for _, a := range anchorGroups[bits.TrailingZeros64(m)] {
				end := i + len(a.text)
				if i >= c.last && end <= len(s) && (s[i:end] == a.text || a.fold && strings.EqualFold(s[i:end], a.text)) {
					a.find(c, i, end)
				}
			}
		}
		if c.last > i {
			i = c.last - 1
		}
	}
}

// ---- the forms of the makers

const maxLook = 256 // of a value, before it is known to be one

// begins: no letter, digit, - or _ stands before i. A written-out \n or %3D, or the end of a terminal's color, is none.
func (c *keyCutter) begins(i int) bool {
	return boundary(c.s, i) || writtenOutRe.MatchString(c.s[max(0, i-8):i])
}

var writtenOutRe = regexp.MustCompile(`(?:\\[nrt]|\\u00[0-9a-fA-F]{2}|\\x[0-9a-fA-F]{2}|%[0-9a-fA-F]{2}|\[[0-9;]*m)$`)

// bodyEnd is the end of the key whose first characters end at i. A dot belongs to it when more follows, = when nothing
// does.
func bodyEnd(s string, i, limit int) int {
	for limit += i; i < len(s) && i < limit; i++ {
		switch b := s[i]; {
		case isTokenChar(b), b == '+', b == '/', b == '~':
		case b == '.' && i+1 < len(s) && isTokenChar(s[i+1]):
		case b == '=' && (i+1 == len(s) || s[i+1] == '_' || !isTokenChar(s[i+1]) && s[i+1] != '/'):
		case b == '%' && i+2 < len(s) && strings.Contains("2B 2F 3D 2b 2f 3d", s[i+1:i+3]): // + / =
		default:
			return i
		}
	}
	return i
}

func (c *keyCutter) sureForm(i, end int) {
	to := bodyEnd(c.s, end, maxLook)
	if body := c.s[end:to]; !c.inPicture(i) && (to-i >= minSecretLen && c.begins(i) && !isMention(body) || longRandom(body)) {
		c.cut(i, bodyEnd(c.s, to, len(c.s)))
	}
}

func (c *keyCutter) otherForm(i, end int) {
	to := bodyEnd(c.s, end, maxLook)
	if c.begins(i) && !c.inPicture(i) && longRandom(c.s[end:to]) {
		c.cut(i, bodyEnd(c.s, to, len(c.s)))
	}
}

// inPicture: does i stand inside 1 KB of base64, as in a data: address? Four letters come there by chance.
func (c *keyCutter) inPicture(i int) bool {
	in := func(k int) bool { return k >= c.last && k < len(c.s) && (isBase64[c.s[k]] || isTokenChar(c.s[k])) }
	from, to := i, i
	for i-from < 1024 && in(from-1) {
		from--
	}
	for from < i && to-from < 1024 && in(to) {
		to++
	}
	return to-from >= 1024
}

var (
	mentionRe = regexp.MustCompile(`^[a-z]*\d{0,2}(?:[-_./][a-z]*\d{0,2})*$`)
	maskedRe  = regexp.MustCompile(`(?i)a{6}|x{6}|0{6}`) // no key, and the zeros of a file in base64
)

// isMention: what stands behind the first characters of a key in a text about it: sk-ant-api03-..., ghp_your_token
func isMention(body string) bool {
	return mentionRe.MatchString(body) && (len(body) < 10 || isWords(body)) || maskedRe.MatchString(body[:min(len(body), 20)])
}

// longRandom: v has a piece of 16 characters or more without a word in it, or one of 20 letters and digits that is none.
func longRandom(v string) bool {
	if len(v) < 16 || maskedRe.MatchString(v[:min(len(v), 40)]) {
		return false
	}
	return readWords(v, 5).gap >= 16 || slices.ContainsFunc(strings.FieldsFunc(v, func(r rune) bool { return r > 0x7f || !isAlnum(byte(r)) }),
		func(part string) bool { return len(part) >= 20 && !isWords(part) })
}

// exactForm: back is how much of the key stands before i.
func (c *keyCutter) exactForm(i, back int, re *regexp.Regexp) {
	if i-back < c.last || back == 0 && (!c.begins(i) || c.inPicture(i)) {
		return
	}
	if m := re.FindStringIndex(c.s[i-back : min(len(c.s), i+16<<10)]); m != nil {
		c.cut(i-back, bodyEnd(c.s, i-back+m[1], len(c.s)))
	} else if to := bodyEnd(c.s, i, 4<<10); back == 0 {
		if v, end := c.unbroken(i, to, 4<<10); end > to && re.MatchString(v) { // a terminal broke it
			c.cut(i, to)
		}
	}
}

var (
	awsWholeIDRe = regexp.MustCompile(`^A[KS]IA[0-9A-Z]{16}$`)
	awsIDRe      = regexp.MustCompile(`^[0-9A-Z]{16}$`)
	awsSecretRe  = regexp.MustCompile(`(?:^|[^\w/+-])([A-Za-z0-9/+]{40})(?:[^\w/+=-]|$)`)
)

// awsKey takes the id of an AWS key, and the key itself, which can stand up to 200 bytes behind it without a name.
func (c *keyCutter) awsKey(i, end int) {
	to := end + 16
	if to > len(c.s) || !awsIDRe.MatchString(c.s[end:to]) || isWords(c.s[i:to]) || maskedRe.MatchString(c.s[i:to]) ||
		strings.Contains(c.s[i:to], "AAAA") || c.s[i:end] != "AKIA" && c.s[i:end] != "ASIA" && !c.begins(i) || c.inPicture(i) {
		return
	}
	c.cut(i, to)
	for _, m := range awsSecretRe.FindAllStringSubmatchIndex(c.s[to:min(len(c.s), to+241)], 3) {
		if v := c.s[to+m[2] : to+m[3]]; !isHex(v) && !isWords(v) {
			c.cut(to+m[2], to+m[3])
			return
		}
	}
}

func isHex(v string) bool { return strings.Trim(v, "0123456789abcdefABCDEF") == "" }

const (
	keyBlockLineMax = 1000
	keyBlockEnd     = `-----END [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----`
	// between two lines of a block: a line break (also a written-out one), a line number, the file and the number that
	// grep prints, signs of code, of a comment and of a diff
	keyBlockGap = `(?:\s|\\+[nrt]|["'+,>|│#*\\-]|//[ \t]|\d+(?:[\t:|]|→)|[\w./-]{1,100}[:-]\d+[:-])*`
)

var (
	keyBlockRe    = regexp.MustCompile(`^-----BEGIN [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----`)
	keyBlockEndRe = regexp.MustCompile(`^` + keyBlockEnd)
	keyBlockGapRe = regexp.MustCompile(`^` + keyBlockGap + `$`)
	keyBlockRowRe = regexp.MustCompile(`^` + keyBlockGap + `([A-Za-z0-9+/]{1,76}={0,2})\s*$`)
	// the last short lines with the end line, one long line, or a header
	keyBlockLineRe = regexp.MustCompile(`^` + keyBlockGap + `(?:((?:[A-Za-z0-9+/=]{1,15}` + keyBlockGap + `){0,2})(` + keyBlockEnd +
		`)|([A-Za-z0-9+/=]{16,})|[A-Za-z-]+: (?: ?[^\n\\" ]){0,200})`)
)

// keyBlock takes a private key: to its end line, else as far as the lines look like one. A first line alone is a
// mention and stays.
func (c *keyCutter) keyBlock(i, _ int) {
	m := keyBlockRe.FindStringIndex(c.s[i:min(len(c.s), i+100)])
	if m == nil {
		return
	}
	at, to := i+m[1], 0
	for {
		l := keyBlockLineRe.FindStringSubmatchIndex(c.s[at:])
		if l == nil {
			break
		}
		if l[6] >= 0 {
			to = at + l[1]
		} else if l[4] >= 0 {
			if short := c.s[at+l[2] : at+l[3]]; to > 0 || strings.ToLower(short) != short {
				to = at + l[1]
			}
			break
		}
		at += l[1]
	}
	if to > 0 {
		c.cut(i, bodyEnd(c.s, to, len(c.s)))
	}
}

// keyBlockTail takes the lines before an end line when the first line of the block is missing, as at the end of a patch.
func (c *keyCutter) keyBlockTail(i, _ int) {
	end := keyBlockEndRe.FindStringIndex(c.s[i:min(len(c.s), i+100)])
	next := c.lineStart(i)
	if end == nil || next < 0 || !keyBlockGapRe.MatchString(c.s[next:i]) {
		return
	}
	from, long := i, false
	for next > c.last {
		row := c.lineStart(next - 1)
		if row < 0 {
			break
		}
		m := keyBlockRowRe.FindStringSubmatchIndex(c.s[row:next])
		if m == nil || from < i && m[3]-m[2] < 16 || isWords(c.s[row+m[2]:row+m[3]]) { // only the last one can be short
			break
		}
		from, next, long = row+m[2], row, long || m[3]-m[2] >= 16
	}
	if long {
		c.cut(from, i+end[1])
	}
}

// lineStart is where the line that ends at end begins; -1 when no line of a block is that long, with all that can stand before it.
// Without this limit each look goes back to the start of the text, and twice the text takes four times the time.
func (c *keyCutter) lineStart(end int) int {
	from := max(c.last, end-keyBlockLineMax)
	if k := strings.LastIndexByte(c.s[from:end], '\n'); k >= 0 {
		return from + k + 1
	}
	if from > c.last {
		return -1
	}
	return from
}

// keyBlockInBase64 takes one that was put into base64 once more, as in a kubeconfig. A certificate is none.
func (c *keyCutter) keyBlockInBase64(i, end int) {
	if head, _ := base64.StdEncoding.DecodeString(c.s[i:min(len(c.s), i+64)]); bytes.Contains(head, []byte("PRIVATE KEY")) {
		c.cut(i, bodyEnd(c.s, end, len(c.s)))
	}
}

// ---- addresses and commands

// url takes the password of scheme://user:password@host, and a token in the place of the user.
func (c *keyCutter) url(_, i int) {
	if i < len(c.s) && c.s[i] == '[' { // an address in IPv6
		return
	}
	colon, slash, at := -1, false, -1
	for k := i; k < len(c.s) && k < i+600 && c.s[k] > ' ' && strings.IndexByte("\"'`<>\\", c.s[k]) < 0 && (at < 0 || !slash); k++ {
		switch c.s[k] {
		case ':':
			if colon < 0 {
				colon = k
			}
		case '/', '?', '#': // a password can have one, a port can not
			if slash = true; at >= 0 || colon < 0 || isPort(c.s[colon+1:k]) {
				k = len(c.s)
			}
		case '@':
			if at = k; strings.HasPrefix(c.s[k:], tokenPrefix) {
				return
			}
		}
	}
	if at < 0 {
		return
	}
	user := at
	if colon >= 0 {
		user = min(at, colon)
	}
	if isRandom(c.s[i:user]) {
		c.cut(i, user)
	}
	if user < at && isSecret(c.s[user+1:at], false) {
		c.cut(user+1, at)
	}
}

func isPort(v string) bool { return v != "" && len(v) < 6 && strings.Trim(v, "0123456789") == "" }

// webhook takes the path of an address that is a secret as a whole.
func (c *keyCutter) webhook(_, i int) {
	to := i
	for to < len(c.s) && to < i+600 && (isTokenChar(c.s[to]) || c.s[to] == '/' || c.s[to] == '@') && !strings.HasPrefix(c.s[to:], tokenPrefix) {
		to++
	}
	if k := strings.IndexByte(c.s[i:to], '/'); k >= 0 && longRandom(c.s[i+k:to]) {
		c.cut(i+k+1, to)
	}
}

var goAddressRe = regexp.MustCompile("(?:^|[\\s\"'`=])[\\w.-]{1,40}:([^\\s\"'`]{8,200})$")

// goAddress takes the password of user:password@tcp(host)/name, the address that Go's driver of MySQL wants.
func (c *keyCutter) goAddress(i, _ int) {
	from := max(c.last, i-250)
	if m := goAddressRe.FindStringSubmatchIndex(c.s[from:i]); m != nil && isSecret(c.s[from+m[2]:i], false) {
		c.cut(from+m[2], i)
	}
}

var (
	userRe    = regexp.MustCompile(`^((?:@@LF_SECRET:\w{8}@@|@?[^\s:"'$/@])*):`) // the : inside a placeholder ends no user
	passCmdRe = regexp.MustCompile(`(?:(?:sshpass|security add-|mysql\w*|mariadb\w*|mongo\w*|redis-cli|(?:docker|podman) login)\b[^\n;|&]* -(?:p|a |w )|` +
		`zip\b[^\n;|&]* -P |\b7z\w* [^\n;|&]*-p|ssh-keygen\b[^\n;|&]* -[NP] |ldap\w+\b[^\n;|&]* -w |openssl [^\n;|&]*-pass(?:in|out)? pass:)$`)
	// a command that reads its value from another one: echo value | command
	echoRe = regexp.MustCompile(`^(?:-[neE]{1,3}[ \t]+|["']?%s(?:\\{1,2}n)?["']?[ \t]+)*`)
	intoRe = regexp.MustCompile(`^(?:\\*["'])?[ \t]*\|([^\n;|&]{1,200})`)
	sudoRe = regexp.MustCompile(`\bsudo (?:.* )?(?:-\w*S|--stdin)\b`)
	askRe  = regexp.MustCompile(`assw|assphrase`)

	botTokenRe = regexp.MustCompile(`^[MNO][\w-]{23,27}\.[\w-]{6}\.[\w-]{27,45}`)
)

// userFlag takes the password of curl -u user:password, and a key in the place of the user.
func (c *keyCutter) userFlag(_, i int) {
	for i < len(c.s) && strings.IndexByte(" \t=", c.s[i]) >= 0 {
		i++
	}
	user := behindQuote(c.s, i)
	if m := userRe.FindStringSubmatchIndex(c.s[user:min(len(c.s), user+110)]); m != nil {
		if isRandom(c.s[user : user+m[3]]) {
			c.cut(user, user+m[3])
		}
		c.argument(i, user, user+m[1])
	}
}

// passFlag takes the one of sshpass -p password, mysql -ppassword, redis-cli -a password, openssl -passin pass:password,
// zip -P password, the Mac's keychain and a few more.
func (c *keyCutter) passFlag(i, v int) {
	if passCmdRe.MatchString(c.s[max(0, i-200):v]) {
		if strings.HasPrefix(c.s[v:], " ") {
			v++
		}
		q := behindQuote(c.s, v)
		c.argument(v, q, q)
	}
}

// argument takes the password that begins at v in the word s[i:] of a command, whose text begins at q, behind its quote.
func (c *keyCutter) argument(i, q, v int) {
	if q > i {
		if to := c.closing(i, q); to >= v {
			c.literal(pair{}, v, to)
			return
		}
	}
	c.plain(pair{}, v, shellEnds)
}

// echo takes the value of echo value | command NAME, and the password of echo password | sudo -S command.
func (c *keyCutter) echo(_, i int) {
	i += len(echoRe.FindString(c.s[i:min(len(c.s), i+40)]))
	from, to := c.word(i)
	if m := intoRe.FindStringSubmatch(c.s[to:min(len(c.s), to+250)]); m != nil {
		c.handed(m[1], from, from+len(strings.TrimSuffix(c.s[from:to], `\n`)))
	}
}

// hereText takes the value of command NAME <<< value.
func (c *keyCutter) hereText(i, v int) {
	command := c.s[max(0, i-200):i]
	for v < len(c.s) && c.s[v] == ' ' {
		v++
	}
	from, to := c.word(v)
	c.handed(command[strings.LastIndexAny(command, "\n;|&")+1:], from, to)
}

// answer takes the password that a script of expect sends when it is asked: expect "password:"; send "value\r"
func (c *keyCutter) answer(i, v int) {
	if strings.HasPrefix(c.s[v:], "-- ") {
		v += 3
	}
	asked := c.s[max(0, i-200):i]
	if q := behindQuote(c.s, v); q > v && askRe.MatchString(asked[strings.LastIndex(asked, "send ")+1:]) {
		c.plain(pair{name: "password", env: true}, q, "\"'")
	}
}

// word returns where the word at i of a command begins and ends, without its quotes.
func (c *keyCutter) word(i int) (from, to int) {
	if from = behindQuote(c.s, i); from > i {
		return from, max(from, c.closing(i, from))
	}
	return i, c.valueEnd(i, shellEnds, maxLook)
}

// handed takes s[from:to], which a command reads, when that command is sudo or has a secret name in it.
func (c *keyCutter) handed(command string, from, to int) {
	if to-from < minSecretLen {
		return
	}
	if sudoRe.MatchString(command) {
		c.literal(pair{name: "password", env: true}, from, to)
	} else if slices.ContainsFunc(strings.Fields(command), func(w string) bool { return strings.IndexByte(w, '.') < 0 && secretName(w) }) { // not token.sh
		c.literal(pair{doubt: someDoubt}, from, to)
	}
}

// cookieFlag takes the values of curl -b 'a=b; c=d'.
func (c *keyCutter) cookieFlag(_, i int) {
	to := c.valueEnd(i, shellEnds, maxLook)
	q := behindQuote(c.s, i)
	if q > i {
		to = c.closing(i, q)
	}
	if to >= q {
		c.cookies(q, to)
	}
}

func (c *keyCutter) discordToken(_, i int) {
	q := behindQuote(c.s, i)
	if m := botTokenRe.FindString(c.s[q:min(len(c.s), q+100)]); m != "" && q > i {
		c.cut(q, q+len(m))
	}
}

// bearer takes the token behind Bearer, and the password of an SQL user.
func (c *keyCutter) bearer(i, end int) {
	if c.begins(i) {
		c.value(pair{at: i}, end)
	}
}

func (c *keyCutter) basic(_, i int) {
	to := c.valueEnd(i, codeEnds, len(c.s))
	if text, _ := base64.StdEncoding.DecodeString(c.s[i:min(to, i+maxLook)]); bytes.IndexByte(text, ':') >= 0 && isSecret(c.s[i:to], false) {
		c.cut(i, to)
	}
}

// ---- values beside a name

// A pair is a secret name with what it says about the value beside it.
type pair struct {
	name   string
	low    string // the name in small letters
	at     int    // where it begins
	quoted bool   // it has quotes of its own
	env    bool   // NAME=value: words are a value too
	list   bool   // each quoted text of a call or a list can be the value
	doubt  int    // the two can stand side by side by chance
}

const (
	someDoubt = 1 // only what has a digit, a sign or a long piece without a word is a value
	muchDoubt = 2 // only what looks random is one
)

// weak is the doubt about a value that can stand beside the name by chance. The word password alone seldom has none.
func (p pair) weak() int {
	if strings.Trim(p.low, "_-") == "password" {
		return someDoubt
	}
	return muchDoubt
}

func (p pair) takes(v string) bool {
	if awsWholeIDRe.MatchString(v) { // awsKey takes it, with the key behind it
		return false
	}
	if p.doubt == muchDoubt {
		return isRandom(v)
	}
	if r := readWords(v, 3); r.known > 0 && r.gap < 12 && aboutNameRe.MatchString(p.name) { // secretName: my-cert-2024
		return false
	}
	return isSecret(v, p.env) && !strings.EqualFold(v, p.name) &&
		(p.doubt == 0 || strings.ContainsAny(v, "0123456789!@#$%^&*+/=") || readWords(v, 5).gap >= 12)
}

const (
	blanks = `(?:[ \t]|\x1b\[[0-9;]*m)*` // also the colors of a terminal
	// what Markdown and HTML put between a name and its sign, and between the sign and the value
	marks    = `(?:\*{1,3}|</\w{1,9}>)?`
	endMarks = `(?:[*_]{1,3}(?:[ \t]+|$))?(?:</?(?:b|code|em|i|kbd|p|pre|span|strong)>[ \t]*){0,3}`
)

var (
	// what stands between a name and its value: = and its kind, a colon, a comma or a bracket before a quoted text, a
	// dash of any length or an arrow, the line of a table
	signRe = regexp.MustCompile("^(\\\\*[\"'`])?\\]?" + marks + blanks + `(?:string[ \t]+)?([=!]==?|[?:.+|]{0,3}=>?|[?!]?:|%3[ADad]|\\u003[ad]|[,(|│→\x{2013}\x{2014}]|-[ \t]|` +
		`</t[dh]>\s{0,20}<td[^<>]{0,60}>|</dt>\s{0,20}<dd[^<>]{0,60}>)` + blanks + endMarks)
	// a field between a name and the value that has a name of its own: name: X, type: Y, value: Z
	fieldRe = regexp.MustCompile("^(?:[\"'`\\\\]{0,9}\\s{0,9}[:=]\\s{0,9}\\{)?[\\s,;\"'`\\\\]{0,60}([\\w-]{1,40})[\"'\\\\]{0,9}\\s{0,9}[:=]\\s{0,9}(\\\\{0,9}[\"'][^\"'\\n]{0,80}[\"']|\\[[^\\[\\]{}]{0,80}\\]|[\\w.+/:-]{1,60})?")
	// the same in a command and in a list of Apple's: --name X --type Y --value Z; <key>X</key> <string>Z</string>
	valueRe = regexp.MustCompile(`^(?:(?: --[a-z-]{1,20}(?:[ =][\w./:-]{1,60})?){0,3} -(?:-value|-body|b)[ =]|</\w+>\s{0,60}<(?:string|value)>)`)
	// <name>value</name>
	elementRe = regexp.MustCompile(`^>\s*([^<\s]+)\s*</`)
	// the password for x is value; secret access key: value; password value
	proseRe = regexp.MustCompile(`^` + marks + `(?:((?:[ \t][\w'().-]{1,20}){0,4}?[ \t](?:is|was|to|be):?)|((?:[ \t][\w'().-]{1,20}){1,3}:))?[ \t]+` + endMarks)
	// a sign that stands between two words by chance too
	weakSignRe = regexp.MustCompile(`^(?:[|│→\x{2013}\x{2014}]|-[ \t]|</(?s:.*))$`)
	// what stands before a name whose value follows without a sign
	setRe = regexp.MustCompile(`(?:^|\n|login \S+|ENV|setx|setenv|config(?:ure)? set[^\n]*)\s*$`)

	// a value in the next line, also in a patch or in a block of code
	nextLineRe = regexp.MustCompile("^(?:[|>][-+]?)?[ \\t]*\\r?\\n(?:\\+[ \\t])?[\\s-]{0,80}(?:```\\w{0,12}\\r?\\n)?")
	schemeRe   = regexp.MustCompile(`^[A-Za-z][\w-]{1,30}[ \t]+`)
	// what can stand before a quoted text: a type, a list or a call
	leadRe = regexp.MustCompile("^(?:[&*'\\w.:<>\\[\\]|? ]{1,60}[ \\t]=[ \\t]*|(?:new |await )?(?:[&\\w.:]*|\\[\\]\\w+)([(\\[{])\\s*)?" +
		"[bfruBFRU]{0,2}\\\\*(?:\"\"\"|'''|[\"'`])")
)

// name takes the word around i, which has one of nameWords in it. When it is a secret name, a value can stand beside it.
func (c *keyCutter) name(i, _ int) {
	s := c.s
	if i < c.named {
		return
	}
	from, to := i, i
	for from > c.last && i-from < 64 && isNameChar(s[from-1]) {
		from--
	}
	for to < len(s) && to-i < 64 && isNameChar(s[to]) {
		to++
	}
	c.named = to
	if from > 0 && from < i && s[from-1] == '\\' && strings.IndexByte("nrt", s[from]) >= 0 { // a written-out line break
		from++
	}
	if from == i && i > c.last && s[i]|0x20 == 'k' && s[i-1] == ' ' { // API key
		for from--; from > c.last && i-from < 24 && isTokenChar(s[from-1]); from-- {
		}
	}
	if to == len(s) || strings.IndexByte("\"'`\\] \t\r\n\x1b=!?:.+|%,(<>*\xe2", s[to]) < 0 { // no sign and no value begins like this
		return
	}
	p, ok := pairOf(s[from:to], from)
	if !ok {
		return
	}
	rest, before := s[to:min(len(s), to+300)], s[max(0, from-100):from]
	if word := strings.TrimLeft(rest, " \t"); len(word) < len(rest) && word != "" && isAlnum(word[0]) && !promising(rest, 7) {
		return
	}
	if n := fieldValue(rest); n > 0 {
		p.quoted = true
		c.value(p, to+n)
	} else if c.lines && rest[0] == '\n' && (from == 0 || s[from-1] == '\n') { // ["--password", "value"]
		if p.name[0] != '-' {
			p.doubt = p.weak()
		}
		c.value(p, to+1)
	} else if m := signRe.FindStringSubmatchIndex(rest); m != nil {
		v, sign, tight := to+m[1], rest[m[4]:m[5]], m[5] == m[1]
		bare := behindQuote(s, v) == v
		p.quoted = m[2] >= 0
		switch {
		case sign == "=" && tight && envNameRe.MatchString(p.name):
			p.env, p.doubt = p.doubt == 0 && !aboutNameRe.MatchString(p.name), 0
		case sign == ":" && p.name == "PASS": // the result of a test
			return
		case sign == "," && (bare || !p.quoted), sign == "(" && bare:
			return
		case sign == ",":
			p.doubt = max(p.doubt, someDoubt)
		case sign == "(":
			p.list, p.doubt = true, muchDoubt
			if strings.Contains(p.low, "credential") || strings.Contains(p.low, "basicauth") {
				p.doubt = someDoubt
			}
		case sign == ":" && bare && !p.quoted && (tight || p.low == "auth"), weakSignRe.MatchString(sign): // auth.go:12; auth: 1a2b3c4d Fix the login
			p.doubt = p.weak()
		}
		c.value(p, v)
	} else if strings.HasSuffix(before, "<") {
		if m := elementRe.FindStringSubmatchIndex(s[to:min(len(s), to+4<<10)]); m != nil && p.takes(s[to+m[2]:to+m[3]]) {
			c.cut(to+m[2], to+m[3])
		}
	} else if m := proseRe.FindStringSubmatchIndex(rest); m != nil && !strings.HasSuffix(before, "/") {
		v := to + m[1]
		switch {
		case !promising(rest[m[1]:], 1):
			return
		case m[2] >= 0 && (strings.Contains(p.low, "passw") || strings.HasSuffix(strings.TrimRight(rest[:m[3]], ":"), "s")): // is, was
			p.doubt = someDoubt
		case m[4] >= 0: // for x:
			p.doubt = p.weak()
		case m[2] >= 0 || p.name[0] != '-' && !setRe.MatchString(before) && (behindQuote(s, v) == v || !strings.EqualFold(p.name, "password")):
			p.doubt = muchDoubt
		}
		c.value(p, v)
	}
}

// fieldValue returns where a value begins that has a name of its own, one that stands up to four fields behind the
// secret name, or 0.
func fieldValue(rest string) int {
	if n := len(valueRe.FindString(rest)); n > 0 || !strings.Contains(rest, "alue") {
		return n
	}
	for at, fields := 0, 0; fields < 5; fields++ {
		m := fieldRe.FindStringSubmatchIndex(rest[at:])
		if m == nil {
			break
		}
		if strings.HasSuffix(strings.ToLower(rest[at+m[2]:at+m[3]]), "value") {
			if m[4] >= 0 {
				return at + m[4]
			}
			return at + m[1]
		}
		if m[4] < 0 {
			break
		}
		at += m[5]
	}
	return 0
}

// promising: can one of the next n words be a value? Most names stand in running text, and this look is quick.
func promising(s string, n int) bool {
	line, _, _ := strings.Cut(s[:min(len(s), 150)], "\n")
	for word := range strings.FieldsSeq(line) {
		if len(word) >= minSecretLen && !isWords(word) {
			return true
		}
		if n--; n == 0 {
			break
		}
	}
	return false
}

// value looks at the value that begins at v.
func (c *keyCutter) value(p pair, v int) {
	s := c.s
	if v < len(s) && strings.IndexByte("|> \t\r\n", s[v]) >= 0 {
		if m := nextLineRe.FindStringIndex(s[v:min(len(s), v+100)]); m != nil {
			v, p.doubt = v+m[1], max(p.doubt, p.weak())
		}
	}
	lead := s[v:min(len(s), v+100)]
	var m []int
	if strings.ContainsAny(lead, "\"'`") {
		m = leadRe.FindStringSubmatchIndex(lead)
	}
	if m != nil {
		if q := v + m[1]; p.quoted || !c.closesText(p.at, q) {
			if p.list = p.list || m[2] >= 0; m[2] >= 0 && s[v+m[2]] == '(' {
				if p.doubt = max(p.doubt, someDoubt); lookupRe.MatchString(s[v : v+m[2]]) {
					p.doubt = muchDoubt
				}
			}
			c.literals(p, q)
		}
		return
	}
	if c.wallet(p, v) || p.isCookie() && c.cookies(v, len(s)) {
		return
	}
	line := s[max(0, p.at-200):p.at]
	line = line[strings.LastIndexByte(line, '\n')+1:]
	ends := codeEnds
	if p.doubt < muchDoubt && !strings.ContainsAny(line, "({[\"'`<?&=;,") && s[v-1] != '>' { // the name begins its line
		ends = ""
	} else if line != "" && strings.IndexByte("?&#", line[len(line)-1]) >= 0 {
		ends = queryEnds
	} else if connectionRe.MatchString(line) {
		ends = pairEnds
	}
	c.plain(p, v+schemeLen(p, s[v:min(len(s), v+40)]), ends)
}

// The signs that end a value without quotes, beside a blank: in code and text, in an address, in a word of a command, in
// a line of a=b;c=d. When a name begins its line, only a blank ends the value.
const (
	codeEnds  = "\"'`,;)}]|<>"
	queryEnds = codeEnds + "&#"
	shellEnds = "\"'`;&|<>()"
	pairEnds  = "\"'`;"
)

var (
	connectionRe = regexp.MustCompile("(?i)(?:^|[\\s\"'`;])(?:server|host|source|user(?: ?id)?|uid|database|db|catalog|port|driver|endpoint|\\w{1,20}name)=[^,(){}]*[; ]$")
	nextNameRe   = regexp.MustCompile(`(?i)(?:key|token|secret|pass|pw|cred|auth|cookie|mnemonic|seed)\w{0,12}[:=][^=]`)
	nextPairRe   = regexp.MustCompile(`^&(?:&|amp;|[\w.%\[\]-]{1,40}=)`)
)

// plain takes the value without quotes that begins at v.
func (c *keyCutter) plain(p pair, v int, ends string) {
	end := c.valueEnd(v, ends, maxLook)
	taken := func() bool {
		text := c.s[v:end]
		code := p.doubt < muchDoubt && ends != pairEnds && isCode(text)
		if p.env && (strings.HasPrefix(c.s[end:], ")") || readWords(text, 3).gap >= 12) {
			code = false
		}
		return len(text) >= minSecretLen && !code && p.takes(text)
	}
	if taken() {
		if end == v+maxLook {
			end = c.valueEnd(v, ends, len(c.s))
		}
		c.cut(v, end)
	} else if m := nextNameRe.FindStringIndex(c.s[min(v+minSecretLen, end):end]); m != nil { // token:abc..token:def..
		if end = v + minSecretLen + m[0]; taken() {
			c.cut(v, end)
		}
	}
}

// schemeLen: the value of Authorization stands behind a word such as Bearer or token.
func schemeLen(p pair, v string) int {
	if strings.Contains(p.low, "authoriz") {
		return len(schemeRe.FindString(v))
	}
	return 0
}

// closesText: does the quote before q end the text in which the name at from stands? "NAME=" + x
func (c *keyCutter) closesText(from, q int) bool {
	quote, open := c.s[q-1], false
	line := c.s[max(0, from-1000):from]
	line = line[strings.LastIndexByte(line, '\n')+1:]
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' {
			i++
		} else if line[i] == quote && (quote != '\'' || i == 0 || i+1 == len(line) || !isLower(line[i-1]) || !isLower(line[i+1])) { // don't
			open = !open
		}
	}
	return open && c.s[q-2] != '\\'
}

// valueEnd is the end of a value without quotes that begins at v: a blank, one of ends, the next pair of an address, or
// a line break behind a backslash or written out.
func (c *keyCutter) valueEnd(v int, ends string, limit int) int {
	s, i := c.s, v
	for ; i < len(s) && i < v+limit; i++ {
		if b := s[i]; b <= ' ' || strings.IndexByte(ends, b) >= 0 || b == '&' && ends == codeEnds && nextPairRe.MatchString(s[i:min(len(s), i+50)]) ||
			b == '\\' && i+1 < len(s) && strings.IndexByte("nrtu\"'\\\r\n", s[i+1]) >= 0 || strings.HasPrefix(s[i:], tokenPrefix) {
			break
		}
	}
	for i > v && strings.IndexByte(",;)]}.:", s[i-1]) >= 0 {
		i--
	}
	return i
}

// literals looks at the quoted text that begins at q, and in a list at those behind it.
func (c *keyCutter) literals(p pair, q int) {
	s := c.s
	for {
		v := q - 1
		for v > 0 && s[v-1] == '\\' {
			v--
		}
		to := c.closing(v, q)
		if to < 0 {
			if !p.list {
				c.plain(p, q, codeEnds)
			}
			return
		}
		c.literal(p, q, to)
		next := behindQuote(s, to)
		for next < len(s) && (s[next] <= ' ' || s[next] == ',') {
			next++
		}
		if q = behindQuote(s, next); !p.list || q == next {
			return
		}
	}
}

// closing is the end of the quoted text that begins at q with the quote at v, or -1. In a text inside a text the
// quotes have backslashes: as many at the end as at v, or with that many more for each one of the text itself.
func (c *keyCutter) closing(v, q int) int {
	s, quote, level, run := c.s, c.s[q-1], q-1-v, 0
	for i := q; i < len(s) && i < q+64<<10; i++ {
		switch {
		case s[i] == '\\':
			run++
			continue
		case s[i] == quote && run >= level && (run-level)%(2*(level+1)) == 0:
			return i - level
		case s[i] == '\n' && quote != '`':
			return -1
		}
		run = 0
	}
	return -1
}

// literal looks at the text s[from:to] under a secret name.
func (c *keyCutter) literal(p pair, from, to int) {
	text := strings.TrimSpace(c.s[from:to])
	from += strings.Index(c.s[from:to], text)
	to = from + len(text)
	if len(text) < minSecretLen || c.wallet(p, from) || p.isCookie() && c.cookies(from, to) {
		return
	}
	from += schemeLen(p, text[:min(len(text), 40)])
	text = c.s[from:to]
	if (p.env && len(text) <= 64 || !strings.ContainsAny(text[:min(len(text), maxLook)], " \t\n")) && p.takes(text) {
		c.cut(from, to)
	}
}

var (
	walletRe  = regexp.MustCompile(`^([a-z]{3,8}(?: [a-z]{3,8}){11,23}) ?(?:$|[\r\n"'\x60\\])`)
	appPassRe = regexp.MustCompile(`^([a-z]{4}(?: [a-z]{4}){3})(?:$|[^\w ])`)
)

// wallet takes the 12 to 24 words that open one, and the four groups of letters that Google gives an app as its password.
func (c *keyCutter) wallet(p pair, from int) bool {
	text, m := c.s[from:min(len(c.s), from+250)], []int(nil)
	if strings.Contains(p.low, "mnemonic") || strings.Contains(p.low, "phrase") {
		m = walletRe.FindStringSubmatchIndex(text)
	} else if strings.Contains(p.low, "pass") {
		if m = appPassRe.FindStringSubmatchIndex(text); m != nil && readWords(text[:m[3]], 3).known == 16 { // four words
			m = nil
		}
	}
	if m != nil {
		c.cut(from, from+m[3])
	}
	return m != nil
}

var (
	lookupRe     = regexp.MustCompile(`(?i)(?:get|find|has|env|load|read|select|require|import|fetch|query)$`)
	cookieRe     = regexp.MustCompile(`^ *([\w.%*-]{1,200})="?([^;\s"'\\]*)"?(;?)`)
	cookieAttrRe = regexp.MustCompile(`(?i)^(?:domain|path|expires|max-age|samesite|version)$`)
)

func (p pair) isCookie() bool { return strings.HasSuffix(strings.TrimSuffix(p.low, "s"), "cookie") }

// cookies takes the values of a=b; c=d, and tells whether there are any.
func (c *keyCutter) cookies(from, to int) (any bool) {
	for more := true; more; {
		m := cookieRe.FindStringSubmatchIndex(c.s[from:min(to, from+8<<10)])
		if m == nil {
			break
		}
		name, v := c.s[from+m[2]:from+m[3]], c.s[from+m[4]:from+m[5]]
		if !cookieAttrRe.MatchString(name) && isSecret(v, false) {
			c.cut(from+m[4], from+m[5])
		}
		any = any || strings.Trim(v, "=") != ""
		more = m[7] > m[6]
		from += m[1]
	}
	c.named = max(c.named, from)
	return any
}

// ---- which names and which values

var (
	authorRe    = regexp.MustCompile(`tokeniz|author(?:[^i]|i[^zs]|$)`)
	moreNamesRe = regexp.MustCompile(`passphrase|passcode|passwort|pwd|mnemonic|seed[ _-]?phrase|requirepass|(?:store|key)pass|creds$|(?:^|[^a-z])(?:pass|pw)[^a-z]*$|` +
		`(?:` + strings.Join(keyKinds, "|") + `)[ _.-]?key`)
	keyKinds = strings.Fields(`api access account admin app application client encryption license master private secret server service shared
		signing subscription webhook`)
	camelPassRe = regexp.MustCompile(`[a-z]P(?:ass|w)$`)
	envNameRe   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	openKeyRe   = regexp.MustCompile(`(?:PUBLIC|PRIMARY|FOREIGN|CACHE|SORT|PARTITION|INDEX|ROUTING)_KEY$`)
	aboutNameRe = regexp.MustCompile(`(?i)(?:name|type|url|uri|host|port|path|file|dir|mode|provider|domain|method|header|prefix|id|arn|address|realm|scopes?|version)$`)
	sureNames   = strings.Fields(`token secret password passwd credential auth cookie`)
	otherNames  = strings.Fields(`key pass pwd pw creds mnemonic seed`)
)

// pairOf tells whether a name is secret: the names of state.md §14.3 and a few more, without author and tokenizer.
// OPENAI_KEY is one too, but not for sure.
func pairOf(name string, at int) (p pair, ok bool) {
	p = pair{name: name, low: strings.ToLower(name), at: at}
	low := p.low
	if len(name) > 128 || low == "key" || low == "keys" || strings.Contains(name, tokenPrefix) {
		return p, false
	}
	if strings.Contains(low, "author") || strings.Contains(low, "tokeniz") {
		low = authorRe.ReplaceAllString(low, "")
	}
	has := func(words []string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) })
	}
	if has(sureNames) {
		return p, true
	}
	if word, two := strings.CutSuffix(low, " key"); two { // API key, but not cache key. Text is full of them.
		return p, slices.ContainsFunc(keyKinds, func(kind string) bool { return strings.HasSuffix(word, kind) })
	}
	if has(otherNames) && (IsSecretName(low) || moreNamesRe.MatchString(low) || camelPassRe.MatchString(name)) {
		return p, true
	}
	if low == "key1" || low == "key2" { // so Azure calls the keys of a storage account
		p.doubt = muchDoubt
		return p, true
	}
	p.doubt = someDoubt
	return p, strings.HasSuffix(name, "_KEY") && envNameRe.MatchString(name) && !openKeyRe.MatchString(name)
}

func secretName(name string) bool {
	_, ok := pairOf(name, 0)
	return ok
}

var (
	numberRe   = regexp.MustCompile(`^[-+]?(?:0x[0-9a-fA-F_]{1,20}|\d[\d.,:+/_TZeE%kKMGBsx -]*)$`)
	versionRe  = regexp.MustCompile(`^[\^~>=<v]*\d+\.\d+[\w.+-]{0,60}$`)
	variableRe = regexp.MustCompile(`^(?:\$[A-Za-z_][\w:.$/\[\]>-]*$|%\w+%$|<[^<>]*>?$|\[[^\]]*\]$|\{[\w.$ ]*\}?$)|[$#][{(]|\{\{|process\.env|import\.meta|os\.environ|getenv`)
	maskRe     = regexp.MustCompile(`^.{0,11}(?:\*\*\*|\.\.\.|…|•)`)
	// also a file, a computer's name, a public address of Ethereum
	addressRe = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9+.-]*://|urn:|arn:|projects/\d+/|~/|\.\.?/|[A-Za-z]:\\|[\w.@/-]+/[\w.@-]+\.[a-z]{1,5}$|` +
		`[\w.@-]+\.(?:json|ya?ml|toml|ini|conf|cfg|env|txt|pem|key|crt|cer|p12|pfx|js|ts|go|py|sh)$|(?:[a-z0-9-]{1,63}\.){2,5}[a-z]{2,10}(?::\d{1,5})?$|0x[0-9a-fA-F]{40}$)`)
	patternRe = regexp.MustCompile(`^/?\^|^\\[uUx]|^[\[{(]\s*[\[{"'\\]|[a-zA-Z0-9]-[a-zA-Z0-9]\]|\\[dwsb]|\.\*|/\*|\(\?`)
	identRe   = regexp.MustCompile(`^[*&]*[A-Za-z_$][\w$]*[?!]?$`)
)

// isSecret: is v, beside a secret name, a value that nobody may see? wordsToo: also when it reads as words.
func isSecret(v string, wordsToo bool) bool {
	if len(v) < minSecretLen || strings.Contains(v, tokenPrefix) || strings.HasPrefix(v, "-----") || strings.Count(v, v[:1]) == len(v) {
		return false
	}
	v = v[:min(len(v), maxLook)]
	if !wordsToo && isWords(v) {
		return false
	}
	for _, re := range []*regexp.Regexp{numberRe, versionRe, variableRe, maskRe, patternRe} {
		if re.MatchString(v) {
			return false
		}
	}
	return !isPath(v)
}

// isRandom: does v look like a key without the help of a name?
func isRandom(v string) bool {
	return len(v) >= 16 && strings.ContainsAny(v, "0123456789") && strings.Trim(v, base64Chars+"-_.~") == "" &&
		readWords(v[:min(len(v), maxLook)], 5).gap >= 12 && isSecret(v, false)
}

// isPath: an address, a file, or a path whose first part is a word. One in 64 keys in base64 begins with a slash.
func isPath(v string) bool {
	if addressRe.MatchString(v) {
		return true
	}
	first, _, more := strings.Cut(strings.TrimPrefix(v, "/"), "/")
	return v[0] == '/' && (isWords(first) || len(first) < 4 && more)
}

// isCode: a call, an index, a generic type, or a.b.c.
func isCode(v string) bool {
	v = v[:min(len(v), 200)]
	named := func(part string) bool { return len(part) < 4 || readWords(part, 3).known*3 >= len(part) }
	if i := strings.IndexAny(v, "([{<"); i >= 0 && named(v[:i]) || strings.Contains(v, "=>") {
		return true
	}
	parts, words := strings.Split(v, "."), 0
	for _, part := range parts {
		if !identRe.MatchString(part) {
			return false
		}
		if named(part) {
			words++
		}
	}
	return len(parts) > 1 && (words*2 > len(parts) || !strings.ContainsAny(v, "0123456789") || secretName(parts[len(parts)-1]))
}

// ---- words

// nextLetters has for each letter those that follow it inside words: 412 of 676 pairs, counted in the source of Go and
// in the npm packages of this repository. 97 of 100 words there have no other pair, and 4 in 1000 texts of 16 random
// small letters.
var nextLetters = strings.Fields(`abcdefgijklmnprstuvwxy abcdeijlmorstuy abcdefghiklmnoprstuvy abcdefgijlmnoprstuvwy
	abcdefghijklmnopqrstuvwxyz acdefilmoprstuy aceghilmnorstu adeimnorstuy abcdefgklmnopqrstvxz aeosu adefgilnosuw
	abcdefghiklmoprstuvwy abdeilmnopstuy abcdefghijklmnoprstuvwy abcdefgijklmnoprstuvwxyz abcdeghikloprstuy lu
	abcdefghiklmnoprstuvwy acdefghiklmnopqrstuwxy abcdefghilmnoprstuwxy abcdefgilmnoprstxz aeimos adehilnors acefikpty
	abceilmnoprstwz aeioy`)

var letterPairs = func() (next [26]uint32) {
	for i, letters := range nextLetters {
		for _, l := range letters {
			next[i] |= 1 << (l - 'a')
		}
	}
	return next
}()

type reading struct {
	known, all int  // the letters and digits that stand in words, and all
	short      bool // capitals cut it into pieces of less than three
	gap        int  // the longest stretch without a word
}

// readWords reads v as words of at least shortest letters, with two digits behind them at most: next-auth, getUserById2.
func readWords(v string, shortest int) (r reading) {
	since := 0
	for i := 0; i < len(v); {
		if !isAlnum(v[i]) {
			if since++; v[i] >= 0x80 { // another script
				r.known, r.all, since = r.known+1, r.all+1, 0
			}
			i++
			continue
		}
		start, pieces := i, 0
		for i < len(v) && isAlnum(v[i]) {
			piece, word := readPiece(v, i, shortest)
			r.all += piece
			if since += piece; word {
				r.known, since = r.known+piece, 0
			}
			if since > r.gap {
				r.gap = since
			}
			i += piece
			pieces++
		}
		r.short = r.short || pieces > 2 && i-start < 3*pieces
	}
	return r
}

const wordNumbers = " 16 32 64 128 256 384 509 512 1024 2048 4096 25519 "

// readPiece returns the length of the piece of v at i, from one capital to the next, and whether it is a word.
func readPiece(v string, i, shortest int) (int, bool) {
	j := i
	for j < len(v) && isUpper(v[j]) {
		j++
	}
	if j-i > 1 && j < len(v) && isLower(v[j]) {
		j-- // the last capital begins the next word: XMLParser
	} else if j-i < 2 {
		for j < len(v) && isLower(v[j]) {
			j++
		}
	}
	letters := j
	for j < len(v) && isDigit(v[j]) {
		j++
	}
	if known := strings.Contains(wordNumbers, " "+v[letters:j]+" "); !known {
		if j > letters && j < len(v) && isAlnum(v[j]) && !(j+1 < len(v) && isUpper(v[j]) && isLower(v[j+1])) { // a1b
			for j < len(v) && isAlnum(v[j]) {
				j++
			}
			return j - i, false
		}
		if j-letters > 2 {
			return j - i, false
		}
	}
	if n := letters - i; n < shortest || n > 20 {
		return j - i, false
	}
	for k := i + 1; k < letters; k++ {
		if letterPairs[v[k-1]|0x20-'a']&(1<<(v[k]|0x20-'a')) == 0 {
			return j - i, false
		}
	}
	return j - i, true
}

func isWords(v string) bool {
	r := readWords(v, 3)
	return r.known > 0 && !r.short && r.gap < 8 && r.known*3 >= r.all*2
}

// ---- characters

const base64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="

var isBase64 = func() (t [256]bool) {
	for i := range t {
		t[i] = strings.IndexByte(base64Chars, byte(i)) >= 0
	}
	return t
}()

func isUpper(c byte) bool    { return c >= 'A' && c <= 'Z' }
func isLower(c byte) bool    { return c >= 'a' && c <= 'z' }
func isDigit(c byte) bool    { return c >= '0' && c <= '9' }
func isAlnum(c byte) bool    { return isUpper(c) || isLower(c) || isDigit(c) }
func isQuote(c byte) bool    { return c == '"' || c == '\'' || c == '`' }
func isNameChar(c byte) bool { return isTokenChar(c) || c == '.' }

// behindQuote returns the place behind a quote at i, also one with backslashes, or i.
func behindQuote(s string, i int) int {
	j := i
	for j < len(s) && s[j] == '\\' {
		j++
	}
	if j < len(s) && isQuote(s[j]) {
		return j + 1
	}
	return i
}
