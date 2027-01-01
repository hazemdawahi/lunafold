package agentstate

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// seen is what the file sync does with a result (sync/results.go looksLikeKey).
func seen(name string, data []byte) bool {
	data = data[:min(len(data), contract.RunResultKeyBytes)]
	if len(data) > 1 && data[0] == 0xff && data[1] == 0xfe {
		text := make([]uint16, len(data)/2)
		for i := range text {
			text[i] = binary.LittleEndian.Uint16(data[2*i:])
		}
		data = []byte(string(utf16.Decode(text)))
	}
	return bytes.IndexByte(data, 0) < 0 && HoldsKey(name, string(data))
}

func stays(name string) bool { return contract.IsNeverSynced(name) || contract.IsPrivateData(name) }

func wide(s string, order binary.AppendByteOrder, mark bool) string {
	var b []byte
	if mark {
		b = order.AppendUint16(b, 0xfeff)
	}
	for _, u := range utf16.Encode([]rune(s)) {
		b = order.AppendUint16(b, u)
	}
	return string(b)
}

// Key files as programs write them, all with invented values.
func TestZKeysThatTravel(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	low := func(seed int64, n int) string { return strings.ToLower(randomText(seed, n)) }
	account := jsonFile(map[string]string{"type": "service_account", "private_key": keyBlock("", 24)})
	log := strings.Repeat("step 1 loss 0.5 lr 0.0001 tokens/s 1200\n", 8000)
	for _, f := range []struct{ name, text string }{
		{"out/netrc", "machine api.wandb.ai login user password " + low(15, 40) + "\n"},
		{"out/netrc-human", "machine ftp.acme.test\n  login me\n  password Summer2024!\n"},
		{"out/_netrc", "machine ftp.acme.test\n  login me\n  password Summer2024!\n"},
		{"out/pgpass.conf", "db.acme.test:5432:app:train:" + randomText(21, 20) + "\n"},
		{"out/state.json", jsonFile(map[string]any{"version": 4, "resources": []any{map[string]any{"type": "random_password", "instances": []any{map[string]any{"attributes": map[string]any{"length": 24, "result": randomText(12, 24), "special": true}}}}}})},
		{"out/state2.json", jsonFile(map[string]any{"version": 4, "resources": []any{map[string]any{"type": "tls_private_key", "instances": []any{map[string]any{"attributes": map[string]any{"private_key_pem": keyBlock("RSA ", 25)}}}}}})},
		{"out/putty.txt", "PuTTY-User-Key-File-3: ssh-ed25519\nEncryption: none\nComment: me\nPublic-Lines: 2\n" + randomText(31, 64) + "\n" + randomText(32, 20) + "\nPrivate-Lines: 1\n" + randomText(33, 48) + "\nPrivate-MAC: " + low(34, 64) + "\n"},
		{"out/jwk.json", jsonFile(map[string]string{"kty": "EC", "crv": "P-256", "x": randomText(35, 43), "y": randomText(36, 43), "d": randomText(37, 43)})},
		{"out/jwk-rsa.json", jsonFile(map[string]string{"kty": "RSA", "n": randomText(38, 342), "e": "AQAB", "d": randomText(39, 342), "p": randomText(40, 171)})},
		{"out/hf.txt", "hf" + "_" + randomText(18, 34) + "\n"},
		{"out/wandb.txt", low(15, 40) + "\n"},
		{"out/azure.json", jsonFile(map[string]any{"AccountName": "acme", "AccountKey": b64(randomText(41, 64))})},
		{"out/azure-conn.txt", "DefaultEndpointsProtocol=https;AccountName=acme;AccountKey=" + b64(randomText(41, 64)) + ";EndpointSuffix=core.windows.net\n"},
		{"out/publish.xml", `<publishData><publishProfile userName="$app" userPWD="` + randomText(42, 60) + `" /></publishData>` + "\n"},
		{"out/my.cnf", "[client]\nuser=root\npassword=" + randomText(43, 16) + "\n"},
		{"out/app.properties", "spring.datasource.username=app\nspring.datasource.password=" + randomText(44, 16) + "\n"},
		{"out/appsettings.json", jsonFile(map[string]any{"ConnectionStrings": map[string]string{"Db": "Server=db;Database=app;User Id=sa;Password=" + randomText(45, 16) + ";"}})},
		{"out/env-short.txt", "DB_PASSWORD=hunter2\nDB_USER=me\n"},
		{"out/env-words.txt", "DB_PASSWORD=correct-horse-battery\n"},
		{"out/env-example.txt", "ADMIN_PASSWORD=Example-9fK2x7Qp!\n"},
		{"out/compose.yaml", "services:\n  db:\n    environment:\n      POSTGRES_PASSWORD: " + randomText(46, 16) + "\n"},
		{"out/environ", "PATH=/usr/bin\x00OPENAI_API_KEY=" + "sk" + "-proj-" + randomText(17, 60) + "\x00HOME=/root\x00"},
		{"out/torn.log", "step 1\n\x00\x00\x00\x00using key " + "sk" + "-ant-api03-" + randomText(20, 80) + "\n"},
		{"out/ps-be.txt", wide("OPENAI_API_KEY="+"sk"+"-proj-"+randomText(17, 60)+"\n", binary.BigEndian, true)},
		{"out/ps-nobom.txt", wide("OPENAI_API_KEY="+"sk"+"-proj-"+randomText(17, 60)+"\n", binary.LittleEndian, false)},
		{"out/ps-le.txt", wide("OPENAI_API_KEY="+"sk"+"-proj-"+randomText(17, 60)+"\n", binary.LittleEndian, true)},
		{"out/late.log", log + "using key " + "sk" + "-ant-api03-" + randomText(20, 80) + "\n"},
		{"out/big-state.json", jsonFile(map[string]any{"aaa": log, "private_key_pem": keyBlock("RSA ", 25)})},
		{"out/ovpn.txt", "-----BEGIN OpenVPN Static key V1-----\n" + low(47, 32) + "\n" + low(48, 32) + "\n-----END OpenVPN Static key V1-----\n"},
		{"out/age.txt", "# created: 2026-12-31\n# public key: age1xyz\n" + "AGE-SECRET" + "-KEY-1" + strings.ToUpper(randomText(49, 58)) + "\n"},
		{"out/wg.txt", "[Interface]\nPrivateKey = " + b64(randomText(50, 32)) + "\nAddress = 10.0.0.2/32\n"},
		{"out/rclone.txt", "[s3]\ntype = s3\naccess_key_id = " + randomText(51, 20) + "\nsecret_access_key = " + randomText(52, 40) + "\n"},
		{"out/hosts.yml", "github.com:\n    oauth_token: " + "gho" + "_" + randomText(53, 36) + "\n    user: me\n"},
		{"out/kube-cert.yaml", "users:\n- name: a\n  user:\n    client-key-data: " + b64(keyBlock("EC ", 3)) + "\n"},
		{"out/gcp.py", "KEY = {\n  \"private_key\": \"" + strings.ReplaceAll(keyBlock("", 24), "\n", "\\n") + "\"\n}\n"},
		{"out/key.md", keyBlock("RSA ", 25)},
		{"out/pass.md", "password: " + randomText(54, 12) + "\n"},
		{"out/account.json", account},
		{"out/account.json.b64", b64(account)},
		{"out/id_rsa.pub.bak", keyBlock("RSA ", 25)},
		{"out/terraform.tfstate.d/prod/terraform.tfstate", "{}"},
		{"out/terraform.tfstate.backup", "{}"},
		{"out/terraform.tfstate.1767200000.backup", "{}"},
		{"out/plan.tfstate.json", jsonFile(map[string]any{"values": map[string]any{"password": randomText(12, 24)}})},
		{"out/htpasswd", "me:$apr1$" + randomText(55, 8) + "$" + randomText(56, 22) + "\n"},
		{"out/cookies.har", jsonFile(map[string]any{"headers": []any{map[string]string{"name": "Cookie", "value": "session=" + randomText(57, 40)}}})},
		{"out/vault.txt", "Unseal Key 1: " + b64(randomText(58, 33)) + "\nInitial Root Token: hvs." + randomText(59, 24) + "\n"},
		{"out/vault-old.txt", "Unseal Key 1: " + b64(randomText(58, 33)) + "\n"},
		{"out/recovery.txt", "GitHub recovery codes\n" + low(60, 5) + "-" + low(61, 5) + "\n" + low(62, 5) + "-" + low(63, 5) + "\n"},
	} {
		if !stays(f.name) && !seen(f.name, []byte(f.text)) {
			t.Logf("ATTACK travels: %s (%d bytes)", f.name, len(f.text))
		}
	}
}

// How long the look takes, and what more of a file would cost.
func TestZTime(t *testing.T) {
	line := "step 1 loss 0.5 lr 0.0001 tokens/s 1200 token_acc=0.91 key: value\n"
	for _, n := range []int{contract.RunResultKeyBytes, 4 << 20, 16 << 20} {
		s, at := strings.Repeat(line, n/len(line)), time.Now()
		HoldsKey("a.log", s)
		t.Logf("ATTACK time: %d bytes took %v", n, time.Since(at))
	}
}

// Real files: how many of them are held back, and for what (only the first letters and the length, since a value can be real).
func TestZRealFiles(t *testing.T) {
	root := os.Getenv("ATTACK_DIR")
	if root == "" {
		t.Skip()
	}
	all, held := map[string]int{}, map[string]int{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || strings.Contains(p, "/.git/") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		data, _ := io.ReadAll(io.LimitReader(f, contract.RunResultKeyBytes))
		kind := strings.ToLower(filepath.Ext(p))
		if all[kind]++; !seen(p, data) {
			return nil
		}
		held[kind]++
		var known []string
		c := keyCutter{s: string(data), known: &known}
		c.run()
		if held[kind] <= 25 {
			var what []string
			for _, v := range c.cuts {
				if HoldsKey("a.txt", "x "+v) || len(what) < 2 {
					at := strings.Index(c.s, v)
					before := c.s[max(0, at-30):max(0, at)]
					what = append(what, fmt.Sprintf("%.6q… %d behind %q", v, len(v), before))
				}
			}
			t.Logf("ATTACK held: %s: %s", strings.TrimPrefix(p, root), strings.Join(what[:min(len(what), 2)], " | "))
		}
		return nil
	})
	var kinds []string
	for k := range all {
		kinds = append(kinds, fmt.Sprintf("%s %d of %d", k, held[k], all[k]))
	}
	slices.Sort(kinds)
	for _, k := range kinds {
		if !strings.Contains(k, " 0 of ") || all[strings.Fields(k)[0]] > 20 {
			t.Logf("ATTACK kinds: %s", k)
		}
	}
}
