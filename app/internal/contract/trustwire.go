package contract

// What travels around the list of machines (trust.md §10 to §17): the token, the lists, the steps of a join, and what setup says
// to a server over SSH. contracts/ts/src/trust-wire.ts is the TypeScript side.

// TokenText is the text of a Signed with PurposeToken. That Signed is the body of POST /v1/trust/token (trust.md §10.2).
type TokenText struct {
	// Host is the hub's own, so that a false hub cannot use it at the real one.
	Host  string `json:"host"`
	At    int64  `json:"at"`    // the clock of the machine; after "clock" the hub's now
	Nonce string `json:"nonce"` // 16 random bytes
}

// TokenAnswer is what a machine of the newest list gets for it.
type TokenAnswer struct {
	Token  string `json:"token"`
	Device Device `json:"device"`
}

// ListsAnswer is GET /v1/trust?after=<n> and GET /v1/join-requests/{id}/trust?after=<n> (trust.md §11.1), the oldest list first.
// More: ask again after the last one.
type ListsAnswer struct {
	Lists []Signed `json:"lists"`
	More  bool     `json:"more,omitempty"`
}

// JoinAsk is the body of POST /v1/join-requests with a list of machines (trust.md §15.1). The answer is a JoinOpenResponse.
type JoinAsk struct {
	OS         OS     `json:"os"`
	Arch       Arch   `json:"arch"`
	AppVersion string `json:"appVersion"`
	// ClaimSHA256 is of the claim, which opens the steps of this request.
	ClaimSHA256  string `json:"claimSha256"`
	AccountProof string `json:"accountProof"`
	RoomBytes    *int64 `json:"roomBytes,omitempty"`
}

// The steps of a join, bodies of PUT /v1/join-requests/{id}/steps/{step} (trust.md §15.2). The hub keeps the first text of each.
type (
	// JoinCommit is the new computer's: its keys, and the hash that binds them to a random number.
	JoinCommit struct {
		Name   string `json:"name"`
		Day    string `json:"day"`
		Seal   string `json:"seal"`
		Commit string `json:"commit"`
	}
	// JoinAnswer is that of the computer that is on: its newest list and 32 random bytes.
	JoinAnswer struct {
		List  Signed `json:"list"`
		Nonce string `json:"nonce"`
	}
	// JoinOpen is the random number behind Commit.
	JoinOpen struct {
		Nonce string `json:"nonce"`
	}
	// JoinReady has a JoinReadyText, with PurposeJoinReady.
	JoinReady struct {
		Ready Signed `json:"ready"`
	}
	// JoinNo ends it, from either side: "number", "person" or "code".
	JoinNo struct {
		Why string `json:"why"`
	}
)

// JoinReadyText is what the new computer signs before the number is compared.
type JoinReadyText struct {
	Yes *MachineYes `json:"yes,omitempty"` // nil: it cannot say yes
	// Folders is where each space will lie there, as far as it is known.
	Folders map[string]string `json:"folders"`
	// Apart, "managed" or "shared": somebody else manages it, so it gets no .env values (values.md §12.4).
	Apart string `json:"apart,omitempty"`
	// Was is the computer that this one was before it lost its keys.
	Was string `json:"was,omitempty"`
}

// JoinView is GET /v1/join-requests/{id} with a list of machines. Only the steps count, and each side checks them itself.
type JoinView struct {
	State      string    `json:"state"` // asks, in, no, ended
	ExpiresAt  int64     `json:"expiresAt"`
	DeviceID   string    `json:"deviceId"`
	On         []string  `json:"on"`             // the computers that are on
	Icon       []string  `json:"icon,omitempty"` // those of On that are a Mac or a Windows PC, where Lunafold's icon can be
	AnsweredBy string    `json:"answeredBy,omitempty"`
	Steps      JoinSteps `json:"steps"`
	// These only with "in", as in JoinDeviceResponse.
	Space  *Space           `json:"space,omitempty"`
	Place  Optional[string] `json:"place,omitzero"`
	Plan   Plan             `json:"plan,omitempty"`
	MadeOn string           `json:"madeOn,omitempty"`
	MadeAt *int64           `json:"madeAt,omitempty"`
}

// JoinSteps are those that are there.
type JoinSteps struct {
	Commit *JoinCommit `json:"commit,omitempty"`
	Answer *JoinAnswer `json:"answer,omitempty"`
	Open   *JoinOpen   `json:"open,omitempty"`
	Ready  *JoinReady  `json:"ready,omitempty"`
	No     *JoinNo     `json:"no,omitempty"`
}

// RunnerKeys is what `lunafold runner keys` says over SSH, RunnerTrust what `lunafold runner trust` reads there, and
// RunnerTrustAnswer what it answers (trust.md §17).
type (
	RunnerKeys struct {
		V        int    `json:"v"`
		Day      string `json:"day"`
		Seal     string `json:"seal"`
		Hostname string `json:"hostname"`
		// Workspace and Device are of the list that the server has.
		Workspace string `json:"workspace,omitempty"`
		Device    string `json:"device,omitempty"`
	}
	RunnerTrust struct {
		Workspace string `json:"workspace"`
		Device    string `json:"device"`
		List      Signed `json:"list"`
	}
	RunnerTrustAnswer struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason,omitempty"` // not_me, form, older, dropped
		// Name is of the machine that the server saw taken off (dropped).
		Name string `json:"name,omitempty"`
	}
)
