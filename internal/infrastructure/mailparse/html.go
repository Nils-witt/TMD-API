package mailparse

import (
	"strings"

	"golang.org/x/net/html"
)

// blockElements start and end on a line of their own.
var blockElements = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "header": true, "footer": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"ul": true, "ol": true, "table": true, "tr": true, "blockquote": true, "pre": true, "hr": true,
	"address": true, "dl": true, "dt": true, "dd": true, "form": true, "fieldset": true,
}

// skippedElements have no readable text.
var skippedElements = map[string]bool{
	"head": true, "script": true, "style": true, "title": true, "template": true, "noscript": true,
}

// HTMLToText converts an HTML mail body to plain text: block elements and
// <br> become line breaks, list items get a dash, table cells a tab, and
// scripts and styles are dropped. Whitespace runs collapse as a browser
// would show them.
func HTMLToText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	skip := 0
	pre := 0
	newline := func() {
		s := b.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteString("\n")
		}
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return normalizeText(b.String())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if skippedElements[tag] {
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
				continue
			}
			if skip > 0 {
				continue
			}
			switch {
			case tag == "br":
				b.WriteString("\n")
			case tag == "li":
				if tt == html.StartTagToken {
					newline()
					b.WriteString("- ")
				}
			case tag == "td" || tag == "th":
				if tt == html.StartTagToken && !strings.HasSuffix(b.String(), "\n") && b.Len() > 0 {
					b.WriteString("\t")
				}
			case blockElements[tag]:
				newline()
				if tag == "p" && tt == html.EndTagToken {
					b.WriteString("\n")
				}
				if tag == "pre" {
					if tt == html.StartTagToken {
						pre++
					} else if pre > 0 {
						pre--
					}
				}
			}
		case html.TextToken:
			if skip > 0 {
				continue
			}
			// A no-break space shows as a space; plain text has no use for it.
			text := strings.ReplaceAll(string(z.Text()), "\u00a0", " ")
			if pre > 0 {
				b.WriteString(text)
				continue
			}
			collapsed := strings.Join(strings.Fields(text), " ")
			if collapsed == "" {
				if text != "" && !strings.HasSuffix(b.String(), " ") && !strings.HasSuffix(b.String(), "\n") && b.Len() > 0 {
					b.WriteString(" ")
				}
				continue
			}
			s := b.String()
			if startsWithSpace(text) && s != "" && !strings.HasSuffix(s, " ") && !strings.HasSuffix(s, "\n") {
				b.WriteString(" ")
			}
			b.WriteString(collapsed)
			if endsWithSpace(text) {
				b.WriteString(" ")
			}
		}
	}
}

func startsWithSpace(s string) bool { return s != "" && strings.TrimLeft(s, " \t\r\n") != s }

func endsWithSpace(s string) bool { return s != "" && strings.TrimRight(s, " \t\r\n") != s }
