package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/manab-pr/dolphin/deploy"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// stackTimeout bounds starting the stack, which includes pulling images.
const stackTimeout = 20 * time.Minute

// hubSetup is what `dolphin hub init` asks for.
type hubSetup struct {
	dir, project          string
	domain, acmeEmail     string
	port, httpsPort       int
	version               string
	org, orgName          string
	adminEmail, adminName string
	noStart               bool
	embeddings            bootstrap.EmbeddingsConfig
}

func (a *app) hubCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "hub",
		Short:   "Set up a team hub on this server",
		GroupID: groupSetup,
	}
	cmd.AddCommand(a.hubInitCmd())
	return cmd
}

func (a *app) hubInitCmd() *cobra.Command {
	var s hubSetup
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up and start a team hub with Docker, and create its first admin",
		Long: `init sets up a team hub on this server, which needs only Docker.

It writes a directory with the Compose file, a .env holding generated
secrets, and backup scripts; pulls the hub's published images; starts the
stack; and creates the first org and its admin, whose token it prints once.

It asks for anything not given as a flag. Running it again in the same
directory keeps the existing .env and files, starts the stack, and does not
create a second admin.`,
		Example: `  dolphin hub init --domain hub.acme.com --acme-email ops@acme.com \
    --org acme --org-name "Acme" --email lead@acme.com --name "Lead"

  dolphin hub init --dir /srv/globex --project-name globex --port 8081 --https-port 8443 ...`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if s.embeddings.APIKey == "" {
				s.embeddings.APIKey = a.getenv("DOLPHIN_EMBEDDINGS_API_KEY")
			}
			if err := a.askHubSetup(cmd, &s); err != nil {
				return err
			}
			return a.hubInit(cmd.Context(), s)
		},
	}
	f := cmd.Flags()
	f.StringVar(&s.dir, "dir", "dolphin-hub", "directory for the deployment's files")
	f.StringVar(&s.project, "project-name", "dolphin", "Compose project name; give each hub on one server its own")
	f.StringVar(&s.domain, "domain", "", "DNS name people reach the hub at, served over HTTPS; empty serves http://127.0.0.1 only")
	f.StringVar(&s.acmeEmail, "acme-email", "", "get a Let's Encrypt certificate, with this contact email; empty uses a private certificate authority")
	f.IntVar(&s.port, "port", 8080, "port on 127.0.0.1 for the hub itself")
	f.IntVar(&s.httpsPort, "https-port", 443, "HTTPS port, with --domain")
	f.StringVar(&s.version, "version", "", "image version; default: this dolphin's version, or latest for a development build")
	f.StringVar(&s.org, "org", "", "short name of the first org, such as acme")
	f.StringVar(&s.orgName, "org-name", "", "display name of the org")
	f.StringVar(&s.adminEmail, "email", "", "email of the first admin")
	f.StringVar(&s.adminName, "name", "", "name of the first admin")
	f.BoolVar(&s.noStart, "no-start", false, "only write the files")
	f.StringVar(&s.embeddings.Model, "embeddings-model", "", "find knowledge by meaning with this embedding model, such as text-embedding-3-small")
	f.StringVar(&s.embeddings.URL, "embeddings-url", "", "OpenAI-compatible embeddings API (default OpenAI's); for Ollama on this server: http://host.docker.internal:11434/v1")
	f.StringVar(&s.embeddings.APIKey, "embeddings-key", "", "API key of the embeddings API (env DOLPHIN_EMBEDDINGS_API_KEY)")
	return cmd
}

// askHubSetup asks for missing values on standard input, and checks them.
func (a *app) askHubSetup(cmd *cobra.Command, s *hubSetup) error {
	in := bufio.NewReader(cmd.InOrStdin())
	ask := func(v *string, flag, question string, required bool) error {
		if *v != "" || cmd.Flags().Changed(flag) {
			return nil
		}
		if err := a.printf("%s: ", question); err != nil {
			return err
		}
		line, err := in.ReadString('\n')
		*v = strings.TrimSpace(line)
		if errors.Is(err, io.EOF) && *v == "" && required {
			return fmt.Errorf(errmsg.HubInitMissing, flag)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if *v == "" && required {
			return fmt.Errorf(errmsg.HubInitMissing, flag)
		}
		return nil
	}
	questions := []struct {
		v        *string
		flag, q  string
		required bool
	}{
		{&s.domain, "domain", "DNS name of the hub, such as hub.acme.com (empty: this machine only)", false},
		{&s.org, "org", "Short name of your org, such as acme", true},
		{&s.orgName, "org-name", "Display name of your org", true},
		{&s.adminName, "name", "Your name (the first admin)", true},
		{&s.adminEmail, "email", "Your email", true},
	}
	for _, q := range questions {
		if err := ask(q.v, q.flag, q.q, q.required); err != nil {
			return err
		}
	}
	return s.validate()
}

var (
	projectNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	versionPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

func (s *hubSetup) validate() error {
	if err := domain.ValidateSlug(s.org); err != nil {
		return err
	}
	if err := domain.ValidateName("org name", s.orgName); err != nil {
		return err
	}
	if err := domain.ValidateName("name", s.adminName); err != nil {
		return err
	}
	email, err := domain.NormalizeEmail(s.adminEmail)
	if err != nil {
		return err
	}
	s.adminEmail = email
	if !projectNamePattern.MatchString(s.project) {
		return fmt.Errorf(errmsg.HubInitBadValue, "--project-name", s.project)
	}
	if s.domain != "" {
		// A DNS name or an IP address, nothing that could break the .env
		// or Caddyfile.
		if net.ParseIP(s.domain) == nil && !dnsName.MatchString(s.domain) {
			return fmt.Errorf(errmsg.HubInitBadValue, "--domain", s.domain)
		}
	}
	if s.acmeEmail != "" {
		if s.domain == "" {
			return errors.New(errmsg.HubInitACMENeedsDomain)
		}
		if _, err := domain.NormalizeEmail(s.acmeEmail); err != nil {
			return err
		}
	}
	for _, p := range []struct {
		flag string
		v    int
	}{{"--port", s.port}, {"--https-port", s.httpsPort}} {
		if p.v < 1 || p.v > 65535 {
			return fmt.Errorf(errmsg.HubInitBadValue, p.flag, strconv.Itoa(p.v))
		}
	}
	if s.version == "" {
		s.version = imageVersion()
	}
	if !versionPattern.MatchString(s.version) {
		return fmt.Errorf(errmsg.HubInitBadValue, "--version", s.version)
	}
	emb, err := s.embeddings.Check()
	if err != nil {
		return err
	}
	s.embeddings = emb
	// The values go into .env unquoted.
	for flag, v := range map[string]string{"--embeddings-model": emb.Model, "--embeddings-url": emb.URL, "--embeddings-key": emb.APIKey} {
		if strings.ContainsAny(v, " \t\r\n\"'$`\\#") {
			return fmt.Errorf(errmsg.HubInitBadValue, flag, "(hidden)")
		}
	}
	return nil
}

var dnsName = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// releaseVersion matches a release's version, as GoReleaser sets it and as
// the images are tagged: 0.3.0, without a v.
var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// imageVersion is the image tag matching this build: a release's own
// version, or latest for any other build.
func imageVersion() string {
	if releaseVersion.MatchString(version) {
		return version
	}
	return "latest"
}

// hubInit writes the deployment, starts it and creates the first admin.
func (a *app) hubInit(ctx context.Context, s hubSetup) error {
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	written, kept, err := writeDeployFiles(dir)
	if err != nil {
		return err
	}
	envPath := filepath.Join(dir, ".env")
	if _, err := os.Stat(envPath); err == nil {
		kept = append(kept, ".env")
	} else if errors.Is(err, fs.ErrNotExist) {
		env, err := s.envFile()
		if err != nil {
			return err
		}
		if err := writeFileAtomic(envPath, env); err != nil {
			return err
		}
		written = append(written, ".env")
	} else {
		return err
	}
	if err := a.printf("Deployment in %s\n", dir); err != nil {
		return err
	}
	if len(written) > 0 {
		if err := a.printf("  wrote: %s\n", strings.Join(written, ", ")); err != nil {
			return err
		}
	}
	if len(kept) > 0 {
		if err := a.printf("  kept as they were: %s\n", strings.Join(kept, ", ")); err != nil {
			return err
		}
	}
	if slices.Contains(kept, ".env") && s.embeddings.Enabled() {
		// Settings are only written to a new .env.
		if err := a.printf("  --embeddings-* are not applied to the existing .env: set DOLPHIN_EMBEDDINGS_* in it, then run docker compose up -d\n"); err != nil {
			return err
		}
		s.embeddings = bootstrap.EmbeddingsConfig{}
	}
	if s.noStart {
		return a.printf("\nStart it with: cd %s && docker compose up -d --wait\n", dir)
	}

	if _, err := a.sys.lookPath("docker"); err != nil {
		return errors.New(errmsg.HubInitNoDocker)
	}
	compose := []string{"compose", "--project-directory", dir, "-f", filepath.Join(dir, "docker-compose.yml"), "--env-file", envPath}
	if err := runTool(ctx, a.sys, "docker", "compose", "version"); err != nil {
		return fmt.Errorf("%s: %w", errmsg.HubInitNoDocker, err)
	}
	if err := a.printf("\nStarting the stack; the first start pulls the images and can take a few minutes...\n"); err != nil {
		return err
	}
	sctx, cancel := context.WithTimeout(ctx, stackTimeout)
	err = runTool(sctx, a.sys, "docker", append(compose, "up", "-d", "--wait", "--wait-timeout", "600")...)
	cancel()
	if err != nil {
		return fmt.Errorf(errmsg.HubInitStartFailed, err, dir)
	}

	out, err := a.sys.run(ctx, "docker", append(compose, "exec", "-T", "hub", "hub", "bootstrap",
		"--org-slug", s.org, "--org-name", s.orgName, "--email", s.adminEmail, "--name", s.adminName)...)
	url := s.hubURL()
	if err != nil {
		if strings.Contains(out, "already exists") {
			return a.printf("\nThe hub is running at %s. Org %q already exists, so no new admin token was made.\n", url, s.org)
		}
		return fmt.Errorf("create the first admin: %w: %s", err, strings.TrimSpace(out))
	}
	token := tokenPattern.FindString(out)
	if token == "" {
		return fmt.Errorf("create the first admin: no token in the hub's answer: %s", strings.TrimSpace(out))
	}
	return a.printHubReady(s, dir, url, token)
}

var tokenPattern = regexp.MustCompile(domain.TokenPrefix + `[A-Za-z0-9]+`)

func (s hubSetup) hubURL() string {
	if s.domain == "" {
		return fmt.Sprintf("http://127.0.0.1:%d", s.port)
	}
	if s.httpsPort == 443 {
		return "https://" + s.domain
	}
	return fmt.Sprintf("https://%s:%d", s.domain, s.httpsPort)
}

func (a *app) printHubReady(s hubSetup, dir, url, token string) error {
	var b strings.Builder
	fmt.Fprintf(&b, `
The hub is running at %s.

Admin token for %s, shown once; store it now:

  %s

On your own machine:

  dolphin login %s       # paste the admin token when asked
  dolphin connect                  # connect your agents
  dolphin project create core --name "Core"
  dolphin invites add alice@example.com --name "Alice" -p core

`, url, s.adminEmail, token, url)
	switch {
	case s.domain == "":
		fmt.Fprintf(&b, "The hub answers on this machine only. Give --domain to serve other machines over HTTPS.\n")
	case s.acmeEmail == "":
		fmt.Fprintf(&b, "HTTPS uses a private certificate authority. Clients must trust its root certificate; see https://manab-pr.github.io/dolphin/hub/self-host/#a-private-certificate-authority\n")
	default:
		fmt.Fprintf(&b, "HTTPS uses a Let's Encrypt certificate. %s must resolve to this server, and port %d must be reachable.\n", s.domain, s.httpsPort)
	}
	fmt.Fprintf(&b, `
In %s:
  docker compose ps            # status
  docker compose logs -f hub   # logs
  ./backup.sh                  # back up; copy the result off this server
  ./restore.sh <db> <data>     # restore
Upgrade: set DOLPHIN_VERSION in .env, then: docker compose pull && docker compose up -d
`, dir)
	if s.embeddings.Enabled() {
		fmt.Fprintf(&b, `
Embeddings: %s at %s. The text of your documents, notes and searches goes
there. If search does not find things by meaning, see: docker compose logs hub
`, s.embeddings.Model, s.embeddings.URL)
	}
	return a.printf("%s", b.String())
}

// dockerNetworks are the private ranges Docker gives its networks, where
// the Caddy container in front of the hub has its address.
const dockerNetworks = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"

// envFile is the deployment's .env, with new secrets.
func (s hubSetup) envFile() ([]byte, error) {
	secret := func() (string, error) {
		b := make([]byte, 24)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		return hex.EncodeToString(b), nil
	}
	pg, err := secret()
	if err != nil {
		return nil, err
	}
	var profiles []string
	tls := "internal"
	if s.domain != "" {
		profiles = append(profiles, "tls")
		if s.acmeEmail != "" {
			tls = s.acmeEmail
		}
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `# Written by "dolphin hub init". It holds secrets: keep it on this server,
# readable only by you, and back it up somewhere safe.

COMPOSE_PROJECT_NAME=%s
# The hub's image version. To upgrade, change it, then:
#   docker compose pull && docker compose up -d
DOLPHIN_VERSION=%s
POSTGRES_PASSWORD=%s
DOLPHIN_PORT=%d
`, s.project, s.version, pg, s.port)
	if s.domain != "" {
		fmt.Fprintf(&b, `
# HTTPS with Caddy. DOLPHIN_TLS is "internal" (a private certificate
# authority) or an email address for Let's Encrypt.
DOLPHIN_DOMAIN=%s
DOLPHIN_TLS=%s
DOLPHIN_HTTPS_PORT=%d

# The address people reach the hub at. Notices link to its web page.
DOLPHIN_PUBLIC_URL=%s

# Requests reach the hub through Caddy, on Docker's private network. The
# hub takes each client's own address from what Caddy tells it, so that
# rate limits apply per client and not to everyone at once.
DOLPHIN_TRUSTED_PROXIES=%s
`, s.domain, tls, s.httpsPort, s.hubURL(), dockerNetworks)
	} else {
		fmt.Fprintf(&b, `
# The address people reach the hub at, such as https://hub.acme.com.
# Notices link to its web page; an https address marks its cookie Secure.
# DOLPHIN_PUBLIC_URL=
`)
	}
	if s.embeddings.Enabled() {
		fmt.Fprintf(&b, `
# Find knowledge and notes by meaning. The text of documents, notes and
# searches goes to this OpenAI-compatible API.
DOLPHIN_EMBEDDINGS_MODEL=%s
DOLPHIN_EMBEDDINGS_URL=%s
DOLPHIN_EMBEDDINGS_API_KEY=%s
`, s.embeddings.Model, s.embeddings.URL, s.embeddings.APIKey)
	}
	fmt.Fprintf(&b, `
# Post a notice to a chat channel when a proposal waits for review or is
# decided. Format: slack (also Mattermost, Google Chat), discord, teams or
# json. Then: docker compose up -d
# DOLPHIN_NOTIFY_WEBHOOK_URL=
# DOLPHIN_NOTIFY_WEBHOOK_FORMAT=slack

# Single sign-on with OpenID Connect. Register <DOLPHIN_PUBLIC_URL>/web/sso/callback
# as the redirect URI at your provider; see https://manab-pr.github.io/dolphin/hub/sso/
# DOLPHIN_OIDC_ISSUER=https://acme.okta.com
# DOLPHIN_OIDC_CLIENT_ID=
# DOLPHIN_OIDC_CLIENT_SECRET=
# DOLPHIN_OIDC_ALLOWED_DOMAINS=acme.com
`)
	fmt.Fprintf(&b, "\n# Optional parts: tls.\nCOMPOSE_PROFILES=%s\n", strings.Join(profiles, ","))
	return b.Bytes(), nil
}

// writeDeployFiles writes the embedded deployment files that are missing,
// and leaves existing ones alone, so that local changes survive a second
// run.
func writeDeployFiles(dir string) (written, kept []string, err error) {
	err = fs.WalkDir(deploy.Files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "." {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if _, err := os.Stat(target); err == nil {
			kept = append(kept, path)
			return nil
		}
		raw, err := deploy.Files.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // deployment files hold no secrets; .env is written 0600
			return err
		}
		if err := os.WriteFile(target, raw, mode); err != nil {
			return err
		}
		written = append(written, path)
		return nil
	})
	return written, kept, err
}
