// Command dolphin is the command-line client for the context hub. It talks
// to the hub's REST API with a token, so it works from any machine that can
// reach the hub.
//
// Configuration:
//
//	DOLPHIN_URL      the hub's address (default http://localhost:8080)
//	DOLPHIN_TOKEN    your token (required)
//	DOLPHIN_PROJECT  the project to use when --project is not given
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

const usage = `usage: dolphin <command> [arguments] [flags]

Knowledge
  docs                       list approved documents   [--type T] [--tag X]
  doc <id|path>              print a document           [--revision R]
  push <file.md>             propose a new document     --title T --type T [--path P] [--tags a,b] [--pin] [--owner O] [--rationale R]
  push <file.md> --id ID     propose a new version of a document (other flags optional)
  rm <id>                    propose deleting a document [--rationale R]
  search <query>             search approved documents  [--notes]

Review
  proposals                  list proposals             [--status pending|approved|rejected|withdrawn]
  review <proposal-id>       show a proposal and its diff
  approve <proposal-id>      approve it                 [--note N]
  reject <proposal-id>       reject it                  --reason R
  withdraw <proposal-id>     withdraw your own proposal

Notes
  notes                      list notes                 [--status active|dismissed|promoted]
  note <text>                add a note                 [--tags a,b]
  dismiss <note-id>          dismiss a note             [--reason R]

Access
  whoami                     show who the token belongs to
  projects                   list your projects
  token issue                issue a token              --kind agent|human --label L [--project P] [--days N] [--user ID]
  token list                 list your tokens
  token revoke <token-id>    revoke a token

Every project-level command takes --project, or uses DOLPHIN_PROJECT.
Set DOLPHIN_URL and DOLPHIN_TOKEN first.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Getenv)
	stop()
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "dolphin:", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, getenv func(string) string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(stdout, usage)
		if len(args) == 0 {
			return flag.ErrHelp
		}
		return err
	}
	c, err := newClient(getenv)
	if err != nil {
		return err
	}
	cli := &cli{c: c, out: stdout, defaultProject: getenv("DOLPHIN_PROJECT")}

	command, rest := args[0], args[1:]
	if command == "token" {
		if len(rest) == 0 {
			return errors.New("token needs a subcommand: issue, list or revoke")
		}
		command, rest = "token "+rest[0], rest[1:]
	}
	handler, ok := cli.commands()[command]
	if !ok {
		_, _ = fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}
	return handler(ctx, rest)
}

// flags parses flags that may appear before, between or after positional
// arguments, and returns the positional arguments.
func flags(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

// exactly checks the number of positional arguments.
func exactly(n int, args []string, what string) error {
	if len(args) != n {
		if n == 0 {
			return fmt.Errorf("unexpected argument %q", args[0])
		}
		return fmt.Errorf("expected %s", what)
	}
	return nil
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
