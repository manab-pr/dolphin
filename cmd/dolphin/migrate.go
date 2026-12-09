package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// maxMigrateNotes bounds the notes one run reads from each side.
const maxMigrateNotes = 2000

func (a *app) migrateCmd() *cobra.Command {
	var dryRun, skipNotes bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Send this machine's local store to a project on your team's hub",
		Long: `Send what you gathered on your own to a team hub: the local store's
approved documents as proposals to the project, which an approver there
reviews, and its active notes as notes.

Log in to the hub first, then name the project. The local store is read
and never changed, so you can go on using it, and run this again: a
document the project already has is left alone, one that differs becomes a
proposal to update it, and a note the project already has is not added
twice. Only the current documents go; who approved what on this machine
stays here.

Afterwards run dolphin connect, which points your agents at the hub.`,
		Example: `  dolphin login https://hub.example.com
  dolphin migrate -p backend --dry-run
  dolphin migrate -p backend`,
		GroupID: groupSetup,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.local != nil || a.url == "" {
				return errors.New(errmsg.MigrateNeedsHub)
			}
			if a.project == "" {
				return errors.New(errmsg.ProjectNotSet)
			}
			project, hub := a.project, a.client
			local, err := a.localStore(cmd)
			if err != nil {
				return fmt.Errorf(errmsg.MigrateNoLocal, a.home, err)
			}
			ctx := cmd.Context()

			var mine dto.DocumentList
			if err := local.do(ctx, "GET", projectPath(bootstrap.LocalProject, "/documents"), nil, nil, &mine); err != nil {
				return err
			}
			var theirs dto.DocumentList
			if err := hub.do(ctx, "GET", projectPath(project, "/documents"), nil, nil, &theirs); err != nil {
				return err
			}
			var pending dto.List[dto.Proposal]
			if err := hub.do(ctx, "GET", projectPath(project, "/proposals"), url.Values{"status": {"pending"}, "limit": {"200"}}, nil, &pending); err != nil {
				return err
			}
			waiting := map[string]bool{}
			for _, p := range pending.Items {
				waiting[p.Document.Path] = true
			}
			counts := map[string]int{}
			failed := 0
			rows := make([][]string, 0, len(mine.Items))
			for _, d := range mine.Items {
				var v dto.DocumentView
				if err := local.do(ctx, "GET", projectPath(bootstrap.LocalProject, "/documents/"+url.PathEscape(d.ID)), nil, nil, &v); err != nil {
					return err
				}
				doc := v.Document
				f := importFile{
					source: doc.Path, path: doc.Path, title: doc.Title, docType: doc.Type, body: doc.Body, tags: doc.Tags, pinned: doc.Pinned,
					why: "From a local store, with dolphin migrate.",
				}
				action, detail, err := a.importOne(ctx, project, f, theirs.Items, waiting, nil, dryRun)
				if err != nil {
					action, detail = importSkipped, err.Error()
					failed++
				}
				counts[action]++
				rows = append(rows, []string{doc.Path, doc.Type, action, detail})
			}
			if err := a.table([]string{"DOCUMENT", "TYPE", "", ""}, rows); err != nil {
				return err
			}
			proposed := counts[importCreate] + counts[importUpdate]

			added, known := 0, 0
			if !skipNotes {
				if added, known, err = migrateNotes(ctx, local, hub, project, dryRun); err != nil {
					return err
				}
			}
			verb := "Proposed"
			if dryRun {
				verb = "Would propose"
			}
			if err := a.printf("\n%s %d documents (%d new, %d changed); %d notes to add, %d already there.\n",
				verb, proposed, counts[importCreate], counts[importUpdate], added, known); err != nil {
				return err
			}
			if failed > 0 {
				return fmt.Errorf(errmsg.ImportSomeRefused, failed)
			}
			if dryRun {
				return a.printf("Nothing was sent.\n")
			}
			return a.printf("\nAn approver reviews the documents with dolphin proposals -p %s.\nPoint your agents at the hub with:\n\n  dolphin connect -p %s\n", project, project)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be sent and send nothing")
	cmd.Flags().BoolVar(&skipNotes, "no-notes", false, "send the documents only")
	return cmd
}

// migrateNotes adds the local store's active notes to the hub's project,
// oldest first, leaving out the ones whose text is there already. It
// returns how many it added, or would, and how many were there.
func migrateNotes(ctx context.Context, local, hub *client, project string, dryRun bool) (added, known int, err error) {
	mine, err := activeNotes(ctx, local, bootstrap.LocalProject)
	if err != nil {
		return 0, 0, err
	}
	theirs, err := activeNotes(ctx, hub, project)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]bool{}
	for _, n := range theirs {
		have[strings.TrimSpace(n.Text)] = true
	}
	for i := len(mine) - 1; i >= 0; i-- {
		n := mine[i]
		text := strings.TrimSpace(n.Text)
		if have[text] {
			known++
			continue
		}
		have[text] = true
		added++
		if dryRun {
			continue
		}
		if err := hub.do(ctx, "POST", projectPath(project, "/notes"), nil, dto.AddNoteRequest{Text: n.Text, Tags: n.Tags}, nil); err != nil {
			return added - 1, known, err
		}
	}
	return added, known, nil
}

// activeNotes lists a project's active notes, newest first.
func activeNotes(ctx context.Context, c *client, project string) ([]dto.Note, error) {
	var out []dto.Note
	q := url.Values{"status": {"active"}, "limit": {"100"}}
	for len(out) < maxMigrateNotes {
		var page dto.List[dto.Note]
		if err := c.do(ctx, "GET", projectPath(project, "/notes"), q, nil, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(page.Items) < 100 {
			break
		}
		q.Set("before", page.Items[len(page.Items)-1].ID)
	}
	return out, nil
}

// localStore is a client for the local store as its owner, whatever token
// the command line gives for the hub.
func (a *app) localStore(cmd *cobra.Command) (*client, error) {
	l, err := a.openLocal(cmd)
	if err != nil {
		return nil, err
	}
	token, err := l.LocalHumanToken()
	if errors.Is(err, bootstrap.ErrLocalNotSetUp) {
		return nil, errors.New(errmsg.MigrateLocalEmpty)
	}
	if err != nil {
		return nil, err
	}
	c, err := newClient("http://dolphin.local", token)
	if err != nil {
		return nil, err
	}
	c.http = &http.Client{Transport: handlerTransport{l.Handler()}}
	return c, nil
}
