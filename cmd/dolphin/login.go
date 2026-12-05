package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// defaultLoginDays is the lifetime of the token an invite gives.
const defaultLoginDays = 90

// useLogin fills in the hub and the token from `dolphin login` when the
// flags and the environment leave them out. The saved token is sent only
// to the hub that it belongs to.
func (a *app) useLogin() error {
	if a.url != "" && a.token != "" {
		return nil
	}
	saved, err := bootstrap.ReadHubLogin(a.home)
	if err != nil || saved.URL == "" {
		return err
	}
	a.url = cmp.Or(a.url, saved.URL)
	if a.token == "" && hubBase(a.url) == hubBase(saved.URL) {
		a.token = saved.Token
	}
	return nil
}

func (a *app) loginCmd() *cobra.Command {
	var days int
	var sso bool
	cmd := &cobra.Command{
		Use:   "login [hub-url]",
		Short: "Sign in to your team's hub with an invite code or single sign-on",
		Long: `login signs you in to a team hub. It asks for the invite code an admin
gave you, or a human token you already have. With --sso, it signs you in
through your company's single sign-on in a browser instead, if the hub
offers it. Commands then use that hub without DOLPHIN_URL or
DOLPHIN_TOKEN; next, run ` + "`dolphin connect`" + `.

An invite code or single sign-on gives this machine a token of its own,
valid for --days. Run login again when it expires. The token is saved in
login.json in ~/.dolphin (or DOLPHIN_HOME), readable only by you.`,
		Example: `  dolphin login https://hub.acme.com
  dolphin login --sso https://hub.acme.com
  dolphin login                         # again, to the same hub
  printf '%s\n' "$CODE" | dolphin login https://hub.acme.com`,
		GroupID: groupSetup,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if days < 0 || days > maxTokenDays {
				return fmt.Errorf(errmsg.DaysRange, maxTokenDays)
			}
			// A broken login file is replaced, so it is not an error here.
			saved, _ := bootstrap.ReadHubLogin(a.home)
			hub := a.url
			if len(args) == 1 {
				hub = args[0]
			}
			hub = cmp.Or(hub, saved.URL)
			if hub == "" {
				return errors.New(errmsg.LoginNoHub)
			}
			anon, err := newAnonymousClient(hub, "")
			if err != nil {
				return err
			}
			a.warnIfPlainHTTP(cmd, anon.base)
			var secret string
			if sso {
				secret, err = a.ssoCode(cmd, anon)
			} else {
				secret, err = readSecret(cmd, "Invite code or token: ")
			}
			if err != nil {
				return err
			}

			login := bootstrap.HubLogin{URL: anon.base}
			var user dto.User
			var expires *time.Time
			switch {
			case strings.HasPrefix(secret, domain.InvitePrefix), strings.HasPrefix(secret, domain.SignInPrefix):
				var res dto.Login
				req := dto.LoginRequest{Code: secret, Label: a.machine() + " login", ExpiresInDays: days}
				if err := anon.do(cmd.Context(), "POST", "/v1/login", nil, req, &res); err != nil {
					return err
				}
				login.Token, login.Issued = res.Token.Secret, true
				user, expires = res.User, res.Token.ExpiresAt
			case strings.HasPrefix(secret, domain.TokenPrefix):
				c, err := newClient(anon.base, secret)
				if err != nil {
					return err
				}
				var me dto.Me
				if err := c.do(cmd.Context(), "GET", "/v1/me", nil, nil, &me); err != nil {
					return err
				}
				if me.Token.Kind != string(domain.TokenHuman) {
					return errors.New(errmsg.LoginNeedsHuman)
				}
				login.Token, user = secret, me.User
			default:
				return fmt.Errorf(errmsg.LoginSecretInvalid, domain.InvitePrefix, domain.TokenPrefix)
			}

			if saved.Issued && saved.Token != login.Token {
				if err := revokeLogin(cmd.Context(), saved); err != nil {
					a.warnf(cmd, "the token of your previous login to %s could not be revoked, so it stays valid until it expires: %v", saved.URL, err)
				}
			}
			if err := bootstrap.WriteHubLogin(a.home, login); err != nil {
				return err
			}
			if err := a.printf("Logged in to %s as %s <%s>.\n", login.URL, user.Name, user.Email); err != nil {
				return err
			}
			if expires != nil {
				if err := a.printf("This machine's token expires on %s.\n", expires.Local().Format(time.DateOnly)); err != nil {
					return err
				}
			}
			if a.getenv("DOLPHIN_URL") != "" || a.getenv("DOLPHIN_TOKEN") != "" {
				a.warnf(cmd, "DOLPHIN_URL or DOLPHIN_TOKEN is set, and takes precedence over this login; unset it to use the login")
			}
			return a.printf("\nNext: dolphin connect\n")
		},
	}
	cmd.Flags().IntVar(&days, "days", defaultLoginDays, "lifetime in days of the token an invite code or single sign-on gives")
	cmd.Flags().BoolVar(&sso, "sso", false, "sign in with the hub's single sign-on, in a browser")
	return cmd
}

func (a *app) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign out of the team hub",
		Long: `logout forgets the hub you logged in to and revokes the token login
issued. Commands then use the local store, if you set one up with
` + "`dolphin init`" + `. Agents you connected keep their own tokens; run
` + "`dolphin disconnect`" + ` first to remove those too.`,
		GroupID: groupSetup,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			saved, err := bootstrap.ReadHubLogin(a.home)
			if err != nil {
				if err := bootstrap.RemoveHubLogin(a.home); err != nil {
					return err
				}
				return a.printf("Removed %s, which was not valid.\n", bootstrap.LoginPath(a.home))
			}
			if saved.URL == "" {
				return a.printf("You are not logged in to a hub.\n")
			}
			if saved.Issued {
				if err := revokeLogin(cmd.Context(), saved); err != nil {
					a.warnf(cmd, "the token could not be revoked, so it stays valid until it expires: %v", err)
				}
			}
			if err := bootstrap.RemoveHubLogin(a.home); err != nil {
				return err
			}
			if err := a.printf("Logged out of %s.\n", saved.URL); err != nil {
				return err
			}
			if !saved.Issued {
				return a.printf("The token you logged in with is still valid; revoke it with dolphin token revoke if you no longer use it.\n")
			}
			return nil
		},
	}
}

// revokeLogin revokes the token of a saved login, using that token. A
// token the hub no longer accepts needs no revoking.
func revokeLogin(ctx context.Context, l bootstrap.HubLogin) error {
	c, err := newClient(l.URL, l.Token)
	if err != nil {
		return err
	}
	var me dto.Me
	err = c.do(ctx, "GET", "/v1/me", nil, nil, &me)
	if isUnauthenticated(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return c.do(ctx, "DELETE", "/v1/tokens/"+url.PathEscape(me.Token.ID), nil, nil, nil)
}

// readSecret reads an invite code or token: without echo from a terminal,
// or as the first line of piped input.
func readSecret(cmd *cobra.Command, prompt string) (string, error) {
	in := cmd.InOrStdin()
	var secret string
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), prompt)
		raw, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		secret = string(raw)
	} else {
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		secret = line
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return "", errors.New(errmsg.LoginNoSecret)
	}
	return secret, nil
}

// warnIfPlainHTTP warns when a token would cross the network unencrypted.
func (a *app) warnIfPlainHTTP(cmd *cobra.Command, base string) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" {
		return
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return
	}
	a.warnf(cmd, "%s is not HTTPS, so your token crosses the network unencrypted", base)
}

// warnf writes a warning to standard error.
func (a *app) warnf(cmd *cobra.Command, format string, args ...any) {
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: "+format+"\n", args...)
}
