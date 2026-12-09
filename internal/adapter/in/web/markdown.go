package web

import (
	"strings"
)

// block is a piece of a document, for display. The template escapes all
// of its text, so a document cannot put markup of its own on the page.
type block struct {
	// Kind is "h", "p", "code", "ul", "ol" or "quote".
	Kind string
	// Level is a heading's depth, from 1.
	Level int
	Text  string
	Items []string
}

// blocks reads the Markdown a document is written in well enough to show
// its structure: headings, paragraphs, lists, quotes and code. Marks
// inside a line, such as emphasis and links, are shown as written.
func blocks(body string) []block {
	var (
		out  []block
		para []string
	)
	flush := func() {
		if len(para) > 0 {
			out = append(out, block{Kind: "p", Text: strings.Join(para, "\n")})
			para = nil
		}
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(trimmed, "```"), strings.HasPrefix(trimmed, "~~~"):
			flush()
			fence := trimmed[:3]
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimLeft(lines[i], " "), fence); i++ {
				code = append(code, lines[i])
			}
			out = append(out, block{Kind: "code", Text: strings.Join(code, "\n")})
		case trimmed == "":
			flush()
		case headingLevel(trimmed) > 0:
			flush()
			level := headingLevel(trimmed)
			out = append(out, block{Kind: "h", Level: level, Text: strings.TrimSpace(strings.TrimRight(trimmed[level:], "# "))})
		case strings.HasPrefix(trimmed, ">"):
			flush()
			text := strings.TrimSpace(trimmed[1:])
			if n := len(out); n > 0 && out[n-1].Kind == "quote" {
				out[n-1].Text += "\n" + text
			} else {
				out = append(out, block{Kind: "quote", Text: text})
			}
		default:
			kind, item := listItem(trimmed)
			if kind == "" {
				// A line indented under a list item continues it.
				if n := len(out); n > 0 && len(para) == 0 && line != trimmed && (out[n-1].Kind == "ul" || out[n-1].Kind == "ol") {
					items := out[n-1].Items
					items[len(items)-1] += " " + trimmed
					continue
				}
				para = append(para, trimmed)
				continue
			}
			flush()
			if n := len(out); n > 0 && out[n-1].Kind == kind {
				out[n-1].Items = append(out[n-1].Items, item)
			} else {
				out = append(out, block{Kind: kind, Items: []string{item}})
			}
		}
	}
	flush()
	return out
}

// headingLevel is the depth of a "# heading" line, or 0.
func headingLevel(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n == len(line) || line[n] != ' ' {
		return 0
	}
	return n
}

// listItem reads "- item", "* item" or "1. item".
func listItem(line string) (kind, item string) {
	if len(line) > 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && line[1] == ' ' {
		return "ul", strings.TrimSpace(line[2:])
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits < 10 && len(line) > digits+1 && (line[digits] == '.' || line[digits] == ')') && line[digits+1] == ' ' {
		return "ol", strings.TrimSpace(line[digits+2:])
	}
	return "", ""
}
