package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
)

func TestMigrate(t *testing.T) {
	m := newFakeMachine(t)
	home := filepath.Join(t.TempDir(), "store")
	local := map[string]string{"DOLPHIN_HOME": home}
	solo := func(args ...string) string {
		t.Helper()
		out, err := runLocal(t, m, local, args...)
		if err != nil {
			t.Fatalf("dolphin %v: %v\n%s", args, err, out)
		}
		return out
	}
	hubEnv := map[string]string{"DOLPHIN_HOME": home, "DOLPHIN_TOKEN": "tok", "DOLPHIN_PROJECT": "core"}

	// Nothing on this machine yet.
	if out, err := runWith(t, &fakeHub{t: t}, hubEnv, m.sys, "migrate"); err == nil || !strings.Contains(err.Error(), "never set up on this machine") {
		t.Fatalf("without a local store: %v\n%s", err, out)
	}
	solo("init", "--name", "Solo Dev", "--email", "solo@example.com")
	// No hub: there is nowhere to send it.
	if _, err := runLocal(t, m, local, "migrate"); err == nil || !strings.Contains(err.Error(), "log in first") {
		t.Fatalf("without a hub: %v", err)
	}
	for _, name := range []string{"errors", "deploy"} {
		file := filepath.Join(t.TempDir(), name+".md")
		if err := os.WriteFile(file, []byte("# "+name+"\n\nText about "+name+".\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out := solo("push", file, "--title", "On "+name, "--type", "runbook", "--tags", "ops", "--pin")
		solo("approve", strings.Fields(strings.TrimPrefix(out, "Proposal "))[0])
	}
	solo("note", "The staging database resets on Sundays")
	solo("note", "Deploys freeze on Fridays")

	hub := &fakeHub{t: t, notes: []dto.Note{{ID: "n0", Text: "Deploys freeze on Fridays"}}}
	out, err := runWith(t, hub, hubEnv, m.sys, "migrate", "--dry-run")
	if err != nil || !strings.Contains(out, "Would propose 2 documents (2 new, 0 changed); 1 notes to add, 1 already there.") || !strings.Contains(out, "Nothing was sent.") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	for _, r := range hub.requests {
		if strings.HasPrefix(r, "POST") {
			t.Errorf("a dry run sent %s", r)
		}
	}

	hub = &fakeHub{t: t, notes: []dto.Note{{ID: "n0", Text: "Deploys freeze on Fridays"}}}
	// A token given for the hub is not tried on the local store.
	out, err = runWith(t, hub, map[string]string{"DOLPHIN_HOME": home}, m.sys, "migrate", "--token", "tok", "-p", "core")
	if err != nil || !strings.Contains(out, "Proposed 2 documents (2 new, 0 changed); 1 notes to add, 1 already there.") || !strings.Contains(out, "dolphin connect -p core") {
		t.Fatalf("migrate: %v\n%s", err, out)
	}
	var proposals []dto.ProposeRequest
	for i, r := range hub.requests {
		if r == "POST /v1/projects/core/proposals" {
			var req dto.ProposeRequest
			if err := json.Unmarshal([]byte(hub.bodies[i]), &req); err != nil {
				t.Fatal(err)
			}
			proposals = append(proposals, req)
		}
	}
	if len(proposals) != 2 {
		t.Fatalf("proposals = %+v", proposals)
	}
	for _, p := range proposals {
		if p.Action != "create" || !strings.HasPrefix(p.Title, "On ") || p.Type != "runbook" || strings.Join(p.Tags, ",") != "ops" ||
			p.Pinned == nil || !*p.Pinned || !strings.Contains(p.Body, "Text about") || !strings.Contains(p.Rationale, "dolphin migrate") {
			t.Errorf("proposal = %+v", p)
		}
	}
	if len(hub.notes) != 2 || hub.notes[1].Text != "The staging database resets on Sundays" {
		t.Errorf("notes on the hub = %+v", hub.notes)
	}
	// The local store is as it was.
	if docs := solo("docs"); !strings.Contains(docs, "errors.md") || !strings.Contains(docs, "deploy.md") {
		t.Errorf("local documents after migrating = %s", docs)
	}
	out, err = runWith(t, hub, hubEnv, m.sys, "migrate", "--no-notes", "--dry-run")
	if err != nil || !strings.Contains(out, "0 notes to add, 0 already there") {
		t.Errorf("--no-notes: %v\n%s", err, out)
	}
	// Again: the notes are there now, and none is added twice.
	if out, err = runWith(t, hub, hubEnv, m.sys, "migrate"); err != nil || !strings.Contains(out, "0 notes to add, 2 already there") || len(hub.notes) != 2 {
		t.Errorf("second run: %v\n%s", err, out)
	}
}
