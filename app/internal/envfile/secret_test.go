package envfile

import (
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// values.md §6.7: which values stay out of chats, and in which form.
func TestSecretValues(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		// The name says that it is a secret.
		{"API_KEY=Xy12#comment", nil}, // too short as the tools read it
		{"API_KEY=sk-12345", []string{"sk-12345"}},
		{"API_KEY=1234567", nil},
		{"API_KEY=12345678901234", nil},
		{"API_KEY=-1234567.25", nil},
		{"API_KEY=0x8f2a559490cc2a7a", []string{"0x8f2a559490cc2a7a"}},
		{"API_KEY=abc123def456", []string{"abc123def456"}},
		{"API_KEY=true", nil},
		{"POSTGRES_PASSWORD=postgres", nil},
		{"POSTGRES_PASSWORD=development", nil},
		{"POSTGRES_PASSWORD=correcthorsebattery", []string{"correcthorsebattery"}},
		{"POSTGRES_PASSWORD=Development", []string{"Development"}},
		{"DB_PW=Hunter2-is", []string{"Hunter2-is"}},
		{"BASIC_AUTH=me:Hunter2", []string{"me:Hunter2"}},
		{"AUTH_REGION=us-east-1", nil},
		{"MYSQL_DSN=root:correct-horse@tcp(db)/shop", []string{"root:correct-horse@tcp(db)/shop"}},
		{"KEY_FILE=/usr/local/lib/x9", nil},
		{"KEY_FILE=./data/db.sqlite", nil},
		{"KEY_FILE=../data/db.sqlite", nil},
		{"KEY_FILE=~/data/db.sqlite", nil},
		{`KEY_FILE=C:\Users\sam\key.json`, nil},
		{`KEY_FILE="C:\\Users\\sam\\key.json"`, nil},
		{"KEY_FILE=C:/Users/sam/key.json", nil},
		{`KEY_FILE=..\data\db.sqlite`, nil},
		{`KEY_FILE=\\nas\keys\key.json`, nil},
		{`KEY_FILE=\Hunter2-is`, []string{`\Hunter2-is`}},
		{"KEY_SERVER=localhost:5432", nil},
		{"KEY_SERVER=db.example.com", nil},
		{"KEY_SERVER=db.example.com:5432", nil},
		{"KEY_SERVER=127.0.0.1:5432", nil},
		{"KEY_SERVER=192.168.100.200", nil},
		{"KEY_SERVER=[::1]:54321", nil},
		{"APP_KEY=/dGVzdGtleXRlc3RrZXl0ZXN0a2V5dGVzdGtleTE=", []string{"/dGVzdGtleXRlc3RrZXl0ZXN0a2V5dGVzdGtleTE="}},
		{"APP_KEY=/usr/local/share/ca-certificates/shop.pem", nil},
		{"APP_KEY='quoted-1' # comment", []string{"quoted-1"}},
		{`APP_KEY="line one\nline two"`, []string{"line one\nline two", `line one\nline two`}},
		{"A_KEY=first-value\nA_KEY=second-value\nB_KEY=first-value", []string{"first-value", "second-value"}},
		{"# A_KEY=in-a-comment\nno assignment here", nil},
		{"APP_KEY=", nil},

		// Any other name: only what looks like a key.
		{"AWS_REGION=us-east-1", nil},
		{"MODEL=claude-sonnet-4-5-20250929", nil},
		{"MODEL=gpt-4o-mini-2024-07-18", nil},
		{"BUILT_AT=2026-12-24T10:00:00.000Z", nil},
		{"TITLE='The shop of Jane and John, since 2019'", nil},
		{"TZ=America/Argentina/Buenos_Aires", nil},
		{"ADMIN=correcthorsebattery", nil},
		{"SHORT=abc123def456", nil},
		{"STRIPE=sk_live_51H8xYzAbCdEf", []string{"sk_live_51H8xYzAbCdEf"}},
		{"CLIENT=3f2504e0-4f89-11d3-9a0c-0305e82c3301", []string{"3f2504e0-4f89-11d3-9a0c-0305e82c3301"}},
		{"SIGNED=eyJhbGciOiJIUzI1NiJ9.eyJzdWIi.c2lnbmF0", []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIi.c2lnbmF0"}},
		{"APP_NAME=shop2026backend-of-jane", nil}, // the folder's name

		// Addresses.
		{"URL=https://api.example.com/v1?x=1", nil},
		{"URL=https://example.com/@someone:here", nil},
		{"URL=redis://localhost:6379/0", nil},
		{"URL=https://api.example.com/v1/models/claude-sonnet-4-5-20250929", nil},
		{"URL=postgres://app:Xy12-34567@db:5432/app", []string{"Xy12-34567"}},
		{"URL=postgres://app:p%40ss%2Fword9@db/app", []string{"p%40ss%2Fword9", "p@ss/word9"}},
		{"URL=postgres://app:p/ss?w0rd@db/app", []string{"p/ss?w0rd"}},
		{"URL=postgres://app:p@ssw0rd9@db/app", []string{"p@ssw0rd9"}},
		{"URL=postgres://app:postgres@db/app", nil},
		{"URL=postgres://app@db/app", nil},
		{"URL=redis://:s3cret-99@cache:6379", []string{"s3cret-99"}},
		{"URL=https://0123456789abcdef0123456789abcdef@o1.ingest.example.com/42", []string{"0123456789abcdef0123456789abcdef"}},
		{"URL=https://hooks.example.com/services/T0123/B0123/aB3dE5fG7hI9jK1lM3nO5pQ7", []string{"aB3dE5fG7hI9jK1lM3nO5pQ7"}},
		{"URL=mysql://db/app?user=app&password=Hunter2-is&ssl=true", []string{"Hunter2-is"}},
		{"URL=https://store.example.com/a.zip?sig=aB3dE5fG7hI9jK1l%2B3nO5p%3D&se=2026-12-24", []string{"aB3dE5fG7hI9jK1l%2B3nO5p%3D", "aB3dE5fG7hI9jK1l+3nO5p="}},
		{"URL=https://example.com/#access_token=short", nil},

		// A key on several lines: as an agent's own file tool shows it, each line has a number.
		{"A_KEY=\"-----BEGIN KEY-----\nMIIB\n-----END KEY-----\"", []string{"-----BEGIN KEY-----\nMIIB\n-----END KEY-----"}},
		{"A_KEY=-----BEGIN KEY-----\nMIIB\n-----END KEY-----", []string{"-----BEGIN KEY-----\nMIIB\n-----END KEY-----"}},
		{"A_KEY=\"-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\nshort1==\n-----END KEY-----\"",
			[]string{"-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\nshort1==\n-----END KEY-----", "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC"}},
		{"A_KEY=-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END KEY-----",
			[]string{"-----BEGIN KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END KEY-----", "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC"}},
	} {
		slices.Sort(tc.want)
		if got := SecretValues("/home/jane/shop2026backend-of-jane/.env", []byte(tc.line+"\n")); !slices.Equal(got, tc.want) {
			t.Errorf("%q: %q, want %q", tc.line, got, tc.want)
		}
	}
	got := SecretValues(".env", []byte("A_KEY=crlf-value\r\nB_KEY=\"two\r\nlines\"\r\n"))
	if !slices.Contains(got, "two\nlines") || !slices.Contains(got, "two\r\nlines") || !slices.Contains(got, "crlf-value") {
		t.Errorf("with CRLF: %q", got)
	}
}

func FuzzSecretValues(f *testing.F) {
	f.Add("A_KEY=postgres://a:b@c\n")
	f.Fuzz(func(t *testing.T, text string) {
		for _, v := range SecretValues(".env", []byte(text)) {
			if len(v) < contract.ValueSecretMinBytes || strings.Trim(v, "0123456789") == "" {
				t.Errorf("%q", v)
			}
		}
	})
}
