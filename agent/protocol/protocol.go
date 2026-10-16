// Package protocol defines the wire format spoken between the iPhone app and
// the host agent. Control messages are JSON text frames; PTY data travels in
// binary frames framed by EncodeData/DecodeData.
package protocol

import (
	"encoding/json"
	"errors"
)

// Control message types. See specs/05-protocol.md.
const (
	TypeHello          = "hello"
	TypeHelloOK        = "hello_ok"
	TypeNeedPairing    = "need_pairing"
	TypePair           = "pair"
	TypePaired         = "paired"
	TypeListSessions   = "list_sessions"
	TypeSessions       = "sessions"
	TypeCreateSession  = "create_session"
	TypeSessionStarted = "session_started"
	TypeResize         = "resize"
	TypeClose          = "close"
	TypeSessionClosed  = "session_closed"
	TypeError          = "error"

	// Guest accounts (spaces). See specs/12-guest-access-and-audit.md.
	TypeLogin     = "login"
	TypeLoggedIn  = "logged_in"
	TypeConsent   = "consent"
	TypeConsentOK = "consent_ok"
)

// Roles reported in hello_ok / paired / logged_in.
const (
	RoleOwner = "owner"
	RoleGuest = "guest"
)

// Msg is a single JSON control frame. Fields are reused across types; only the
// ones relevant to a given Type are populated.
type Msg struct {
	Type string `json:"type"`

	// auth
	Token         string `json:"token,omitempty"`
	Code          string `json:"code,omitempty"`
	ServerVersion string `json:"serverVersion,omitempty"`
	Label         string `json:"label,omitempty"`      // device name shown to the admin
	RelayToken    string `json:"relayToken,omitempty"` // relay access token (specs/14)

	// guest login
	Username     string      `json:"username,omitempty"`
	Password     string      `json:"password,omitempty"`
	Role         string      `json:"role,omitempty"`
	Spaces       []SpaceInfo `json:"spaces,omitempty"`
	Notice       string      `json:"notice,omitempty"`
	NeedsConsent bool        `json:"needsConsent,omitempty"`

	// session
	ID       string `json:"id,omitempty"`
	Cols     uint16 `json:"cols,omitempty"`
	Rows     uint16 `json:"rows,omitempty"`
	Cmd      string `json:"cmd,omitempty"`   // owner only; ignored for guests
	Space    string `json:"space,omitempty"` // space to open (required for guests)
	Cwd      string `json:"cwd,omitempty"`   // owner: start folder, must be in allowedDirs
	ExitCode int    `json:"exitCode,omitempty"`
	Reason   string `json:"reason,omitempty"` // session_closed: why the agent ended it

	Sessions []SessionInfo `json:"sessions,omitempty"`
	Message  string        `json:"message,omitempty"`
}

// SessionInfo is a lightweight descriptor sent in TypeSessions listings.
type SessionInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Cols  uint16 `json:"cols"`
	Rows  uint16 `json:"rows"`
	Space string `json:"space,omitempty"`
}

// SpaceInfo is a space a guest may open sessions in.
type SpaceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Encode marshals a control message to JSON bytes.
func Encode(m Msg) []byte {
	b, _ := json.Marshal(m)
	return b
}

// Decode parses a JSON control frame.
func Decode(b []byte) (Msg, error) {
	var m Msg
	err := json.Unmarshal(b, &m)
	return m, err
}

// EncodeData frames a binary PTY payload as [1-byte idLen][id][payload] so a
// single WebSocket can multiplex several sessions.
func EncodeData(id string, payload []byte) []byte {
	out := make([]byte, 0, 1+len(id)+len(payload))
	out = append(out, byte(len(id)))
	out = append(out, id...)
	out = append(out, payload...)
	return out
}

// DecodeData reverses EncodeData, returning the session id and PTY bytes.
func DecodeData(b []byte) (id string, payload []byte, err error) {
	if len(b) < 1 {
		return "", nil, errors.New("empty data frame")
	}
	n := int(b[0])
	if len(b) < 1+n {
		return "", nil, errors.New("truncated data frame")
	}
	return string(b[1 : 1+n]), b[1+n:], nil
}
