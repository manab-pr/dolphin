package bootstrap_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
)

func openLocal(t *testing.T, home string) *bootstrap.App {
	t.Helper()
	app, err := bootstrap.OpenLocal(t.Context(), home, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

// connectAgent serves an agent over pipes, as `dolphin mcp` does over
// standard input and output, and returns the agent's session.
func connectAgent(t *testing.T, app *bootstrap.App, secret string) *sdk.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- app.ServeMCPStdio(ctx, secret, toServer, fromServer) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "test-agent", Version: "1"}, nil)
	session, err := client.Connect(ctx, &sdk.IOTransport{Reader: toClient, Writer: fromClient}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
		// The server stops once the client hangs up; how is not under test.
		if err := <-done; err != nil {
			t.Logf("MCP server stopped: %v", err)
		}
	})
	return session
}

func callTool(t *testing.T, s *sdk.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := s.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		t.Fatalf("%s failed: %s", name, text)
	}
	return text
}

// Two Apps on one directory stand for two processes: an agent's
// `dolphin mcp` and the person's CLI.
func TestLocalModeSharesOneStoreBetweenProcesses(t *testing.T) {
	home := t.TempDir()
	agentProc, cliProc := openLocal(t, home), openLocal(t, home)
	ctx := t.Context()

	if cliProc.LocalSetUp() {
		t.Fatal("set up before InitLocal")
	}
	created, err := cliProc.InitLocal(ctx, "Solo", "solo@example.com")
	if err != nil || !created {
		t.Fatalf("InitLocal = %t, %v", created, err)
	}
	if created, err := agentProc.InitLocal(ctx, "Other", "other@example.com"); err != nil || created {
		t.Fatalf("second InitLocal = %t, %v; want it to see the first", created, err)
	}

	secret, err := agentProc.LocalAgentToken(ctx, "codex")
	if err != nil {
		t.Fatal(err)
	}
	again, err := cliProc.LocalAgentToken(ctx, "codex")
	if err != nil || again != secret {
		t.Fatalf("the agent's token changed between processes: %v", err)
	}

	agent := connectAgent(t, agentProc, secret)
	callTool(t, agent, "add_note", map[string]any{"text": "The staging database resets every Sunday"})
	out := callTool(t, agent, "propose_change", map[string]any{
		"action": "create", "path": "runbooks/staging.md", "title": "Staging", "type": "runbook",
		"body": "# Staging\n\nIt resets every Sunday.\n", "rationale": "from a note",
	})
	if !strings.Contains(out, "pending human review") {
		t.Fatalf("propose = %q", out)
	}

	// The person approves in the other process.
	human, err := cliProc.LocalHumanToken()
	if err != nil {
		t.Fatal(err)
	}
	p, err := cliProc.Access.Authenticate(ctx, human)
	if err != nil {
		t.Fatal(err)
	}
	proposals, err := cliProc.Knowledge.ListProposals(ctx, p, bootstrap.LocalProject, domain.ProposalFilter{Limit: 10})
	if err != nil || len(proposals) != 1 {
		t.Fatalf("proposals = %v, %v", proposals, err)
	}
	if _, err := cliProc.Knowledge.Approve(ctx, p, proposals[0].ID, ""); err != nil {
		t.Fatalf("approve own proposal in local mode: %v", err)
	}

	// The agent sees the approved runbook and the note at once.
	out = callTool(t, agent, "get_context", map[string]any{"task": "reset the staging database on Sunday"})
	for _, want := range []string{"projects/default/runbooks/staging.md@", "The staging database resets every Sunday"} {
		if !strings.Contains(out, want) {
			t.Errorf("context lacks %q:\n%s", want, out)
		}
	}

	// An agent's token never approves.
	ap, err := agentProc.Access.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	_, err = agentProc.Knowledge.Propose(ctx, ap, knowledge.ProposeInput{
		Project: bootstrap.LocalProject, Kind: domain.ProposeCreate, Path: "x.md", Title: "X", Type: domain.DocReference, Body: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := agentProc.Knowledge.ListProposals(ctx, ap, bootstrap.LocalProject, domain.ProposalFilter{Status: domain.ProposalPending, Limit: 10})
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %v, %v", pending, err)
	}
	if _, err := agentProc.Knowledge.Approve(ctx, ap, pending[0].ID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent approval: err = %v, want forbidden", err)
	}

	// Forgetting the agent revokes its token.
	if forgot, err := cliProc.ForgetLocalAgent(ctx, "codex"); err != nil || !forgot {
		t.Fatalf("forget = %t, %v", forgot, err)
	}
	if _, err := agentProc.Access.Authenticate(ctx, secret); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("revoked agent token: err = %v", err)
	}
}

func TestLocalModeRefusesToReinitialiseOverData(t *testing.T) {
	home := t.TempDir()
	app := openLocal(t, home)
	if _, err := app.InitLocal(t.Context(), "Solo", "solo@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	_, err := app.InitLocal(t.Context(), "Solo", "solo@example.com")
	if err == nil || !strings.Contains(err.Error(), "already holds data") {
		t.Errorf("err = %v", err)
	}
}
