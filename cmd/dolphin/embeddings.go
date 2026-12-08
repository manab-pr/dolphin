package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// checkTimeout bounds trying an embeddings API before saving it.
const checkTimeout = 60 * time.Second

func (a *app) embeddingsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "embeddings",
		Short: "Find knowledge and notes by meaning, with an embedding model",
		Long: `With an embedding model, search and get_context find documents and notes
by meaning as well as by words, so "how do we ship?" finds the deploy
runbook. Any OpenAI-compatible embeddings API works: a local one such as
Ollama keeps every text on this machine; a hosted one such as OpenAI
receives the text of your documents and notes.

These commands set up local mode. A team hub is set up on the server; see
https://manab-pr.github.io/dolphin/guides/embeddings/`,
		Example: `  ollama pull nomic-embed-text
  dolphin embeddings set --model nomic-embed-text --url http://localhost:11434/v1

  DOLPHIN_EMBEDDINGS_API_KEY=sk-... dolphin embeddings set --model text-embedding-3-small`,
		GroupID: groupSetup,
	}
	cmd.AddCommand(a.embeddingsSetCmd(), a.embeddingsOffCmd(), a.embeddingsStatusCmd(), a.embeddingsSyncCmd())
	return cmd
}

// requireLocal refuses to configure a team hub from a workstation.
func (a *app) requireLocal() error {
	if a.url != "" {
		return errors.New(errmsg.EmbeddingsLocalOnly)
	}
	return nil
}

func (a *app) embeddingsSetCmd() *cobra.Command {
	var c bootstrap.EmbeddingsConfig
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Use an embedding model, and embed everything now",
		Long: `set tries the embeddings API, saves it, and embeds your documents and notes.
The API key, if the API needs one, is read from DOLPHIN_EMBEDDINGS_API_KEY
and kept in a file only you can read. Changing the model embeds everything
again with the new one.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.requireLocal(); err != nil {
				return err
			}
			c.APIKey = a.getenv("DOLPHIN_EMBEDDINGS_API_KEY")
			cfg, err := c.Check()
			if err != nil {
				return err
			}
			if !cfg.Enabled() {
				return errors.New(errmsg.EmbeddingsModelRequired)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), checkTimeout)
			err = bootstrap.CheckEmbeddings(ctx, cfg)
			cancel()
			if err != nil {
				return fmt.Errorf(errmsg.EmbeddingsCheckFailed, cfg.URL, err)
			}
			if err := bootstrap.WriteLocalEmbeddings(a.home, cfg); err != nil {
				return err
			}
			if err := a.printf("Embeddings on: %s at %s.\n", cfg.Model, cfg.URL); err != nil {
				return err
			}
			if !onThisMachine(cfg.URL) {
				if err := a.printf("The text of your documents, notes and searches goes to %s.\n", cfg.URL); err != nil {
					return err
				}
			}
			return a.embedNow(cmd)
		},
	}
	f := cmd.Flags()
	f.StringVar(&c.Model, "model", "", "embedding model, such as nomic-embed-text or text-embedding-3-small")
	f.StringVar(&c.URL, "url", "", "OpenAI-compatible API, such as http://localhost:11434/v1 for Ollama (default OpenAI's)")
	_ = cmd.MarkFlagRequired("model")
	return cmd
}

// onThisMachine reports whether an API's URL points at this machine.
func onThisMachine(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *app) embeddingsOffCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "off",
		Short: "Stop using an embedding model; search by keyword only",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := a.requireLocal(); err != nil {
				return err
			}
			if err := bootstrap.WriteLocalEmbeddings(a.home, bootstrap.EmbeddingsConfig{}); err != nil {
				return err
			}
			return a.printf("Embeddings off. Search uses keywords. Agents started from now on see the change.\n")
		},
	}
}

func (a *app) embeddingsStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the embedding model in use",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := a.requireLocal(); err != nil {
				return err
			}
			c, err := bootstrap.ReadLocalEmbeddings(a.home)
			if err != nil {
				return err
			}
			if !c.Enabled() {
				return a.printf("Embeddings off; search uses keywords. Turn them on with: dolphin embeddings set --model ...\n")
			}
			key := "none"
			if c.APIKey != "" {
				key = "set"
			}
			return a.printf("Embeddings on: %s at %s (API key: %s).\n", c.Model, c.URL, key)
		},
	}
}

func (a *app) embeddingsSyncCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Embed new documents and notes now",
		Long: `sync embeds what has no vector yet. Agents' dolphin mcp processes and the
CLI do this by themselves; run it after an error, or to see progress.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.requireLocal(); err != nil {
				return err
			}
			return a.embedNow(cmd)
		},
	}
}

// embedNow embeds everything that needs it and says how it went.
func (a *app) embedNow(cmd *cobra.Command) error {
	l, err := a.openLocal(cmd)
	if err != nil {
		return err
	}
	if !l.Embeddings.Enabled() {
		return errors.New(errmsg.EmbeddingsOff)
	}
	res, err := l.Embeddings.Sync(cmd.Context())
	if perr := a.printf("Embedded %d texts with %s.\n", res.Embedded, l.Embeddings.Model()); perr != nil {
		return perr
	}
	if res.Refused > 0 {
		if err := a.printf("%d texts were refused by the model, usually for length; they are found by keyword.\n", res.Refused); err != nil {
			return err
		}
	}
	return err
}
