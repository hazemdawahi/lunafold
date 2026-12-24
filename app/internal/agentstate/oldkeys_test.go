package agentstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every key in this file is made up while a test runs: {b36} stands for 36 random characters. So nobody who searches
// this repository for leaked keys finds one here.

var (
	keyAlphabets = map[string]string{
		"h": "0123456789abcdef",
		"d": "0123456789",
		"A": "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567",
		"l": "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz",
		"q": "bcdfghjklmnpqrstvwxz",
		"i": "abcdefghijklmnopqrstuvwxyz0123456789",
		"b": "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789",
		"u": "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_",
		"B": "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/",
		"c": "0123456789abcdefghjkmnpqrstvwxyz",
	}
	keyGapRe = regexp.MustCompile(`\{([a-zA-Z])(\d+)\}`)
)

func makeKey(r *rand.Rand, form string) string {
	return keyGapRe.ReplaceAllStringFunc(form, func(gap string) string {
		m := keyGapRe.FindStringSubmatch(gap)
		n, _ := strconv.Atoi(m[2])
		b := make([]byte, n)
		for i := range b {
			b[i] = keyAlphabets[m[1]][r.Intn(len(keyAlphabets[m[1]]))]
		}
		return string(b)
	})
}

// The forms of the makers. The ones of glued are found inside a word too.
var (
	gluedForms = strings.Fields(`sk-ant-api03-{u93}AA sk-ant-oat01-{u93}AA oat01-{u60} sk-proj-{u156} sk-or-v1-{h64} sk_live_{b99}
		rk_live_{b99} ghp_{b36} gho_{b36} ghs_{b36} github_pat_{b22}_{b59} glpat-{b40} ya29.{u100} xoxb-{d12}-{d12}-{b24}
		xoxe-1-{b140} dop_v1_{h64} lfd_{u43} lfa_{u43} fm2_{B120}= AKIA{A16} ASIA{A16} AIza{u35}`)
	otherKeyForms = strings.Fields(`sk-{b48} whsec_{B32} GOCSPX-{u28} npm_{b36} pypi-AgEIcHlwaS5vcmc{u60} hf_{l34} SG.{u22}.{u43}
		eyJ{u33}.eyJ{u60}.{u43} lfp-{c4}-{c4}-{c4}-{c4}-{c4}-{c4}-{c4} glsa_{b32}_{h8} gsk_{b52} xai-{b80} AKCp{b69} r8_{b37}
		EAAG{b120} dapi{h32} key-{h32} {h32}-us14 {d10}:AA{u33} {b14}.atlasv1.{u64} {b3}8Q~{u34} sq0atp-{u22} shpat_{h32}
		dp.pt.{b43} vcp_{b56} cfut_{b40}{h8} re_{b33} ntn_{b46} secret_{b43} ops_eyJ{B200} IQoJb3JpZ2lu{B300} LTAI{b20}
		AGE-SECRET-KEY-1{A58} figd_{u40} lin_api_{b40} dckr_pat_{u27} NRAK-{A27} PMAK-{h24}-{h34} hvs.{u90} 1//0{u99}
		A3-{A6}-{A6}-{A5}-{A5}-{A5}-{A5} v1.0-{h24}-{h146} API-{A26} 4b1d{b38} {b6}_{b29}_mmk sha256~{u43} eyJrIjoi{b80} EAAAE{u59}
		pat.{u22}.{b24}.{b20} sntrys_eyJ{b90}=_{B43} nvapi-{u64} sk_{h48} bedrock-api-key-{B200} eyJ{u40}..{u22}.{u400}.{u22}
		cio{b32} oy2{i43} sl.u.{u130} mdb_sa_sk_{u40} wandb_v1_{b77} shptka_{h32} AQVN{u36} npg_{b20} tgp_v1_{u43} tr_dev_{b20}
		{b76}+ASt{b5}Q== {b33}+ASb{b6}= {b44}AzFu{b5}Q== {b42}AzSeA{b5} {b52}JQQJ99{b26}`)
)

// keyPlaces: at the start, in the middle, at the end, in quotes, in an address, in a command, in a printed .env, behind
// line numbers and written-out line breaks.
var keyPlaces = []string{
	"%s", "%s is it", "it is %s", "take %s now", "(%s)", `"%s"`, "'%s'", "`%s`", "It is %s. And more", "a, %s, b",
	"https://example.com/v1?q=%s&page=2", "https://example.com/%s", "curl -H 'X-Thing: %s' https://example.com",
	"export THING=%s", "run --thing=%s", "A=1\nTHING=%s\nB=2\n", "    12\tTHING=%s\n    13\tB=2", "     7→%s\n", `one\n%s\ntwo`,
	`one\\n%s\\ntwo`, `{\"thing\":\"%s\"}`, `{\\\"thing\\\":\\\"%s\\\"}`, "\x1b[33m%s\x1b[0m", "- %s\r\n- x", "é%sé",
}

func TestReplaceKeysFindsEveryForm(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, form := range append(gluedForms, otherKeyForms...) {
		for _, place := range keyPlaces {
			key := makeKey(r, form)
			checkReplaced(t, fmt.Sprintf(place, key), key)
		}
	}
	for _, form := range gluedForms {
		key := makeKey(r, form)
		checkReplaced(t, "word"+key+" and more", key)
	}
	for _, text := range []string{
		"FlyV1 fm2_{B120}=", "https://hooks.slack.com/services/T{A8}/B{A8}/{b24}", "https://discord.com/api/webhooks/{d18}/{u68}",
		"https://x.webhook.office.com/webhookb2/{h8}-{h4}-{h4}-{h4}-{h12}@{h8}-{h4}-{h4}-{h4}-{h12}/IncomingWebhook/{h32}/{h8}-{h4}-{h4}-{h4}-{h12}",
		"https://acct.blob.core.windows.net/c/f?sv=2024-01-01&sig={b20}%2B{b20}%3D&se=1",
	} {
		text = makeKey(r, text)
		if out, n := ReplaceKeysText(text); n != 1 || len(out) > 90 {
			t.Errorf("%d placeholders: %s", n, out)
		}
	}
	long := base64.StdEncoding.EncodeToString([]byte(makeKey(r, "AWS:{b2000}")))
	checkReplaced(t, "Basic "+long+" and more", long)
	for _, place := range []string{"https://%s@example.com/a.git", "https://%s:x-oauth-basic@example.com/a.git", "curl -u %s: https://example.com", "curl --user\t\":%s\" x"} {
		key := makeKey(r, "{h40}")
		checkReplaced(t, fmt.Sprintf(place, key), key)
	}
}

// checkReplaced: value and nothing else has become a placeholder, in a text and in the string of a line.
func checkReplaced(t *testing.T, text, value string) {
	t.Helper()
	want := strings.Replace(text, value, SecretToken(value), 1)
	if out, n := ReplaceKeysText(text); out != want || n != 1 {
		t.Errorf("%d placeholders, not the one for %q\n in  %q\n out %q", n, value, text, out)
		return
	}
	line := append(encodeJSONString([]byte(`{"type":"user","content":[`), text), `],"n":1.50}`...)
	wantLine := append(encodeJSONString([]byte(`{"type":"user","content":[`), want), `],"n":1.50}`...)
	out, n := ReplaceKeys(line)
	if !bytes.Equal(out, wantLine) || n != 1 {
		t.Errorf("%d placeholders in a line\n in  %s\n out %s", n, line, out)
	} else if again, n := ReplaceKeys(out); n != 0 || !bytes.Equal(again, out) {
		t.Errorf("a second run changed it: %s", again)
	}
}

// The ways a value stands beside a secret name.
var namedPlaces = []string{
	// a printed .env and commands
	"API_KEY=%s", "export API_KEY=%s", `export API_KEY="%s"`, "API_KEY='%s'", "     1\tAPI_KEY=%s\n     2\tB=2", "     1→API_KEY=%s\n     2→B=2",
	"API_KEY=%s npm start", "API_KEY=%s; npm start", "docker run -e API_KEY=%s img", `echo "API_KEY=%s" >> .env`, `printf 'API_KEY=%s\n' > .env`,
	`A=1\nAPI_KEY=%s\nB=2`, `A=1\\nAPI_KEY=%s\\nB=2`, "STRIPE_KEY=%s", "DB_PASS=%s", "\x1b[32mAPI_KEY\x1b[0m=\x1b[33m%s\x1b[0m",
	"run --api-key %s", "run --password=%s", "run --password '%s'", "curl -u me:%s https://example.com", "curl --user 'me:%s' https://example.com",
	"sshpass -p '%s' ssh root@example.com", "mysql -u root -p%s app", "aws configure set aws_secret_access_key %s",
	`gh secret set API_KEY --body "%s"`, "security add-generic-password -a me -s app -w '%s'", "mysql -u root -p'%s' app", "curl -b session=%s https://example.com",
	"openssl rsa -in a.pem -passin pass:%s", "keytool -list -storepass %s", "aws ssm put-parameter --name /db/password --type SecureString --value %s",
	"aws cloudformation deploy --parameter-overrides ParameterKey=DbPassword,ParameterValue=%s", "zip -P %s out.zip a", "7z a -p%s out.7z a",
	"ssh-keygen -t ed25519 -N '%s' -f id", "ldapsearch -D cn=admin -w '%s'",
	// a command reads the value from another one
	`echo "%s" | npx wrangler secret put API_KEY`, "echo %s|gh secret set DEPLOY_TOKEN", `echo -n '%s' | docker login example.com -u me --password-stdin`,
	`printf '%%s' "%s" | vercel env add API_KEY production`, `printf '%s\n' | docker secret create db_password -`, "npx wrangler secret put API_KEY <<< '%s'",
	"echo '%s' | sudo -S apt install -y jq", `ssh me@example.com "echo '%s' | sudo -S reboot"`, `sudo -kS true <<<"%s"`,
	"expect \"password:\"\nsend \"%s\\r\"\nsend \"exit\\r\"", `expect "*?assword:*" { send -- "%s\r" }`,
	// files of settings
	"DB_PW=%s", "db_pw: %s", "Passwort: %s", "- name: API_KEY\n  type: secret\n  value: %s", "Server=db;User Id=sa;Password=%s;Encrypt=true", "host=db user=me password=%s dbname=app",
	"password: %s", "password: '%s'", "password = %s", "aws_secret_access_key = %s", "- name: API_KEY\n  value: %s", "client-secret: %s\n",
	"machine example.com login me password %s", "machine example.com\n  login me\n  password %s\n", "//registry.npmjs.org/:_authToken=%s",
	`<add key="ApiKey" value="%s"/>`, "<password>%s</password>", "<password>\n  %s\n</password>",
	"<key>API_KEY</key>\n\t<string>%s</string>", "stripe.api.key=%s", "AccountName=x;AccountKey=%s;EndpointSuffix=y",
	// code
	`password = "%s"`, `Password:   "%s",`, `const apiKey = '%s';`, `const apiKey: string = "%s"`, `var apiKey string = "%s"`, "apiKey := `%s`",
	`const API_KEY: &'static str = "%s";`, `api_key = """%s"""`, `os.environ["API_KEY"] = "%s"`, `process.env.API_KEY = '%s'`, `'password' => '%s',`,
	`config.set('api_key', '%s')`, `define('DB_PASSWORD', '%s');`, `tokens = ["a", "%s"]`, `secret := []byte("%s")`, `encryptionKey: '%s'`,
	"CREATE USER me WITH PASSWORD '%s';", "CREATE USER me IDENTIFIED BY '%s';", "+  apiKey: '%s',\n-  apiKey: '',",
	`req.SetBasicAuth("admin", "%s")`, `new NetworkCredential("admin", "%s")`, `sql.Open("mysql", "app:%s@tcp(10.0.0.5:3306)/shop")`,
	// JSON inside a text
	`{"password": "%s"}`, `{\"password\":\"%s\"}`, `\\\"password\\\": \\\"%s\\\"`, `{"name":"API_KEY","value":"%s"}`, `{"args":["--password","%s"]}`,
	"\"Name\": \"/db/password\",\n  \"Type\": \"SecureString\",\n  \"Value\": \"%s\",\n  \"Version\": 3", `{'Name': 'password', 'Tier': 'Standard', 'Value': '%s'}`,
	"\"db_password\": {\n    \"sensitive\": true,\n    \"type\": \"string\",\n    \"value\": \"%s\"\n  }", `{"OutputKey": "DbPassword", "OutputValue": "%s"}`,
	// headers and addresses
	"Authorization: Bearer %s", `-H "Authorization: Bearer %s"`, "Authorization: token %s", "authorization: %s\r\n", "X-Api-Key: %s", `Bearer %s`,
	"Cookie: a=1; session=%s; b=2", "Set-Cookie: session=%s; Path=/; HttpOnly", "curl -b 'session=%s' https://example.com",
	"postgres://me:%s@db.example.com:5432/app", "redis://:%s@example.com", "https://example.com/a?token=%s", "https://example.com/a?b=1&api_key=%s&c=2",
	// prose
	"API key: %s", "Your API key is %s.", "my password is: %s", "Secret access key: %s", "set the password to %s", "Password → %s", "Password - %s", "Password \u2014 `%s`",
	// Markdown and HTML
	"**Password:** %s", "- **API key:** `%s`", "**Client secret**: %s", "*Password:* `%s`", "__Password:__ %s", "| Password | `%s` |", "| **Password** | %s |",
	"<b>Password:</b> %s", "<strong>API key</strong>: <code>%s</code>", "<tr><td>Password</td><td>%s</td></tr>",
}

func TestReplaceKeysFindsNamedValues(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for _, value := range []string{"{h32}", "{b7}4{b16}", "{i8}-{h4}-{h12}7", "{b4}!7{b8}", "{b30}8{b8}"} {
		for _, place := range namedPlaces {
			key := makeKey(r, value)
			checkReplaced(t, fmt.Sprintf(place, key), key)
		}
	}
	for _, place := range []string{
		`{"password":"%s"}`, `{"env":{"STRIPE_KEY":"%s"}}`, `{"tokens":["a","%s"]}`, `{"headers":{"Authorization":"Bearer %s"}}`,
		`{"headers":{"cookie":"a=1; b=%s"}}`, `[{"name":"API_KEY","value":"%s"}]`, `{"token" : "%s\n"}`, `{"client-key-data":"%s"}`,
		// the name in another field, or in the string before it
		`{"Parameter":{"Name":"/db/password","Type":"SecureString","Value":"%s","Version":3}}`, `{"db_password":{"sensitive":true,"type":"string","value":"%s"}}`,
		`[{"OutputKey":"DbPassword","OutputValue":"%s"}]`, `{"element":"Password field","ref":"e12","text":"%s"}`, `{"selector":"#password","value":"%s"}`,
		`{"fields":[{"name":"Password","type":"textbox","ref":"e5","value":"%s"}]}`, `{"args":["--password","%s"]}`, `{"lines":["+password:","+  %s"]}`,
	} {
		key := makeKey(r, "{b4}!7{b20}")
		in := fmt.Sprintf(place, key)
		if out, n := ReplaceKeys([]byte(in)); string(out) != strings.Replace(in, key, SecretToken(key), 1) || n != 1 {
			t.Errorf("%d placeholders\n in  %s\n out %s", n, in, out)
		}
	}
	words := strings.Repeat("river stone ", 6) + "lamp" // they open a wallet
	for _, place := range []string{"MNEMONIC=%s\nB=2", `MNEMONIC="%s"`, `mnemonic: '%s',`, "seed_phrase: %s", `{\"mnemonic\":\"%s\"}`} {
		checkReplaced(t, fmt.Sprintf(place, words), words)
	}
	// words are a value in an env file only
	for text, want := range map[string]int{
		"DB_PASSWORD=letmeinplease": 1, `DB_PASSWORD="correct horse battery"`: 1, `DB_PASSWORD=pa"ss&word;x|y`: 1,
		`HELP_TOKEN="that is a token from a program which nobody can use any more, so look for another one"`: 0,
		"db_password: letmeinplease": 0, "TOKEN_TYPE=bearer-token": 0, "password=letmein": 0,
	} {
		if out, n := ReplaceKeysText(text); n != want || n == 1 && !strings.HasSuffix(strings.Trim(out, `"`), "@@") {
			t.Errorf("%q became %q", text, out)
		}
	}
}

// An AWS key has no name in many outputs: the id shows where it stands.
func TestReplaceKeysFindsTheKeyBesideAnAWSID(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for _, place := range []string{
		"%s:%s", "%s\t%s\t2026-01-02", "id %s\nsecret\n%s\n", `("%s", "%s")`, "%s " + strings.Repeat("x ", 90) + "%s", "AWS_ACCESS_KEY_ID=%s\n%s\n",
		`new BasicAWSCredentials("%s", "%s");`, "Aws::Credentials.new('%s', '%s')", `credentials.NewStaticCredentials("%s", "%s", "")`,
	} {
		id, key := makeKey(r, "AKIA{A16}"), makeKey(r, "{B39}k")
		text := fmt.Sprintf(place, id, key)
		if out, n := ReplaceKeysText(text); out != fmt.Sprintf(place, SecretToken(id), SecretToken(key)) || n != 2 {
			t.Errorf("%q became %q", text, out)
		}
	}
	for _, place := range []string{`{"id":"%s","type":"x","sk":"%s"}`, `{"args":["%s","%s"]}`} {
		id, key := makeKey(r, "AKIA{A16}"), makeKey(r, "{B39}k")
		if out, n := ReplaceKeys([]byte(fmt.Sprintf(place, id, key))); string(out) != fmt.Sprintf(place, SecretToken(id), SecretToken(key)) || n != 2 {
			t.Errorf("%s became %s", place, out)
		}
	}
	hash := makeKey(r, "{h40}")
	if out, n := ReplaceKeysText(makeKey(r, "AKIA{A16} in ") + hash); n != 1 || !strings.HasSuffix(out, hash) {
		t.Errorf("a git hash behind an id: %s", out)
	}
}

func TestReplaceKeysFindsPrivateKeys(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	for _, kind := range []string{"RSA PRIVATE KEY", "PRIVATE KEY", "OPENSSH PRIVATE KEY", "ENCRYPTED PRIVATE KEY", "PGP PRIVATE KEY BLOCK"} {
		lines := []string{"-----BEGIN " + kind + "-----"}
		if kind == "PGP PRIVATE KEY BLOCK" {
			lines = append(lines, "Version: GnuPG v2", "")
		}
		if kind == "RSA PRIVATE KEY" {
			lines = append(lines, "Proc-Type: 4,ENCRYPTED", "DEK-Info: AES-128-CBC,"+makeKey(r, "{h32}"), "")
		}
		for range 12 {
			lines = append(lines, makeKey(r, "{B64}"))
		}
		lines = append(lines, makeKey(r, "{B9}k=="), "-----END "+kind+"-----")
		for _, gap := range []string{"\n", "\r\n", `\n`, `\\n`, "\n    ", "\n     7\t", "\n     7→", "\n> ", "\n+", "\" +\n  \"", `", "`, " ", "\n# ", "\n// ", "\n│ ", "\na/b.pem-12-"} {
			block := strings.Join(lines, gap)
			for _, place := range []string{"%s", "%s\nmore", "PRIVATE_KEY=\"%s\"\nB=2", "privateKey: '%s'", "the file:\n%s\nis it"} {
				checkReplaced(t, fmt.Sprintf(place, block), block)
			}
			// cut off in the middle
			cut := strings.Join(lines[:len(lines)-2], gap)
			checkReplaced(t, cut+"\n[more lines]", cut)
			if strings.HasPrefix(gap, "\n") { // only the end
				cut = strings.Join(lines[len(lines)-4:], gap)
				checkReplaced(t, "the end:"+gap+cut+"\nB=2", cut)
			}
		}
	}
	twice := makeKey(r, "LS0tLS1CRUdJTiBPUEVOU1NIIFBSSVZBVEUgS0VZLS0tLS0K{B600}==") // OPENSSH PRIVATE KEY
	checkReplaced(t, "tls.key: "+twice+"\n", twice)
	for _, s := range []string{
		"-----BEGIN PRIVATE KEY-----", "a file that begins with -----BEGIN RSA PRIVATE KEY----- is a key", "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----",
		makeKey(r, "-----BEGIN CERTIFICATE-----\n{B64}\n{B20}==\n-----END CERTIFICATE-----"), makeKey(r, "crt: LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCk{B70}"),
	} {
		checkStays(t, s)
	}
}

// The line of an edit has a file as one text and as the lines of a patch. Every line of the patch keeps its place and its
// sign, and a hunk that shows only the middle of a key has none of it either.
func TestReplaceKeysFindsAKeyInAPatch(t *testing.T) {
	r := rand.New(rand.NewSource(15))
	key := []string{"-----BEGIN RSA PRIVATE KEY-----"}
	for range 12 {
		key = append(key, makeKey(r, "{B64}"))
	}
	key = append(key, "-----END RSA PRIVATE KEY-----")
	file := append([]string{"# keys"}, key...)
	patch := func(lines []string, sign string) []string {
		out := []string{" # keys"}
		for _, l := range lines {
			out = append(out, sign+l)
		}
		return out
	}
	hunk := func(lines []string) map[string]any { return map[string]any{"oldStart": 1, "lines": lines} }
	for sign, edit := range map[string]map[string]any{
		"+": {"structuredPatch": []any{hunk(patch(key, "+"))}, "newString": strings.Join(file, "\n")},
		"-": {"structuredPatch": []any{hunk(patch(key, "-"))}},
		" ": {"structuredPatch": []any{hunk(patch(key[4:8], " "))}, "originalFile": strings.Join(file, "\n")},
	} {
		line, _ := json.Marshal(map[string]any{"type": "user", "toolUseResult": edit})
		out, n := ReplaceKeys(line)
		checkShape(t, line, out)
		for _, l := range key[1:13] {
			checkGone(t, string(out), l)
		}
		var got struct {
			ToolUseResult struct{ StructuredPatch []struct{ Lines []string } }
		}
		if err := json.Unmarshal(out, &got); err != nil || n == 0 {
			t.Fatalf("%q: %d placeholders, %v", sign, n, err)
		}
		for i, l := range got.ToolUseResult.StructuredPatch[0].Lines {
			if i == 0 && l != " # keys" || i > 0 && (len(l) != 1+len(SecretToken("x")) || !strings.HasPrefix(l, sign+"@@LF_SECRET:")) {
				t.Errorf("%q: line %d is %q", sign, i, l)
			}
		}
	}
}

// A value that went once goes from the whole line, also where nothing tells what it is. An id stays.
func TestReplaceKeysTakesAKnownValueEverywhere(t *testing.T) {
	r := rand.New(rand.NewSource(16))
	key := makeKey(r, "{b20}7")
	in := `{"sessionId":"` + key + `","a":"it said ` + key + ` here","b":{"password":"` + key + `"},"c":["x` + key + `y"]}`
	want := strings.ReplaceAll(in, key, SecretToken(key))
	want = strings.Replace(want, SecretToken(key), key, 1)
	if out, n := ReplaceKeys([]byte(in)); string(out) != want || n != 3 {
		t.Errorf("%d placeholders\n in  %s\n out %s", n, in, out)
	}
	if out, n := ReplaceKeysText("it said " + key + "\nAPI_KEY=" + key); strings.Contains(out, key) || n != 2 {
		t.Errorf("%d placeholders in %s", n, out)
	}
	// a line that shows only the beginning of a key does not save its end elsewhere
	long := key + makeKey(r, "{b20}")
	if out, n := ReplaceKeysText("API_KEY=" + key + "\nAPI_KEY=" + long + "\nit said " + long); strings.Contains(out, long[len(key):]) || n != 3 {
		t.Errorf("%d placeholders in %s", n, out)
	}
}

// A password in quotes goes to its closing quote, and in a=b;c=d to the semicolon, whatever signs it has.
func TestReplaceKeysTakesAPasswordWithSigns(t *testing.T) {
	r := rand.New(rand.NewSource(17))
	for _, sign := range strings.Split("#,&,&x=,),(,|,<,>,!,$,%,^,*,@,:,?,/,+,=,~,{,},[,]", ",") {
		for _, place := range []string{
			"sshpass -p '%s' ssh root@example.com", "mysql -u root -p'%s' app", "curl -u 'me:%s' https://example.com", `password = "%s"`, `{"password":"%s"}`,
			"Server=db;User Id=sa;Password=%s;Encrypt=true", "**Password:** `%s`", "DB_PASSWORD=%s",
		} {
			value := makeKey(r, "{b2}"+sign+"{b7}7{b3}"+sign+"{b3}")
			if strings.HasPrefix(place, "DB_") {
				value = makeKey(r, "{b7}7{b3}"+sign+"{b3}")
			}
			checkReplaced(t, fmt.Sprintf(place, value), value)
		}
	}
	key := makeKey(r, "{q4} {q4} {q4} {q4}") // Google's password for an app
	checkReplaced(t, "app password: "+key+"\n", key)
	checkReplaced(t, `auth: { user: "me@example.com", pass: "`+key+`" }`, key)
}

func checkStays(t *testing.T, text string) {
	t.Helper()
	if out, n := ReplaceKeysText(text); out != text || n != 0 {
		t.Errorf("%q became %q", text, out)
	}
	line := encodeJSONString([]byte(`{"content":`), text)
	line = append(line, '}')
	if out, n := ReplaceKeys(line); n != 0 || &out[0] != &line[0] || len(out) != len(line) {
		t.Errorf("%s became %s, or a copy", line, out)
	}
}

func TestReplaceKeysLeavesNearMisses(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	for _, text := range strings.Split(`task-x
task-0192837465abcdef0123
disk-usage and risk-assessment-for-the-next-quarter
<div class="sk-chase"><div class="sk-chase-dot sk-folding-cube"></div></div>
npm_config_registry npm_lifecycle_event npm_package_json hf_hub_download(repo_id) hf_transfer
the pypi-publish action, secret_manager_client, re_compile_pattern, fw_download_firmware_now
commit {h40} and {h7}
HEAD is now at {h9} Fix the token count
{h8}-{h4}-4{h3}-a{h3}-{h12}
"integrity": "sha512-{B86}=="
sha256:{h64}
go.sum h1:{B43}=
index {h10}..{h10} 100644
Author: Jane Doe <jane@example.com>
author_association: CONTRIBUTOR, authored-by: somebody2000
:authority: example.com:8443
tokenizer: cl100k_base, tokenize_text_2024
password: string; password?: string | undefined
{ "password": "string", "token": "", "secret": null, "auth": true }
token: 12345678, tokens: 1,234,567, max_tokens=4096000, token_count: 12k/200k
password=short1
password: ********
apiKey: "xxxxxxxxxxxxxxxx", token: <your-token-here>, secret: [REDACTED], key: sk-ant-***
API_KEY=$API_KEY SECRET=${SECRET:-none} TOKEN=$(cat token.txt) PASSWORD=%PASSWORD%
API_KEY=
password = "{{ vault_password_2 }}"
const apiKey = process.env.API_KEY!; const token = import.meta.env.VITE_TOKEN2
cfg.Token = opts.Token; token := cfg.Tokens[0]; secret = await getSecret(name2); apiKey: z.string().min(16)
token = response.data.access_token2;
exports.id_pkcs15Token = exports.id_pkcs15KeyToken
"ANTHROPIC_API_KEY=" + serverKey2, "TOKEN="+token2
type Props = { onNewToken?: QuicSession["onnewtoken"] }
SSH_AUTH_SOCK=/private/tmp/com.apple.launchd.{b10}/Listeners
secret: /run/secrets/db_password_2, credentials: ~/.aws/credentials, passwd: ./dir2/passwd.txt, auth: e2e/lib/x2y.ts
PASSWORD_FILE=@@LF_HOME@@/dir2/secret.txt
token: https://example.com/oauth/token2, "auth_uri": "https://accounts.example.com/o/oauth2/auth"
auth.go:12: undefined: tokenSource2, auth_test.go:120:15
secret = randomUUID(); token.tagID = getTagID(token.tagName2); nextToken = this.locateNextToken(this.position2)
NL80211_ATTR_KEY = C.NL80211_ATTR_KEY, export const OTHER_KEY = address.keys.p256dh;
npm_config_cache=/home/me/.npm HOME=/home/me npm_config_prefix="$1" npm install -g x
lastToken === 102/*f*/ && token !== 125; createToken('PRERELEASEIDENTIFIERLOOSE', 'x')
--- PASS: TestTokenRefresh2 (0.00s)
curl -u user:$PASS https://example.com; docker run -u 1000:1000 img
https://example.com:8443/path@2x.png http://localhost:5173/@vite/client http://[::1]:5173/@vite/client
https://user@example.com/repo.git git@example.com:org/repo.git ssh://git@example.com/repo
postgres://postgres:postgres@localhost:5432/postgres
Set-Cookie: theme=dark; Path=/; Domain=.example.com; Expires=Wed, 21 Oct 2026 07:28:00 GMT; Max-Age=31536000
Authorization: Bearer <token>, Authorization: Bearer $TOKEN, "Bearer " + token2, a bearer token
a basic JavaScript tutorial, basic knowledge
keys start with sk-ant-api03-..., ghp_ or github_pat_, AKIA and xoxb-your-token, ghp_xxxxxxxxxxxxxxxxxxxx
![a picture](data:image/png;base64,{b900}AIza{b1200}1//0{B900}==)
a cache key 5d41402abc4b2a76b9719d911017c592, the key idempotency-key-000000000002
eyJ is how a token begins: eyJhbGciOi...
the token was acquired, password hashing, credentials provider, authentication-required
Cookies are required. Token expired. Secret not found.
SECRET_ARN=arn:aws:secretsmanager:eu-west-1:{d12}:secret:prod/db-{b6}
secret_name = "projects/{d12}/secrets/db", secretName: my-tls-cert-2024, tokenAddress: '0x{h40}'
GOOGLE_APPLICATION_CREDENTIALS=gcp-sa-prod1.json
AUTH0_DOMAIN=dev-abc123xy.us.auth0.com
auth: 7fd96c19 Put switching first
curl -u @@LF_SECRET:1a2b3c4d@@ https://api.example.com; docker run -u @@LF_SECRET:1a2b3c4d@@ x; http --user=@@LF_SECRET:1a2b3c4d@@ x
**Password:** required, **Token**: see *docs/tokens.md*, | password | varchar(255) | - password - the hash
openssl pkey -provparam ml-dsa.output_formats2=seed-only -in key.pem
echo "$API_KEY" | npx wrangler secret put API_KEY; cat key2.txt | gh secret set DEPLOY_KEY; echo "$PW" | sudo -S ls; sudo -S ls <<< "$PASS2"
echo password | sudo -S ls; expect "password:"; send "password\r"; send "$pw2word\r"
echo '{"id":2}' | jq .access_token; echo "2 tests ran" | grep -v token; echo release-2024 | xargs ./token.sh; echo "{b20}7" | sudo tee a.txt
echo "{b20}7" | sha256sum; printf '%s' "{b20}7" | wc -c; cat <<< "{b20}7"; send "{b20}7" to the server; unzip -p {b20}7.zip a.txt
pass: this must have some more
-----END PRIVATE KEY-----
@@LF_SECRET:1a2b3c4d@@ and @@LF_ESC@@SECRET:1a2b3c4d@@
API_KEY=@@LF_SECRET:1a2b3c4d@@ "password": "@@LF_SECRET:1a2b3c4d@@" https://me:@@LF_SECRET:1a2b3c4d@@@example.com`, "\n") {
		checkStays(t, makeKey(r, text))
	}
}

func TestReplaceKeysLeavesSignedAndEncrypted(t *testing.T) {
	r := rand.New(rand.NewSource(6))
	key := makeKey(r, "ghp_{b36}")
	picture := makeKey(r, "{B900}AKIA{A16}{B900}")
	for _, line := range []string{
		`{"content":[{"type":"thinking","thinking":"a","signature":"x ` + key + ` y"},{"thoughtSignature":"` + key + `"}]}`,
		`{"type":"reasoning","encrypted_content":"` + key + `","encrypted_index":"` + key + `"}`,
		`{"type":"redacted_thinking","data":"` + key + `"}`, `{"data":"` + key + `","type":"redacted_thinking"}`,
		`{"source":{"type":"base64","media_type":"image/png","data":"` + picture + `"}}`,
	} {
		if out, n := ReplaceKeys([]byte(line)); n != 0 || string(out) != line {
			t.Errorf("%d placeholders in %.200s", n, line)
		}
	}
	for line, want := range map[string]int{
		`{"type":"text","data":"` + key + `"}`:                                              1, // no redacted block
		`{"apiKey":"` + strings.Repeat("aB3dE5fG7h", 200) + `"}`:                            1, // long and nothing but base64, under a secret name
		`{"tls.key":"LS0tLS1CRUdJTiBQUklWQVRFIEtFWS0tLS0tCk` + makeKey(r, "{B1200}") + `"}`: 1,
		`{"type":"thinking","thinking":"it is ` + key + `","signature":"abc"}`:              1,
	} {
		if out, n := ReplaceKeys([]byte(line)); n != want || !json.Valid(out) {
			t.Errorf("%d placeholders in %.200s", n, line)
		}
	}
}

func TestReplaceKeysKeepsTheLine(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	a, b := makeKey(r, "ghp_{b36}"), makeKey(r, "{b8}7{b16}")
	in := ` {"b": [1, -2.50e3, true, null, "` + a + `\u0022\ud83d\ude00\ud800/"], "a" : {"password":"` + b + `", "n":"\u00e9"}, "` + a + `": {}, "b":"\/x"} `
	want := ` {"b": [1, -2.50e3, true, null, "` + SecretToken(a) + `\"😀\ud800/"], "a" : {"password":"` + SecretToken(b) + `", "n":"\u00e9"}, "` + SecretToken(a) + `": {}, "b":"\/x"} `
	if out, n := ReplaceKeys([]byte(in)); string(out) != want || n != 3 {
		t.Errorf("%d placeholders\n in   %s\n out  %s\n want %s", n, in, out, want)
	}
	// not JSON, and JSON only without the key
	for in, want := range map[string]string{
		`{"content":"` + a:           `{"content":"` + SecretToken(a),
		`{"password":"\q` + b + `"}`: `{"password":"` + SecretToken(`\q`+b) + `"}`,
		"\xff " + a:                  "\xff " + SecretToken(a),
	} {
		if out, n := ReplaceKeys([]byte(in)); string(out) != want || n != 1 {
			t.Errorf("%d placeholders\n in  %s\n out %s", n, in, out)
		}
	}
	for _, in := range []string{"", "{", "\xff", `{"a":1}`, "null", "plain text"} {
		line := []byte(in)
		if out, n := ReplaceKeys(line); n != 0 || len(out) != len(line) || len(line) > 0 && &out[0] != &line[0] {
			t.Errorf("%q became %q, or a copy", in, out)
		}
	}
}

// A text goes through the Tokenizer first: what that one has put into it stays, and only the other key goes.
func TestReplaceKeysAfterTheTokenizer(t *testing.T) {
	r := rand.New(rand.NewSource(14))
	own, other := makeKey(r, "{b30}7"), makeKey(r, "{b30}8")
	tok := newTestTokenizer(t, own)
	text := "cd /Users/sam/Projects/app && OWN_TOKEN=" + own + " OTHER_TOKEN=" + other + " run --secret @@LF_SECRET:1a2b3c4d@@ --token /Users/sam/key2"
	line := tok.TokenizeLine(append(encodeJSONString([]byte(`{"content":`), text), '}'))
	want := strings.Replace(string(line), other, SecretToken(other), 1)
	if out, n := ReplaceKeys(line); n != 1 || string(out) != want || !strings.Contains(want, "="+SecretToken(own)) {
		t.Errorf("%d placeholders\n in   %s\n out  %s\n want %s", n, line, out, want)
	}
	const file = "sessions/s/dir/tool-results/a.txt"
	data, err := tok.TokenizeFile(file, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out, n := ReplaceKeysText(string(data))
	back, err := tok.DetokenizeFile(file, []byte(out))
	if want := strings.Replace(text, other, SecretToken(other), 1); err != nil || n != 1 || string(back) != want {
		t.Errorf("%d placeholders, %v\n out  %s\n want %s", n, err, back, want)
	}
}

// A terminal breaks a long value: the next line is part of it, when it is one more piece of the same kind.
func TestReplaceKeysFollowsAWrappedValue(t *testing.T) {
	r := rand.New(rand.NewSource(8))
	key := makeKey(r, "sk-ant-api03-{b140}")
	text := "ANTHROPIC_API_KEY=" + key[:62] + "\n" + key[62:142] + "\n" + key[142:]
	if out, n := ReplaceKeysText(text + "\nnext line"); out != "ANTHROPIC_API_KEY="+SecretToken(key)+"\nnext line" || n != 1 {
		t.Errorf("%d placeholders: %s", n, out)
	}
	// other breaks, and a JWT, which nothing but its two dots shows
	jwt := makeKey(r, "eyJ{b33}.eyJ{b117}.{u43}")
	for _, gap := range []string{"\n", "\r\n", "\n    ", " │\n│ ", "\\\n", "\n> ", "\x1b[0m\n\x1b[33m"} {
		for _, width := range []int{60, 76, 80, 120} {
			var lines []string
			for rest := jwt; rest != ""; rest = rest[min(width, len(rest)):] {
				lines = append(lines, rest[:min(width, len(rest))])
			}
			for _, name := range []string{"", "TOKEN="} {
				text := name + strings.Join(lines, gap) + "\nnext line"
				if out, n := ReplaceKeysText(text); out != name+SecretToken(jwt)+"\nnext line" || n != 1 {
					t.Errorf("%d placeholders\n in  %q\n out %q", n, text, out)
				}
			}
		}
	}
	key = makeKey(r, "sk-ant-api03-{b40}")
	checkReplaced(t, "ANTHROPIC_API_KEY="+key+"\nregistry\n", key)
	checkReplaced(t, "ANTHROPIC_API_KEY="+key+"\nPORT=3000\n", key)
}

// What the detectors of the redactor still find in a result has to read as words, or to be a mention.
func TestReplaceKeysLeavesOnlyWordsToTheDetectors(t *testing.T) {
	r := rand.New(rand.NewSource(9))
	for range 3000 {
		var b strings.Builder
		for n := r.Intn(8); n >= 0; n-- {
			switch r.Intn(4) {
			case 0:
				fmt.Fprintf(&b, keyPlaces[r.Intn(len(keyPlaces))], makeKey(r, append(gluedForms, otherKeyForms...)[r.Intn(len(gluedForms)+len(otherKeyForms))]))
			case 1:
				fmt.Fprintf(&b, namedPlaces[r.Intn(len(namedPlaces))], makeKey(r, "{b30}8"))
			default:
				b.WriteString([]string{"sk-chase", "npm_config_registry", "some words", "x=1", "{", "\"", "://", "\\", "hf_hub_download"}[r.Intn(9)])
			}
			b.WriteString([]string{" ", "\n", ", ", "\t"}[r.Intn(4)])
		}
		out, _ := ReplaceKeysText(b.String())
		for from := 0; ; {
			start, end, name := findSecret(out, from)
			if start < 0 {
				break
			}
			if v := out[start:end]; longRandom(v) {
				t.Fatalf("%s is left: %q\n in  %q\n out %q", name, v, b.String(), out)
			}
			from = end
		}
	}
}

// A random value reads as words now and then, and then it stays in code and in prose. This is how often.
func TestReplaceKeysSeldomTakesAKeyForWords(t *testing.T) {
	r := rand.New(rand.NewSource(10))
	for form, most := range map[string]float64{"{b10}": 0.9, "{b16}": 0.25, "{b24}": 0.1, "{b32}": 0.02, "{h32}": 0.01, "{i16}": 0.05, "{u43}": 0.01} {
		words := 0
		for range 20000 {
			if isWords(makeKey(r, form)) {
				words++
			}
		}
		if share := float64(words) / 200; share > most {
			t.Errorf("%.2f %% of %s read as words, more than %.2f %%", share, form, most)
		}
	}
}

// Twice the text takes twice the time, also in the texts where each place looks like the start of a key.
func TestReplaceKeysTakesTimeInAStraightLine(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	keys := func(n int) string { // 20,000 keys in 4 MB
		var b strings.Builder
		for range n {
			fmt.Fprintf(&b, "%s %s\n", strings.Repeat("some words ", 14), makeKey(r, "ghp_{b36}"))
		}
		return b.String()
	}
	took := func(s string, times int) time.Duration {
		start := time.Now()
		for range times {
			ReplaceKeysText(s)
		}
		return time.Since(start)
	}
	// 8 times the small text against the large one, which has 8 times as much: both take equally long, so a busy machine that
	// stands still now and then does so in both. A square would take 8 times as long. The best of ten tries counts.
	check := func(name, small, large string) {
		a, b := time.Hour, time.Hour
		for range 10 {
			if a, b = min(a, took(small, 8)), min(b, took(large, 1)); b <= 3*a+20*time.Millisecond {
				return
			}
		}
		t.Errorf("%s: %v for 8 times %d bytes, %v for %d", name, a, len(small), b, len(large))
	}
	check("20,000 keys", keys(2500), keys(20000))
	for _, piece := range []string{
		"eyJ", "ghp_", "rdme_", "sk-ant-", "AKIA", "LS0tLS1CRUdJTi", "-----BEGIN PRIVATE KEY-----", "-----BEGIN PRIVATE KEY-----\na: b\n", "://", "://a:b/",
		"cookie: ", "cookie: a=1; ", "secret=\"", "secret=`", "secret: '", `tokens=["a",`, "password is ", "password=", "token ", "/api/webhooks/", " -u", "bearer ",
		"echo \"", "echo a1b2c3d4 | token ", "<<<", "password: send \"", "zip -P ",
		strings.Repeat("k3y", 20) + "\n", makeKey(r, "token:{b16}"), makeKey(r, "mnemonic:{b16}"), "-----END ", "-----END PRIVATE KEY-----", makeKey(r, "{B64}\n-----END PRIVATE KEY-----\n"),
	} {
		check(piece, strings.Repeat(piece, 8<<10/len(piece)), strings.Repeat(piece, 64<<10/len(piece)))
	}
}

// Valid JSON stays valid, a second run changes nothing, and a key is gone wherever it stood.
func FuzzReplaceKeys(f *testing.F) {
	r := rand.New(rand.NewSource(12))
	for i, place := range append(keyPlaces, namedPlaces...) {
		before, after, _ := strings.Cut(place, "%s")
		f.Add(before, after, uint8(i))
	}
	f.Add("@@LF_ESC@@SECRET:1a2b3c4d@@ -----BEGIN PRIVATE KEY-----\n", "\nAuthorization: Basic dXNlcjpwYXNz", uint8(3))
	f.Add(`{"password":"\q`, `","value":"\ud800"}`, uint8(7))
	keys := make([]string, 0, 64)
	for _, form := range strings.Fields(`sk-ant-api03-{u93}AA ghp_{b56} lfd_{b43}{u10} sk-{b48} npm_{b46} hf_{l44} eyJ{u33}.eyJ{u60}.{u43}`) {
		keys = append(keys, makeKey(r, form))
	}
	f.Fuzz(func(t *testing.T, before, after string, pick uint8) {
		k := int(pick) % len(keys)
		if k > 2 {
			before += " " // the others need a boundary
		}
		text := before + keys[k] + after
		out, n := ReplaceKeysText(text)
		checkGone(t, out, keys[k])
		if again, more := ReplaceKeysText(out); more != 0 || again != out {
			t.Fatalf("a second run changed the text\n in    %q\n out   %q\n again %q", text, out, again)
		}
		if n == 0 {
			t.Fatalf("no placeholder in %q", text)
		}

		line, _ := json.Marshal(map[string]any{"content": text, before: []any{1.5, true, after}, "password": after, after: nil})
		got, n := ReplaceKeys(line)
		if !json.Valid(got) || n == 0 {
			t.Fatalf("%d placeholders\n in  %s\n out %s", n, line, got)
		}
		checkGone(t, string(got), keys[k])
		checkShape(t, line, got)
		if again, more := ReplaceKeys(got); more != 0 || !bytes.Equal(again, got) {
			t.Fatalf("a second run changed the line\n in    %s\n out   %s\n again %s", line, got, again)
		}
		// text that is no JSON, or JSON that nobody wrote for us
		raw := []byte(before + after)
		valid := json.Valid(raw)
		got, _ = ReplaceKeys(raw)
		if valid && !json.Valid(got) {
			t.Fatalf("%q is no JSON any more: %q", raw, got)
		}
		if again, more := ReplaceKeys(got); more != 0 || !bytes.Equal(again, got) {
			t.Fatalf("a second run changed\n in    %q\n out   %q\n again %q", raw, got, again)
		}
	})
}

// checkGone: no 12 characters of the key are left.
func checkGone(t *testing.T, out, key string) {
	t.Helper()
	for i := 0; i+12 <= len(key); i++ {
		if strings.Contains(out, key[i:i+12]) {
			t.Fatalf("%q is left of the key in %q", key[i:i+12], out)
		}
	}
}

// checkShape: the same tokens in the same order, and only strings have changed.
func checkShape(t *testing.T, in, out []byte) {
	t.Helper()
	a, b := json.NewDecoder(bytes.NewReader(in)), json.NewDecoder(bytes.NewReader(out))
	a.UseNumber()
	b.UseNumber()
	for {
		x, errA := a.Token()
		y, errB := b.Token()
		if errA == io.EOF && errB == io.EOF {
			return
		}
		s, isString := y.(string)
		if errA != nil || errB != nil || x != y && !(isString && strings.Contains(s, "@@LF_SECRET:")) {
			t.Fatalf("%v became %v\n in  %s\n out %s", x, y, in, out)
		}
		if _, ok := x.(string); ok != isString {
			t.Fatalf("%v became %v", x, y)
		}
	}
}

// BenchmarkReplaceKeys goes through a made-up transcript of 200 MB: talk, code with line numbers, long tool results,
// pictures, and a key in one line of fifty.
func BenchmarkReplaceKeys(b *testing.B) {
	r := rand.New(rand.NewSource(13))
	words := strings.Fields(`the a token of file function return const error import session config if err != nil { } => ( ) user password auth key
		request response server test build path string number value name type interface struct for range map list index item count`)
	text := func(n int) string {
		var s strings.Builder
		for i := 1; s.Len() < n; i++ {
			fmt.Fprintf(&s, "%6d\t", i)
			for range 4 + r.Intn(10) {
				s.WriteString(words[r.Intn(len(words))] + " ")
			}
			if r.Intn(20) == 0 {
				s.WriteString(makeKey(r, "{h40} {h8}-{h4}-{h4}-{h4}-{h12}"))
			}
			s.WriteString("\n")
		}
		return s.String()
	}
	var lines [][]byte
	size := 0
	for size < 200<<20 {
		head := `{"parentUuid":"` + makeKey(r, "{h8}-{h4}-{h4}-{h4}-{h12}") + `","isSidechain":false,"type":"user","message":{"role":"user","content":[{"type":`
		var line []byte
		switch n := r.Intn(50); {
		case n == 0:
			line = append([]byte(head), makeKey(r, `"image","source":{"type":"base64","media_type":"image/png","data":"{B600000}"}}]}}`)...)
		case n < 10:
			line = append(encodeJSONString([]byte(head+`"tool_result","content":`), text(20000+r.Intn(60000))), `}]}}`...)
		case n < 15:
			line = append([]byte(head), makeKey(r, `"thinking","thinking":"some words","signature":"{B1200}"}]}}`)...)
		case n == 15:
			line = append(encodeJSONString([]byte(head+`"text","text":`), text(500)+makeKey(r, "API_KEY=sk-ant-api03-{u95}\n")+text(500)), `}]}}`...)
		default:
			line = append(encodeJSONString([]byte(head+`"text","text":`), text(200+r.Intn(3000))), `}]}}`...)
		}
		lines = append(lines, line)
		size += len(line)
	}
	b.SetBytes(int64(size))
	b.ReportMetric(float64(len(lines)), "lines")
	for b.Loop() {
		n := 0
		for _, line := range lines {
			_, k := ReplaceKeys(line)
			n += k
		}
		if n == 0 {
			b.Fatal("no key found")
		}
	}
}
