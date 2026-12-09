package domain_test

import (
	"errors"
	"testing"

	"github.com/manab-pr/dolphin/internal/domain"
)

func TestValidateText(t *testing.T) {
	for _, s := range []string{"", "plain", "tabs\tand\nlines", "windows\r\nlines", "émoji 👍 and 中文", "zero\u200dwidth joiner"} {
		if err := domain.ValidateText("body", s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{
		"erase\x1b[1A\x1b[2Kthe line above",
		"overwrite\rthe start",
		"bell\a", "del\x7f", "c1\u009b",
		"bidi \u202eoverride", "bidi \u2066isolate",
		"bad utf-8 \xff",
	} {
		if err := domain.ValidateText("body", s); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%q: error = %v, want invalid", s, err)
		}
	}
}

func TestValidateNames(t *testing.T) {
	if err := domain.ValidateName("title", "Use <context> when wrapping"); err != nil {
		t.Errorf("title with angle brackets: %v", err)
	}
	for _, s := range []string{"two\nlines", "tab\there", "esc\x1b[31m"} {
		if err := domain.ValidateName("title", s); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%q: error = %v, want invalid", s, err)
		}
	}
	if err := domain.ValidatePersonName("name", "Anne O'Brien-Šimić"); err != nil {
		t.Errorf("a real name: %v", err)
	}
	// A name goes into Git commits as "Name <email>".
	for _, s := range []string{"M <m@x> 1 +0000", "a>b", "M\ncommitter Alice"} {
		if err := domain.ValidatePersonName("name", s); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%q: error = %v, want invalid", s, err)
		}
	}
}

func TestSafeText(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext\r\nok": "plain\ttext\r\nok",
		"hide\x1b[2Kthis":   "hide\uFFFD[2Kthis",
		"over\rwrite":       "over\uFFFDwrite",
		"flip \u202eit":     "flip \uFFFDit",
		"bad \xff byte":     "bad \uFFFD byte",
	} {
		if got := domain.SafeText(in); got != want {
			t.Errorf("SafeText(%q) = %q, want %q", in, got, want)
		}
	}
}
