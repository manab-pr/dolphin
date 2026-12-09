package domain

import (
	"math"
	"regexp"
	"strings"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// SecretFinding is something in a text that looks like a credential. It
// says what kind and on which line, and never holds the value.
type SecretFinding struct {
	Kind string
	// Line counts from 1.
	Line int
}

// secretFormats are credentials with a recognisable shape.
var secretFormats = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"a private key", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`)},
	{"an AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"a GitHub token", regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{50,})\b`)},
	{"a Slack token", regexp.MustCompile(`\bxox[abeprs]-[A-Za-z0-9-]{10,}`)},
	{"a Slack webhook address", regexp.MustCompile(`hooks\.slack\.com/services/T[A-Za-z0-9_]+/B[A-Za-z0-9_]+/[A-Za-z0-9_]{16,}`)},
	{"a Stripe key", regexp.MustCompile(`\b[sr]k_live_[A-Za-z0-9]{16,}\b`)},
	{"a Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"an API key of an AI provider", regexp.MustCompile(`\bsk-(ant|proj|svcacct)-[A-Za-z0-9_-]{20,}`)},
	{"a dolphin token or code", regexp.MustCompile(`\bdp[his]_[A-Za-z0-9_-]{20,}`)},
	{"a signed web token (JWT)", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"an address with a password in it", regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s/:@]+:[^\s/:@]{8,}@[A-Za-z0-9.-]+`)},
}

// secretAssignment is a name that says "this is a credential" followed by
// a value. The value is judged by secretLooking.
var secretAssignment = regexp.MustCompile(
	`(?i)\b[a-z0-9_.-]*(password|passwd|secret|api[_-]?key|access[_-]?key|private[_-]?key|auth[_-]?token|token)[a-z0-9_.-]*["']?\s*[:=]\s*["']?([A-Za-z0-9+/=_.~-]{20,})`)

// FindSecrets returns what in text looks like a credential: known
// formats, and long random-looking values given to a name such as
// "password" or "api_key". It reports at most one finding for a line.
//
// It is a net for accidents, such as an agent pasting a settings file. It
// does not find every secret, and text that only looks like one, such as
// a hash, can be found too.
func FindSecrets(text string) []SecretFinding {
	var out []SecretFinding
	for i, line := range strings.Split(text, "\n") {
		if kind := secretIn(line); kind != "" {
			out = append(out, SecretFinding{Kind: kind, Line: i + 1})
		}
	}
	return out
}

func secretIn(line string) string {
	for _, f := range secretFormats {
		if loc := f.re.FindStringIndex(line); loc != nil {
			// An address whose password is a placeholder is an example.
			if f.kind == "an address with a password in it" && placeholder(line[loc[0]:loc[1]]) {
				continue
			}
			return f.kind
		}
	}
	for _, m := range secretAssignment.FindAllStringSubmatch(line, -1) {
		if secretLooking(m[2]) {
			return "a " + strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(m[1])) + " with what looks like its value"
		}
	}
	return ""
}

// placeholder reports whether a value is written to stand for a secret
// and not to be one.
func placeholder(v string) bool {
	l := strings.ToLower(v)
	for _, word := range []string{"example", "changeme", "change-me", "password", "passwd", "secret", "xxxx", "****", "<", "$", "{", "your", "user:pass", "redacted", "placeholder"} {
		if strings.Contains(l, word) {
			return true
		}
	}
	return false
}

// secretLooking reports whether a value given to a credential's name
// looks random: letters and digits mixed, and enough of them different.
func secretLooking(v string) bool {
	if placeholder(v) {
		return false
	}
	var letters, digits bool
	count := map[rune]int{}
	for _, r := range v {
		count[r]++
		switch {
		case r >= '0' && r <= '9':
			digits = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			letters = true
		}
	}
	if !letters || !digits {
		return false
	}
	// Shannon entropy per character; words and paths stay well below 3.5.
	var h float64
	n := float64(len([]rune(v)))
	for _, c := range count {
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h >= 3.5
}

// RefuseSecrets returns an error when text looks as if it holds a
// credential. The error names the kind and the line, so that the writer
// can take it out, and never the value. field says what the text is.
func RefuseSecrets(field, text string) error {
	found := FindSecrets(text)
	if len(found) == 0 {
		return nil
	}
	if len(found) == 1 {
		return Invalidf(errmsg.SecretFound, field, found[0].Kind, found[0].Line)
	}
	return Invalidf(errmsg.SecretsFound, field, found[0].Kind, found[0].Line, len(found)-1)
}
