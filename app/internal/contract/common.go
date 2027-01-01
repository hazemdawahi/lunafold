package contract

import (
	"bytes"
	"encoding/json"
	"runtime"
	"strings"
)

// Optional is an optional, nullable field: absent, null, or a value. Declare it with `omitzero`:
// an absent field is omitted, a null one is encoded as null.
type Optional[T any] struct {
	set   bool
	value *T
}

// Some returns a present, non-null Optional.
func Some[T any](v T) Optional[T] { return Optional[T]{set: true, value: &v} }

// Null returns a present Optional whose value is null.
func Null[T any]() Optional[T] { return Optional[T]{set: true} }

// IsZero reports whether the field is absent (used by `omitzero`).
func (o Optional[T]) IsZero() bool { return !o.set }

// IsNull reports whether the field is present and null.
func (o Optional[T]) IsNull() bool { return o.set && o.value == nil }

// Get returns the value and true when the field is present and not null.
func (o Optional[T]) Get() (T, bool) {
	if o.value == nil {
		var zero T
		return zero, false
	}
	return *o.value, true
}

// MarshalJSON encodes null or the value.
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if o.value == nil {
		return []byte("null"), nil
	}
	return Marshal(*o.value)
}

// UnmarshalJSON marks the field present and decodes null or the value.
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.value = nil
		return nil
	}
	v := new(T)
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}
	o.value = v
	return nil
}

// Marshal encodes v as compact JSON without HTML escaping. Every Lunafold writer uses this form;
// event contentHash values are computed over these bytes.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// RawIsNull reports whether raw is empty or the JSON literal null.
func RawIsNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

// DeviceKind (common.json DeviceKind).
type DeviceKind string

const (
	DeviceLaptop  DeviceKind = "laptop"
	DeviceMachine DeviceKind = "machine"
)

// OS (common.json Os).
type OS string

const (
	OSDarwin  OS = "darwin"
	OSLinux   OS = "linux"
	OSWindows OS = "windows"
)

// HostOS is the system this program runs on.
func HostOS() OS {
	switch runtime.GOOS {
	case "darwin":
		return OSDarwin
	case "windows":
		return OSWindows
	}
	return OSLinux
}

// SetupCommand is what a person types on this computer for a command of the setup package, such as "init" (D-862); "": the
// package alone, which looks what this computer needs.
func SetupCommand(command string) string {
	npx := "npx"
	if HostOS() == OSWindows {
		npx = "npx.cmd"
	}
	return strings.TrimSpace(npx + " lunafold " + command)
}

// Arch (common.json Arch).
type Arch string

const (
	ArchARM64 Arch = "arm64"
	ArchAMD64 Arch = "amd64"
)

// PrincipalKind (common.json PrincipalKind).
type PrincipalKind string

const (
	PrincipalDevice      PrincipalKind = "device"
	PrincipalAdmin       PrincipalKind = "admin"
	PrincipalWebSession  PrincipalKind = "web_session"
	PrincipalAppPassword PrincipalKind = "app_password"
	PrincipalRouter      PrincipalKind = "router"
)

// ErrorBody is the body of every error (files-api.md §3.1) and of WebSocket error fields.
type ErrorBody struct {
	Code         ErrorCode      `json:"code"`
	Message      string         `json:"message"`
	Retryable    bool           `json:"retryable"`
	RetryAfterMs *int64         `json:"retryAfterMs,omitzero"`
	Details      map[string]any `json:"details,omitzero"`
}

// ErrorResponse is the JSON body of every non-2xx HTTP response (files-api.md §3.1).
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
}

// Principal is the authenticated caller (files-api.md §4).
type Principal struct {
	Kind PrincipalKind `json:"kind"`
	ID   string        `json:"id"`
	Name string        `json:"name"`
}

// PrincipalRef names a principal without its display name.
type PrincipalRef struct {
	Kind PrincipalKind `json:"kind"`
	ID   string        `json:"id"`
}

// Warning is a device or deployment warning (files-api.md §4).
type Warning struct {
	Code     WarningCode    `json:"code"`
	Message  string         `json:"message"`
	Details  map[string]any `json:"details"`
	DeviceID *string        `json:"deviceId"`
}

// EmptyObject is the JSON object {}.
type EmptyObject struct{}
