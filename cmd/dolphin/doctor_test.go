package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/bootstrap"
)

func TestDoctorOnAHealthyHub(t *testing.T) {
	now := time.Now()
	hub := &fakeHub{t: t, projects: []dto.Project{{Slug: "core"}, {Slug: "web"}}, tokens: []dto.Token{
		{ID: "login", Kind: "human", Label: "laptop", ExpiresAt: new(now.Add(60 * 24 * time.Hour))},
		{ID: "a1", Kind: "agent", Label: "mbp claude", RevokedAt: new(now)},
		{ID: "a2", Kind: "agent", Label: "mbp claude", LastUsedAt: new(now)},
		{ID: "a3", Kind: "agent", Label: "other-machine codex"},
	}}
	m := newFakeMachine(t, "claude", "codex")
	out, err := runWith(t, hub, map[string]string{"DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}, m.sys, "doctor")
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	for _, want := range []string{
		"(from DOLPHIN_URL)", "the hub answers", `signed in as Ada <ada@acme.test> with the human token "laptop" (from DOLPHIN_TOKEN)`,
		"your token expires on ", "projects: core, web",
		`Claude Code: connected with the token "mbp claude", last used `,
		"Codex is installed but not connected from this machine", "fix: dolphin connect codex",
		"Everything checked is in order.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "tok\n") || strings.Contains(out, "Bearer") {
		t.Errorf("doctor prints the token:\n%s", out)
	}
	if len(m.commands) != 0 {
		t.Errorf("doctor ran %v; it must change nothing", m.commands)
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	soon := time.Now().Add(3*24*time.Hour + time.Hour)
	past := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name string
		hub  *fakeHub
		env  map[string]string
		args []string
		want []string
	}{
		{"no token", &fakeHub{}, nil, []string{"doctor"}, []string{"FAIL  no token for this hub", "fix: dolphin login http://127.0.0.1"}},
		{"refused token", &fakeHub{}, map[string]string{"DOLPHIN_TOKEN": "old"}, []string{"doctor"},
			[]string{"the hub refuses your token (from DOLPHIN_TOKEN)", "fix: dolphin login http://"}},
		{"not ready", &fakeHub{notReady: true}, map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"doctor"},
			[]string{"the hub runs but is not ready", "tell the hub's admin"}},
		{"expiring, no project", &fakeHub{tokens: []dto.Token{{ID: "login", Kind: "human", ExpiresAt: &soon}}},
			map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"doctor"},
			[]string{"warn  your token expires in 3 days", "you are in no project yet", "ask an admin to add you"}},
		{"wrong project", &fakeHub{projects: []dto.Project{{Slug: "core"}}}, map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"doctor", "-p", "cor"},
			[]string{`the project "cor" (from --project) is not one of yours`}},
		{"dead agent token", &fakeHub{projects: []dto.Project{{Slug: "core"}}, tokens: []dto.Token{{ID: "a1", Kind: "agent", Label: "mbp claude", ExpiresAt: &past}}},
			map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"doctor"},
			[]string{"FAIL  Claude Code: its token expired or was revoked", "fix: dolphin connect claude"}},
		{"agent token", &fakeHub{meKind: "agent", projects: []dto.Project{{Slug: "core"}}}, map[string]string{"DOLPHIN_TOKEN": "tok"}, []string{"doctor"},
			[]string{"this is an agent token, so the agents on this machine were not checked"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.hub.t = t
			out, err := runWith(t, c.hub, c.env, newFakeMachine(t, "claude").sys, c.args...)
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Errorf("doctor lacks %q:\n%s", want, out)
				}
			}
			if failed := strings.Contains(out, "FAIL"); failed != (err != nil) {
				t.Errorf("err = %v, but the output is:\n%s", err, out)
			}
		})
	}
}

func TestDoctorWhenTheHubIsGone(t *testing.T) {
	m := newFakeMachine(t)
	env := map[string]string{"DOLPHIN_URL": "http://127.0.0.1:1", "DOLPHIN_TOKEN": "tok", "DOLPHIN_HOME": t.TempDir()}
	out, err := runLocal(t, m, env, "doctor")
	if err == nil || !strings.Contains(out, "FAIL  the hub does not answer") || !strings.Contains(err.Error(), "1 checks failed") {
		t.Errorf("err = %v\n%s", err, out)
	}
}

func TestDoctorInLocalMode(t *testing.T) {
	m := newFakeMachine(t, "claude")
	out, err := runLocal(t, m, nil, "doctor")
	if err == nil || !strings.Contains(out, "does not open") || !strings.Contains(out, "dolphin init") {
		t.Fatalf("before init: err = %v\n%s", err, out)
	}
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	out = mustRun(t, m, "doctor")
	for _, want := range []string{"local mode: the store in ", "0 approved documents", "Claude Code is installed"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	// A login file that cannot be read is why someone lands in local mode.
	if err := os.WriteFile(bootstrap.LoginPath(m.sys.defaultHome()), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = runLocal(t, m, nil, "doctor")
	if err == nil || !strings.Contains(out, "the saved login cannot be read") || !strings.Contains(out, "fix: dolphin login <hub-url>") {
		t.Errorf("broken login: err = %v\n%s", err, out)
	}
}
