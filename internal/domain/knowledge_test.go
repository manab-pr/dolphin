package domain_test

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/manab-pr/dolphin/internal/domain"
)

func TestValidateDocPath(t *testing.T) {
	valid := []string{"a.md", "architecture/overview.md", "decisions/0001-use-go.md", "a/b/c/d/e/f.md", "v1.2_notes.md"}
	invalid := []string{
		"", "a", "a.txt", "/a.md", "../a.md", "a/../b.md", "./a.md", ".git/config.md", ".hidden.md", "a/.b.md",
		"A.md", "a b.md", "a//b.md", `a\b.md`, "a/b/c/d/e/f/g.md", strings.Repeat("a", 198) + "/x.md", "é.md",
	}
	for _, p := range valid {
		if err := domain.ValidateDocPath(p); err != nil {
			t.Errorf("ValidateDocPath(%q) = %v", p, err)
		}
	}
	for _, p := range invalid {
		if err := domain.ValidateDocPath(p); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ValidateDocPath(%q) = %v, want ErrInvalid", p, err)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	got, err := domain.NormalizeTags([]string{"Go", " api ", "go"})
	if err != nil || strings.Join(got, ",") != "api,go" {
		t.Errorf("NormalizeTags = %v, %v", got, err)
	}
	if _, err := domain.NormalizeTags([]string{"two words"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("tag with a space: %v", err)
	}
	many := make([]string, domain.MaxTags+1)
	for i := range many {
		many[i] = string(rune('a' + i))
	}
	if _, err := domain.NormalizeTags(many); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("too many tags: %v", err)
	}
}

func TestChunkDocument(t *testing.T) {
	body := "Intro line.\n\n# Title\n\nUnder title.\n\n## Setup\n\nInstall it.\n\n```sh\n# not a heading\necho hi\n```\n\n#hashtag is not a heading\n\n### Deeper ###\n\nDeep text."
	chunks := domain.ChunkDocument(body)
	var headings []string
	for i, c := range chunks {
		if c.Ordinal != i {
			t.Errorf("chunk %d has ordinal %d", i, c.Ordinal)
		}
		headings = append(headings, c.Heading)
	}
	if got := strings.Join(headings, "|"); got != "|Title|Setup|Deeper" {
		t.Errorf("headings = %q", got)
	}
	if !strings.Contains(chunks[2].Text, "# not a heading") || !strings.Contains(chunks[2].Text, "#hashtag") {
		t.Errorf("setup chunk lost its code block or hashtag line: %q", chunks[2].Text)
	}
	if len(domain.ChunkDocument("  \n\n ")) != 0 {
		t.Error("blank body gave chunks")
	}

	// Long sections are split, preferably at paragraphs, never mid-rune.
	long := "# Long\n\n" + strings.Repeat("ünïcödé paragraph text here. ", 60) + "\n\n" + strings.Repeat("second paragraph ", 200)
	parts := domain.ChunkDocument(long)
	if len(parts) < 3 {
		t.Fatalf("long section gave %d chunks", len(parts))
	}
	total := 0
	for _, c := range parts {
		if len(c.Text) > 2000 || !utf8.ValidString(c.Text) || c.Heading != "Long" {
			t.Errorf("bad chunk: %d bytes, valid %v, heading %q", len(c.Text), utf8.ValidString(c.Text), c.Heading)
		}
		total += len(strings.Fields(c.Text))
	}
	if want := len(strings.Fields(long)); total != want {
		t.Errorf("chunks hold %d words, want all %d", total, want)
	}
}

func TestValidateDocument(t *testing.T) {
	doc := domain.Document{Project: "core", Path: "a.md", Title: "A", Type: domain.DocDecision, Tags: []string{"B", "a"}, Body: "x"}
	if err := domain.ValidateDocument(&doc); err != nil {
		t.Fatal(err)
	}
	if strings.Join(doc.Tags, ",") != "a,b" {
		t.Errorf("tags not normalized: %v", doc.Tags)
	}
	bad := doc
	bad.Body = string([]byte{0xff, 0xfe})
	if err := domain.ValidateDocument(&bad); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("invalid UTF-8 body: %v", err)
	}
	bad = doc
	bad.Owner = "a\nb"
	if err := domain.ValidateDocument(&bad); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("multi-line owner: %v", err)
	}
}
