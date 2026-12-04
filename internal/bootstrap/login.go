package bootstrap

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// HubLogin is the team hub `dolphin login` signed in to, kept in the
// local-mode directory so that commands find the hub without DOLPHIN_URL
// and DOLPHIN_TOKEN.
type HubLogin struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	// Issued is set when login itself issued the token, from an invite.
	// Logging out or in again revokes only such a token: a pasted token
	// may be in use elsewhere.
	Issued bool `json:"issued,omitzero"`
}

// LoginPath is where the hub login is kept.
func LoginPath(home string) string { return filepath.Join(home, "login.json") }

// ReadHubLogin returns the saved hub login; none returns the zero value.
func ReadHubLogin(home string) (HubLogin, error) {
	var l HubLogin
	raw, err := os.ReadFile(LoginPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(raw, &l); err != nil || l.URL == "" || l.Token == "" {
		return HubLogin{}, fmt.Errorf(errmsg.LoginFileInvalid, LoginPath(home), err)
	}
	return l, nil
}

// WriteHubLogin saves the hub login, readable only by its owner.
func WriteHubLogin(home string, l HubLogin) error {
	return writePrivate(home, LoginPath(home), l)
}

// RemoveHubLogin forgets the hub login. Forgetting none is not an error.
func RemoveHubLogin(home string) error {
	err := os.Remove(LoginPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
