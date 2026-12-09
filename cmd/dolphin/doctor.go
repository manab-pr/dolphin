package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// How a check came out.
const (
	checkOK   = "ok"
	checkWarn = "warn"
	checkFail = "FAIL"
)

// tokenExpiresSoon is how close to its end a token is worth a warning.
const tokenExpiresSoon = 14 * 24 * time.Hour

// doctorTimeout bounds each request doctor makes: a hub that does not
// answer is a finding, not something to wait for.
const doctorTimeout = 10 * time.Second

// checkup collects what doctor finds.
type checkup struct {
	a      *app
	failed int
}

// report prints one finding, and under it what to run to fix it.
func (c *checkup) report(outcome, text, fix string) {
	if outcome == checkFail {
		c.failed++
	}
	_ = c.a.printf("%-4s  %s\n", outcome, text)
	if fix != "" {
		_ = c.a.printf("      fix: %s\n", fix)
	}
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the connection to the hub, your token and your agents",
		Long: `Check, in order: which hub dolphin uses and why, that the hub answers,
that your token is accepted and when it expires, the projects you can
reach, and for each AI agent on this machine whether it has a token that
works. Under each problem it prints what to run to fix it.

doctor changes nothing. It exits with an error when a check failed.`,
		GroupID: groupSetup,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := &checkup{a: a}
			c.report(checkOK, "dolphin "+version, "")
			if a.url == "" {
				c.local(cmd)
			} else {
				c.hub(cmd)
			}
			if c.failed > 0 {
				return fmt.Errorf(errmsg.DoctorFailed, c.failed)
			}
			return a.printf("\nEverything checked is in order.\n")
		},
	}
}

// local checks local mode.
func (c *checkup) local(cmd *cobra.Command) {
	a := c.a
	if _, err := os.Stat(bootstrap.LoginPath(a.home)); err == nil {
		// A login that could not be read leaves dolphin in local mode,
		// which is rarely what its owner wants.
		if _, err := bootstrap.ReadHubLogin(a.home); err != nil {
			c.report(checkFail, "the saved login cannot be read: "+err.Error(), "dolphin login <hub-url>")
		}
	}
	client, err := a.localClient(cmd)
	if err != nil {
		c.report(checkFail, "no hub is set and the local store in "+a.home+" does not open: "+err.Error(),
			"dolphin login <hub-url>   (your team's hub), or: dolphin init   (on your own)")
		return
	}
	c.report(checkOK, "local mode: the store in "+a.home+" opens", "")
	ctx, cancel := context.WithTimeout(cmd.Context(), doctorTimeout)
	defer cancel()
	var docs dto.DocumentList
	if err := client.do(ctx, "GET", projectPath(bootstrap.LocalProject, "/documents"), nil, nil, &docs); err != nil {
		c.report(checkFail, "the local store does not answer: "+err.Error(), "")
		return
	}
	c.report(checkOK, fmt.Sprintf("%d approved documents", len(docs.Items)), "")
	installed := 0
	for _, k := range agentKinds {
		if k.installed(a.sys) {
			installed++
			c.report(checkOK, k.name+" is installed; dolphin connect "+k.id+" points it at the local store", "")
		}
	}
	if installed == 0 {
		c.report(checkWarn, "none of the agents dolphin knows is installed here", "")
	}
}

// hub checks the connection to a team hub.
func (c *checkup) hub(cmd *cobra.Command) {
	a := c.a
	base := hubBase(a.url)
	c.report(checkOK, "hub: "+base+" ("+c.source("url", "DOLPHIN_URL")+")", "")
	anon, err := newAnonymousClient(base, "")
	if err != nil {
		c.report(checkFail, err.Error(), "dolphin login <hub-url>")
		return
	}
	if strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "http://localhost") && !strings.HasPrefix(base, "http://127.0.0.1") {
		c.report(checkWarn, "the hub's address is plain http: your token crosses the network unencrypted", "")
	}
	get := func(cl *client, path string, out any) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), doctorTimeout)
		defer cancel()
		return cl.do(ctx, "GET", path, nil, nil, out)
	}
	started := time.Now()
	if err := get(anon, "/healthz", nil); err != nil {
		c.report(checkFail, "the hub does not answer: "+err.Error(), "check the address and your network; the hub's admin can check that it runs")
		return
	}
	c.report(checkOK, fmt.Sprintf("the hub answers (%d ms)", time.Since(started).Milliseconds()), "")
	if err := get(anon, "/readyz", nil); err != nil {
		c.report(checkFail, "the hub runs but is not ready, usually because it cannot reach its database: "+err.Error(), "tell the hub's admin")
		return
	}

	login := "dolphin login " + base
	if a.token == "" {
		c.report(checkFail, "no token for this hub", login)
		return
	}
	authed, err := newClient(base, a.token)
	if err != nil {
		c.report(checkFail, err.Error(), login)
		return
	}
	var me dto.Me
	switch err := get(authed, "/v1/me", &me); {
	case isUnauthenticated(err):
		c.report(checkFail, "the hub refuses your token ("+c.source("token", "DOLPHIN_TOKEN")+"): it expired, was revoked, or belongs to another hub", login)
		return
	case err != nil:
		c.report(checkFail, "asking the hub who you are failed: "+err.Error(), "")
		return
	}
	c.report(checkOK, fmt.Sprintf("signed in as %s <%s> with the %s token %q (%s)",
		me.User.Name, me.User.Email, me.Token.Kind, me.Token.Label, c.source("token", "DOLPHIN_TOKEN")), "")

	var tokens dto.List[dto.Token]
	if err := get(authed, "/v1/tokens", &tokens); err != nil {
		c.report(checkWarn, "could not list your tokens: "+err.Error(), "")
	}
	now := time.Now()
	if at := slices.IndexFunc(tokens.Items, func(t dto.Token) bool { return t.ID == me.Token.ID }); at >= 0 {
		c.expiry("your token", tokens.Items[at], now, login)
	}

	var projects dto.List[dto.Project]
	switch err := get(authed, "/v1/projects", &projects); {
	case err != nil:
		c.report(checkFail, "could not list your projects: "+err.Error(), "")
	case len(projects.Items) == 0:
		c.report(checkWarn, "you are in no project yet, so there is nothing to read", "ask an admin to add you to a project")
	default:
		slugs := make([]string, 0, len(projects.Items))
		for _, p := range projects.Items {
			slugs = append(slugs, p.Slug)
		}
		c.report(checkOK, "projects: "+strings.Join(slugs, ", "), "")
		if a.project != "" && !slices.Contains(slugs, a.project) {
			c.report(checkFail, fmt.Sprintf("the project %q (%s) is not one of yours", a.project, c.source("project", "DOLPHIN_PROJECT")),
				"use one of the projects above, or ask an admin to add you")
		}
	}
	if me.Token.Kind != "human" {
		c.report(checkWarn, "this is an agent token, so the agents on this machine were not checked", login)
		return
	}
	c.agents(tokens.Items, now)
}

// expiry reports when a token stops working.
func (c *checkup) expiry(what string, t dto.Token, now time.Time, fix string) {
	switch {
	case t.ExpiresAt == nil:
		c.report(checkOK, what+" does not expire", "")
	case t.ExpiresAt.Sub(now) < tokenExpiresSoon:
		c.report(checkWarn, fmt.Sprintf("%s expires in %s, on %s", what, days(t.ExpiresAt.Sub(now)), t.ExpiresAt.Format(time.DateOnly)), fix)
	default:
		c.report(checkOK, fmt.Sprintf("%s expires on %s", what, t.ExpiresAt.Format(time.DateOnly)), "")
	}
}

// agents checks, for each agent installed here, that the hub has a token
// for it that works: the one dolphin connect issued on this machine.
//
// It asks the hub, and does not read the agents' own configuration, which
// each keeps in its own way. An agent whose configuration was edited by
// hand can therefore pass here and still fail.
func (c *checkup) agents(tokens []dto.Token, now time.Time) {
	a := c.a
	installed := 0
	for _, k := range agentKinds {
		if !k.installed(a.sys) {
			continue
		}
		installed++
		connect := "dolphin connect " + k.id
		prefix := a.machine() + " " + k.id
		var mine []dto.Token
		for _, t := range tokens {
			if t.Kind == "agent" && (t.Label == prefix || strings.HasPrefix(t.Label, prefix+" ")) {
				mine = append(mine, t)
			}
		}
		usable := func(t dto.Token) bool { return t.RevokedAt == nil && (t.ExpiresAt == nil || t.ExpiresAt.After(now)) }
		at := slices.IndexFunc(mine, usable)
		switch {
		case len(mine) == 0:
			c.report(checkWarn, k.name+" is installed but not connected from this machine", connect)
		case at < 0:
			c.report(checkFail, k.name+": its token expired or was revoked, so it cannot reach the hub", connect)
		default:
			t := mine[at]
			used := "never used"
			if t.LastUsedAt != nil {
				used = "last used " + t.LastUsedAt.Format(time.DateOnly)
			}
			c.report(checkOK, fmt.Sprintf("%s: connected with the token %q, %s", k.name, t.Label, used), "")
			if t.ExpiresAt != nil && t.ExpiresAt.Sub(now) < tokenExpiresSoon {
				c.expiry(k.name+"'s token", t, now, connect)
			}
		}
	}
	if installed == 0 {
		c.report(checkWarn, "none of the agents dolphin knows is installed here", "")
	}
}

// source says where a setting came from: the flag, the environment, or
// dolphin login.
func (c *checkup) source(flag, env string) string {
	given := map[string]string{"url": c.a.flagURL, "token": c.a.flagToken, "project": c.a.flagProject}[flag]
	switch {
	case given != "":
		return "from --" + flag
	case c.a.getenv(env) != "":
		return "from " + env
	}
	return "from dolphin login"
}

// days says a duration in whole days.
func days(d time.Duration) string {
	n := int(d / (24 * time.Hour))
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}
