package store

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Meta is embedded in every vault entity.
type Meta struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// M gives generic code access to the embedded Meta.
func (m *Meta) M() *Meta { return m }

// Host is an SSH host entry.
type Host struct {
	Meta
	Label            string   `json:"label"`
	Address          string   `json:"address"`
	Port             int      `json:"port"`
	Username         string   `json:"username"`
	Password         string   `json:"password"`
	KeyID            string   `json:"keyId"`
	IdentityID       string   `json:"identityId"`
	GroupID          string   `json:"groupId"`
	Tags             []string `json:"tags"`
	JumpHostID       string   `json:"jumpHostId"`
	StartupSnippetID string   `json:"startupSnippetId"`
	KeepAlive        int      `json:"keepAlive"`
	Color            string   `json:"color"`
	TermTheme        string   `json:"termTheme"`
	Notes            string   `json:"notes"`
}

// Group organises hosts. Hosts inherit empty credential fields from their group chain.
type Group struct {
	Meta
	Label      string `json:"label"`
	ParentID   string `json:"parentId"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	Port       int    `json:"port"`
	KeyID      string `json:"keyId"`
	IdentityID string `json:"identityId"`
	Color      string `json:"color"`
}

// Key is an SSH key pair stored in the keychain.
type Key struct {
	Meta
	Label       string `json:"label"`
	Type        string `json:"type"`
	PrivateKey  string `json:"privateKey"`
	Passphrase  string `json:"passphrase"`
	PublicKey   string `json:"publicKey"`
	Fingerprint string `json:"fingerprint"`
}

// Identity is a reusable username + credential pair.
type Identity struct {
	Meta
	Label    string `json:"label"`
	Username string `json:"username"`
	Password string `json:"password"`
	KeyID    string `json:"keyId"`
}

// Snippet is a saved shell command or script.
type Snippet struct {
	Meta
	Label  string `json:"label"`
	Script string `json:"script"`
}

// Forward is a port forwarding rule: local (-L), remote (-R) or dynamic SOCKS (-D).
type Forward struct {
	Meta
	Label       string `json:"label"`
	Type        string `json:"type"`
	HostID      string `json:"hostId"`
	BindAddress string `json:"bindAddress"`
	BindPort    int    `json:"bindPort"`
	DestHost    string `json:"destHost"`
	DestPort    int    `json:"destPort"`
	AutoStart   bool   `json:"autoStart"`
}

// KnownHost is a trusted server host key.
type KnownHost struct {
	Meta
	Host        string `json:"host"`
	KeyType     string `json:"keyType"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	// Conflict is set by Merge when two devices trust different keys for the
	// same host and key type. Both entries are kept so the user can decide.
	Conflict bool `json:"conflict,omitempty"`
}

// HistoryEntry records a connection attempt.
type HistoryEntry struct {
	Meta
	HostID    string     `json:"hostId"`
	Label     string     `json:"label"`
	Address   string     `json:"address"`
	Username  string     `json:"username"`
	Status    string     `json:"status"`
	Error     string     `json:"error,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	// Recorded is true when a session recording file exists for this entry.
	Recorded       bool  `json:"recorded,omitempty"`
	RecordingBytes int64 `json:"recordingBytes,omitempty"`
	// Guest is the email of the guest who opened this session through a share.
	Guest string `json:"guest,omitempty"`
}

// Share is a time-limited invitation for a guest to use one host through
// Termiyou. Only the SHA-256 of the invitation token is stored.
type Share struct {
	Meta
	HostID     string     `json:"hostId"`
	GuestEmail string     `json:"guestEmail"`
	Terminal   bool       `json:"terminal"`
	SFTP       string     `json:"sftp"` // "", "ro" or "rw"
	TokenHash  string     `json:"tokenHash"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	RedeemedAt *time.Time `json:"redeemedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

// Settings holds app and terminal preferences.
type Settings struct {
	AppTheme        string `json:"appTheme"`
	TermTheme       string `json:"termTheme"`
	FontSize        int    `json:"fontSize"`
	FontFamily      string `json:"fontFamily"`
	CursorStyle     string `json:"cursorStyle"`
	CursorBlink     bool   `json:"cursorBlink"`
	Scrollback      int    `json:"scrollback"`
	CopyOnSelect    bool   `json:"copyOnSelect"`
	RightClickPaste bool   `json:"rightClickPaste"`
	KeepAlive       int    `json:"keepAlive"`
	// RestoreWorkspace re-opens the saved tabs on startup.
	RestoreWorkspace bool `json:"restoreWorkspace"`
	// RecordSessions saves the output of each terminal session for replay in Logs.
	RecordSessions bool `json:"recordSessions"`
	// RecordingRetentionDays deletes recordings older than this many days (0 = keep).
	RecordingRetentionDays int `json:"recordingRetentionDays"`
	// Autocomplete enables command suggestions and recording of typed commands.
	Autocomplete bool `json:"autocomplete"`
}

// CommandEntry is a command typed in a terminal, kept for autocomplete.
type CommandEntry struct {
	Command  string    `json:"command"`
	HostID   string    `json:"hostId"`
	Count    int       `json:"count"`
	LastUsed time.Time `json:"lastUsed"`
}

// Limits for stored command history.
const (
	MaxCommands   = 1000
	MaxCommandLen = 1000
)

// WorkspaceTab is one open terminal tab. Only references are stored, never secrets.
type WorkspaceTab struct {
	HostID string `json:"hostId"`
	Quick  string `json:"quick"`
	Label  string `json:"label"`
}

// WorkspaceSFTPPane is the host and path shown in one SFTP pane.
type WorkspaceSFTPPane struct {
	HostID string `json:"hostId"`
	Path   string `json:"path"`
}

// Workspace is the saved UI state: open terminal tabs and SFTP panes.
type Workspace struct {
	Tabs   []WorkspaceTab      `json:"tabs"`
	Active int                 `json:"active"`
	SFTP   []WorkspaceSFTPPane `json:"sftp"`
}

// Limits for a saved workspace.
const (
	MaxWorkspaceTabs = 50
	MaxWorkspaceStr  = 512
)

// Vault is the whole persisted document.
type Vault struct {
	Version    int            `json:"version"`
	Hosts      []Host         `json:"hosts"`
	Groups     []Group        `json:"groups"`
	Keys       []Key          `json:"keys"`
	Identities []Identity     `json:"identities"`
	Snippets   []Snippet      `json:"snippets"`
	Forwards   []Forward      `json:"forwards"`
	KnownHosts []KnownHost    `json:"knownHosts"`
	History    []HistoryEntry `json:"history"`
	Settings   Settings       `json:"settings"`
	Workspace  Workspace      `json:"workspace"`
	Commands   []CommandEntry `json:"commands"`
	Shares     []Share        `json:"shares"`
	// Friends and FriendAdmin are the people who use folders of this account's
	// bucket and the IAM credentials that manage them (administrator only).
	Friends     []Friend     `json:"friends,omitempty"`
	FriendAdmin *FriendAdmin `json:"friendAdmin,omitempty"`
}

// MaxHistory caps the number of stored history entries.
const MaxHistory = 500

func DefaultSettings() Settings {
	return Settings{
		AppTheme:        "dark",
		TermTheme:       "termiyou",
		FontSize:        14,
		FontFamily:      `"JetBrains Mono", Menlo, Consolas, "DejaVu Sans Mono", monospace`,
		CursorStyle:     "block",
		CursorBlink:     true,
		Scrollback:      10000,
		RightClickPaste: true,
		KeepAlive:       30,

		RestoreWorkspace: true,
		RecordSessions:   true,
		Autocomplete:     true,
	}
}

func NewVault() *Vault {
	v := &Vault{Version: 1, Settings: DefaultSettings()}
	v.normalize()
	return v
}

func (v *Vault) normalize() {
	if v.Version == 0 {
		v.Version = 1
	}
	if v.Hosts == nil {
		v.Hosts = []Host{}
	}
	if v.Groups == nil {
		v.Groups = []Group{}
	}
	if v.Keys == nil {
		v.Keys = []Key{}
	}
	if v.Identities == nil {
		v.Identities = []Identity{}
	}
	if v.Snippets == nil {
		v.Snippets = []Snippet{}
	}
	if v.Forwards == nil {
		v.Forwards = []Forward{}
	}
	if v.KnownHosts == nil {
		v.KnownHosts = []KnownHost{}
	}
	if v.History == nil {
		v.History = []HistoryEntry{}
	}
	if v.Commands == nil {
		v.Commands = []CommandEntry{}
	}
	if v.Shares == nil {
		v.Shares = []Share{}
	}
	if v.Workspace.Tabs == nil {
		v.Workspace.Tabs = []WorkspaceTab{}
	}
	if v.Workspace.SFTP == nil {
		v.Workspace.SFTP = []WorkspaceSFTPPane{}
	}
	for i := range v.Hosts {
		if v.Hosts[i].Tags == nil {
			v.Hosts[i].Tags = []string{}
		}
	}
	d := DefaultSettings()
	s := &v.Settings
	if s.AppTheme == "" {
		s.AppTheme = d.AppTheme
	}
	if s.TermTheme == "" {
		s.TermTheme = d.TermTheme
	}
	if s.FontSize == 0 {
		s.FontSize = d.FontSize
	}
	if s.FontFamily == "" {
		s.FontFamily = d.FontFamily
	}
	if s.CursorStyle == "" {
		s.CursorStyle = d.CursorStyle
	}
	if s.Scrollback == 0 {
		s.Scrollback = d.Scrollback
	}
}

// NewID returns a random 128-bit hex identifier.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
