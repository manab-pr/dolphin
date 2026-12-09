package main

import (
	"strings"
	"testing"
)

func TestDismissSeveralAndDuplicates(t *testing.T) {
	m := newFakeMachine(t)
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	id := func(out string) string {
		return strings.TrimSuffix(strings.Fields(strings.TrimPrefix(out, "Saved note "))[0], ".")
	}
	first := id(mustRun(t, m, "note", "The staging database resets on Sundays."))
	mustRun(t, m, "note", "the staging database   resets on sundays")
	mustRun(t, m, "note", "The staging database resets on Sundays!")
	a := id(mustRun(t, m, "note", "Deploys freeze on Fridays"))
	b := id(mustRun(t, m, "note", "The cache is Redis"))
	mustRun(t, m, "note", "Logs are kept 30 days")

	out := mustRun(t, m, "notes", "--duplicates")
	if !strings.Contains(out, "3 times: The staging database resets on Sundays.") || !strings.Contains(out, first) ||
		strings.Count(out, "would be dismissed") != 2 || strings.Count(out, "(stays)") != 1 {
		t.Fatalf("duplicates = %s", out)
	}
	if out := mustRun(t, m, "dismiss", "--duplicates"); !strings.Contains(out, "Dismissed 2 notes.") {
		t.Fatalf("dismiss --duplicates = %s", out)
	}
	// The earliest stays.
	if out := mustRun(t, m, "notes"); !strings.Contains(out, first) || strings.Count(strings.ToLower(out), "staging database") != 1 {
		t.Errorf("after dismissing duplicates = %s", out)
	}
	if out := mustRun(t, m, "dismiss", "--duplicates"); !strings.Contains(out, "No note repeats another.") {
		t.Errorf("second run = %s", out)
	}
	if out := mustRun(t, m, "dismiss", a, b, "--reason", "no longer true"); !strings.Contains(out, "Dismissed 2 notes.") {
		t.Fatalf("dismiss two = %s", out)
	}
	if out := mustRun(t, m, "notes"); strings.Contains(out, "Fridays") || strings.Contains(out, "Redis") || !strings.Contains(out, "Logs are kept") {
		t.Errorf("after dismissing two = %s", out)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"dismiss"}, "name the notes to dismiss"},
		{[]string{"dismiss", first, "--duplicates"}, "not both"},
		{[]string{"dismiss", first, "not-an-id"}, "invalid"},
	} {
		if _, err := runLocal(t, m, nil, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v", c.args, err)
		}
	}
	// A refused call dismissed nothing.
	if out := mustRun(t, m, "notes"); !strings.Contains(out, first) {
		t.Errorf("a refused dismissal took a note: %s", out)
	}
}
