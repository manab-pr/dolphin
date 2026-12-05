package main

import (
	"context"
	"errors"
	"net/url"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

func (a *app) webCmd() *cobra.Command {
	var printOnly bool
	cmd := &cobra.Command{
		Use:   "web [proposal-id]",
		Short: "Open the hub's web page, signed in",
		Long: `web opens the hub's web page in your browser, signed in as you, to
review proposals. With a proposal ID it opens that proposal.

It asks the hub for a sign-in link that works once, for two minutes.
Agent tokens cannot sign in to the web page.`,
		GroupID: groupReview,
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.local != nil {
				return errors.New(errmsg.WebNeedsHub)
			}
			next := "/web/proposals"
			if len(args) == 1 {
				next += "/" + url.PathEscape(args[0])
			}
			var code dto.SignInCode
			if err := a.client.do(cmd.Context(), "POST", "/v1/signin-codes", nil, nil, &code); err != nil {
				return err
			}
			link := a.client.base + "/web/signin?" + url.Values{"code": {code.Code}, "next": {next}}.Encode()
			if !printOnly && a.openBrowser(cmd.Context(), link) == nil {
				return a.printf("Opened the web page in your browser.\n")
			}
			// The link signs in whoever opens it first, so it is printed
			// only when it cannot be opened here.
			return a.printf("Open this link within two minutes to sign in; it works once:\n  %s\n", link)
		},
	}
	cmd.Flags().BoolVar(&printOnly, "print", false, "print the sign-in link instead of opening a browser")
	return cmd
}

// openBrowser opens a link in the desktop's browser.
func (a *app) openBrowser(ctx context.Context, link string) error {
	name, args := "xdg-open", []string(nil)
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler"}
	}
	if _, err := a.sys.lookPath(name); err != nil {
		return err
	}
	_, err := a.sys.run(ctx, name, append(args, link)...)
	return err
}
