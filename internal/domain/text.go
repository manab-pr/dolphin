package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Text that people and agents write ends up in terminals, Git commits and
// other agents' context. Control characters there can hide what a reviewer
// sees: terminal escape sequences can erase or recolor lines, and a
// carriage return can overwrite one. Bidirectional controls can make text
// read differently from how it is stored.

// hiddenRune reports whether r may hide or rearrange text when shown: C0
// and C1 controls, DEL, and the bidirectional embedding, override and
// isolate controls.
func hiddenRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// ValidateText checks multi-line text, such as a document body, a note or
// a rationale: it must be UTF-8 without control characters other than
// tabs and line breaks. A carriage return counts only before a line feed.
func ValidateText(field, s string) error {
	if !utf8.ValidString(s) {
		return Invalidf(errmsg.FieldNotUTF8, field)
	}
	for i, r := range s {
		if r == '\t' || r == '\n' || (r == '\r' && strings.HasPrefix(s[i+1:], "\n")) {
			continue
		}
		if hiddenRune(r) {
			return Invalidf(errmsg.FieldControlChar, field, r)
		}
	}
	return nil
}

// validateLine checks one-line text, such as a name, a title or a label.
func validateLine(field, s string) error {
	if !utf8.ValidString(s) {
		return Invalidf(errmsg.FieldNotUTF8, field)
	}
	for _, r := range s {
		if hiddenRune(r) {
			return Invalidf(errmsg.NameControlChar, field, r)
		}
	}
	return nil
}

// ValidatePersonName checks a person's name, which also goes into Git
// commits as "Name <email>", so it may not hold angle brackets.
func ValidatePersonName(field, s string) error {
	if err := ValidateName(field, s); err != nil {
		return err
	}
	if strings.ContainsAny(s, "<>") {
		return Invalidf(errmsg.NameAngleBracket, field)
	}
	return nil
}

// SafeText returns s with every character that ValidateText refuses
// replaced by U+FFFD, for showing text that was stored before those rules,
// or that came from elsewhere.
func SafeText(s string) string {
	if !strings.ContainsFunc(s, hiddenRune) && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if r == '\t' || r == '\n' || (r == '\r' && strings.HasPrefix(s[i+1:], "\n")) || !hiddenRune(r) {
			b.WriteRune(r) // invalid UTF-8 is written as U+FFFD
			continue
		}
		b.WriteRune(utf8.RuneError)
	}
	return b.String()
}
