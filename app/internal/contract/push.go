package contract

// Types of contracts/schema/push.json (push.md). The router and the web page use these routes; no Go
// component calls them.

// PushAddress is a browser that gets pushes. Its endpoint and keys never leave the router.
type PushAddress struct {
	PushID    string `json:"pushId"`
	UserAgent string `json:"userAgent"`
	SeenAt    int64  `json:"seenAt"`
	// Refused: the push service refused the last push; nothing goes there until the browser sends its
	// address again.
	Refused bool `json:"refused,omitempty"`
}

// PushLast is the newest ring: when it went out, and the path to show for it (null once it is over, or
// was seen).
type PushLast struct {
	At   int64   `json:"at"`
	Path *string `json:"path"`
}

// PushStatus answers GET and PATCH /v1/push. Removed are the browsers that the owner turned off from
// another one, Open the paths of all rings that are neither over nor seen.
type PushStatus struct {
	PublicKey string        `json:"publicKey"`
	Waits     bool          `json:"waits"`
	Finished  bool          `json:"finished"`
	Addresses []PushAddress `json:"addresses"`
	Removed   []string      `json:"removed"`
	Last      *PushLast     `json:"last"`
	Open      []string      `json:"open"`
}

// UpdatePushRequest is PATCH /v1/push.
type UpdatePushRequest struct {
	Waits    *bool `json:"waits,omitempty"`
	Finished *bool `json:"finished,omitempty"`
}

// PushKeys are the keys of a browser's push subscription, base64url.
type PushKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// AddPushAddressRequest is POST /v1/push/addresses.
type AddPushAddressRequest struct {
	Endpoint string   `json:"endpoint"`
	Keys     PushKeys `json:"keys"`
}

// PushTestRequest is POST /v1/push/test.
type PushTestRequest struct {
	PushID string `json:"pushId"`
}

// PushTestResponse says how the push service answered.
type PushTestResponse struct {
	Result string `json:"result"` // sent, gone, refused, unreachable
}

// PushNotification is what a push shows; Body is one of the sentences of push.md §5.
type PushNotification struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	Navigate string `json:"navigate"`
	Tag      string `json:"tag"`
	Renotify bool   `json:"renotify"`
}

// PushMessage is the text the router encrypts for a browser, a declarative push message (W3C Push
// API).
type PushMessage struct {
	WebPush      int              `json:"web_push"`
	Notification PushNotification `json:"notification"`
}
