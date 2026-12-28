package contract

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"time"
)

// Versions, names and wire constants.
const (
	ProtocolVersion = 1
	// SchemaBase is the placeholder $id base of the JSON Schemas; not a real host.
	SchemaBase       = "https://schema.lunafold.invalid/v1/"
	ACPSchemaVersion = "1.39.0"
	// ACPSchemaFile is the vendored ACP schema, relative to contracts/schema/ and to SchemaBase.
	ACPSchemaFile        = "vendor/acp-schema-v1.39.0.json"
	WSSubprotocol        = "lunafold.v1"
	DeviceWSPath         = "/v1/ws/device"
	ViewerWSPath         = "/v1/ws/view"
	SessionCookie        = "__Host-lf_session"
	RequestHeader        = "Lunafold-Request"
	RequestHeaderValue   = "1"
	BlobBatchContentType = "application/vnd.lunafold.blob-batch"
	ProjectURL           = "https://github.com/hazemdawahi/lunafold"
	MachineImage         = "ghcr.io/hazemdawahi/lunafold-machine"
	NPMPackage           = "lunafold"
	KeychainService      = "lunafold"
	ACPClientName        = "lunafold"
	ACPClientTitle       = "Lunafold"
	// BlobURIScheme prefixes image prompt blocks whose bytes were offloaded: lunafold-blob:<sha256>.
	BlobURIScheme = "lunafold-blob:"
	// RouterWriterID is the writer id of router-made entries and events.
	RouterWriterID = "router"
	// TunnelWSPath takes ?peer=<deviceId>. TunnelReady is the one text message on it: both sides are there, send
	// (stream.md §12.2).
	TunnelWSPath      = "/v1/ws/tunnel"
	TunnelSubprotocol = "lunafold.tunnel.v1"
	TunnelReady       = `{"v":1,"type":"tunnel.ready"}`
)

// UserAgent returns `lunafold/<version> (<os>/<arch>; <laptop|machine>) +https://github.com/hazemdawahi/lunafold`.
func UserAgent(version string, os OS, arch Arch, kind DeviceKind) string {
	return fmt.Sprintf("lunafold/%s (%s/%s; %s) +%s", version, os, arch, kind, ProjectURL)
}

// Secret prefixes (auth.md §1).
const (
	TokenPrefixDevice         = "lfd_"
	TokenPrefixAdmin          = "lfa_"
	TokenPrefixBootstrap      = "lfb_"
	TokenPrefixSetupCode      = "lfs_"
	TokenPrefixEnrollmentCode = "lfe_"
	TokenPrefixJoinProof      = "lfj_"
	TokenPrefixAppPassword    = "lfp-"
)

// Id prefixes (README.md ids): `<prefix><ulid>`.
const (
	IDPrefixDeployment         = "dep_"
	IDPrefixDevice             = "dev_"
	IDPrefixSpace              = "spc_"
	IDPrefixProject            = "prj_"
	IDPrefixAppPassword        = "apw_"
	IDPrefixPasskey            = "psk_"
	IDPrefixWebSession         = "wss_"
	IDPrefixConfirmation       = "cnf_"
	IDPrefixLock               = "lck_"
	IDPrefixPrompt             = "prm_"
	IDPrefixPermissionRequest  = "per_"
	IDPrefixElicitationRequest = "eli_"
	IDPrefixTurn               = "trn_"
	IDPrefixSessionRequest     = "req_"
	IDPrefixWrapper            = "wrp_"
	IDPrefixCeremony           = "cer_"
	IDPrefixPushAddress        = "psh_"
	IDPrefixDataTransfer       = "dtr_"
	IDPrefixValuesYes          = "yes_"
	IDPrefixServerAdd          = "add_"
	IDPrefixJoinRequest        = "jrq_"
	IDPrefixForward            = "fwd_"
	IDPrefixCopy               = "cpy_"
	IDPrefixKept               = "kep_"
	// IDPrefixAgentNamespace is followed by the agent kind, not a ULID: agt_claude.
	IDPrefixAgentNamespace = "agt_"
)

// AgentNamespace returns the namespace of an agent kind (agt_<kind>).
func AgentNamespace(kind string) string { return IDPrefixAgentNamespace + kind }

// Path tokens written into synced agent state instead of device paths (state.md §15).
const (
	PathTokenClaudeConfig = "@@LF_CLAUDE_CONFIG@@"
	PathTokenHome         = "@@LF_HOME@@"
	PathTokenTmp          = "@@LF_TMP@@"
	PathTokenEscape       = "@@LF_ESC@@"
)

// PathTokenSpace returns the token of a space root: @@LF_SPACE:<spaceId>@@.
func PathTokenSpace(spaceID string) string { return "@@LF_SPACE:" + spaceID + "@@" }

// PathTokenAgentHome returns the token of an agent's own folder: @@LF_AGENT_HOME:<kind>@@ (Claude's is
// PathTokenClaudeConfig).
func PathTokenAgentHome(kind string) string { return "@@LF_AGENT_HOME:" + kind + "@@" }

// WebSocket close codes (stream.md §1).
const (
	CloseNormal             = 1000
	CloseGoingAway          = 1001
	CloseTooBig             = 1009
	CloseInternal           = 1011
	CloseInvalidMessage     = 4000
	CloseUnsupportedVersion = 4001
	CloseUnauthorized       = 4401
	CloseForbidden          = 4403
	CloseReplaced           = 4409
	CloseRateLimited        = 4429
	CloseServerError        = 4500
	CloseUnavailable        = 4503
)

const crockford = "0123456789abcdefghjkmnpqrstvwxyz"

// NewULID returns a 26-character lowercase Crockford ULID: 48-bit Unix milliseconds of t, then 80
// random bits from crypto/rand.
func NewULID(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UnixMilli())
	for i := 0; i < 6; i++ {
		b[i] = byte(ms >> (40 - 8*i))
	}
	if _, err := io.ReadFull(rand.Reader, b[6:]); err != nil {
		panic("contract: crypto/rand failed: " + err.Error())
	}
	hi, lo := binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])
	var out [26]byte
	for i := 25; i >= 0; i-- {
		out[i] = crockford[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out[:])
}

// NewID returns prefix + NewULID(t), for example NewID(IDPrefixTurn, now).
func NewID(prefix string, t time.Time) string { return prefix + NewULID(t) }

// IsULID reports whether s is a lowercase Crockford ULID.
func IsULID(s string) bool {
	if len(s) != 26 || s[0] < '0' || s[0] > '7' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z' && c != 'i' && c != 'l' && c != 'o' && c != 'u')
		if !ok {
			return false
		}
	}
	return true
}

// ContentID is the state.md §2.3 content id: SHA-256 of "lf1\n" and one "<sha256> <size>\n" line per
// chunk. An empty file has no chunks.
func ContentID(chunks []Chunk) string {
	h := sha256.New()
	io.WriteString(h, "lf1\n")
	for _, c := range chunks {
		fmt.Fprintf(h, "%s %d\n", c.SHA256, c.Size)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SymlinkContentID is the content id of a symlink: SHA-256 of "lf1-link\n" + target.
func SymlinkContentID(target string) string {
	sum := sha256.Sum256([]byte("lf1-link\n" + target))
	return hex.EncodeToString(sum[:])
}

// ETag returns the strong ETag of a content id (the quoted id).
func ETag(contentID string) string { return `"` + contentID + `"` }

// CRC32Hex formats a CRC-32 (IEEE) as 8 lowercase hex digits.
func CRC32Hex(sum uint32) string { return fmt.Sprintf("%08x", sum) }

// SHA256Hex returns the lowercase hex SHA-256 of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
