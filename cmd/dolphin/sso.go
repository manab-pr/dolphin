package main

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// ssoTimeout is how long single sign-on may take in the browser, as long
// as the hub waits for it.
const ssoTimeout = 10 * time.Minute

// ssoCode signs in through the hub's single sign-on in a browser and
// returns the one-time sign-in code the hub hands back. The hub sends the
// browser to a listener on this computer, at 127.0.0.1 only, with the code
// and the state this login chose.
func (a *app) ssoCode(cmd *cobra.Command, anon *client) (string, error) {
	ctx := cmd.Context()
	var opts dto.LoginOptions
	if err := anon.do(ctx, "GET", "/v1/login/options", nil, nil, &opts); err != nil {
		return "", err
	}
	if !opts.SSO {
		return "", errors.New(errmsg.LoginNoSSO)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen for the browser: %w", err)
	}
	state := rand.Text() + rand.Text()
	port := ln.Addr().(*net.TCPAddr).Port

	type answer struct{ code, err string }
	got := make(chan answer, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/callback" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.NotFound(w, r)
			return
		}
		ans := answer{code: q.Get("code"), err: q.Get("error")}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if ans.err != "" {
			_, _ = fmt.Fprintf(w, "dolphin login failed: %s\n\nReturn to the terminal.\n", ans.err)
		} else {
			_, _ = fmt.Fprint(w, "You are signed in to dolphin. Return to the terminal; you can close this tab.\n")
		}
		select {
		case got <- ans:
		default:
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	link := anon.base + "/web/sso?" + url.Values{"cli_port": {strconv.Itoa(port)}, "cli_state": {state}}.Encode()
	if a.openBrowser(ctx, link) == nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Opened your browser to sign in. If it did not open, go to:\n  %s\n", link)
	} else {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Open this link in a browser on this computer to sign in:\n  %s\n", link)
	}

	timer := time.NewTimer(ssoTimeout)
	defer timer.Stop()
	select {
	case ans := <-got:
		if ans.err != "" {
			return "", fmt.Errorf(errmsg.LoginSSOFailed, ans.err)
		}
		if !strings.HasPrefix(ans.code, domain.SignInPrefix) {
			return "", errors.New(errmsg.LoginSSOAnswer)
		}
		return ans.code, nil
	case <-timer.C:
		return "", errors.New(errmsg.LoginSSOTimeout)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
