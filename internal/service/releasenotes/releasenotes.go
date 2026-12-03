// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

// Package releasenotes renders the running version's section of
// docs/RELEASE-NOTES.md as HTML for the release notes modal.
//
// The file ships in the Docker image (see .dockerignore and Dockerfile), so
// this works offline. The renderer covers only what the notes use: ###
// headings, "- " bullets with one level of nesting, paragraphs, **bold**,
// `code` and [text](url) links. All text is HTML-escaped before any markup
// is added.
package releasenotes

import (
	"html"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"nullguard/internal/repository"
)

// DefaultPath is where the notes file lives, relative to the working
// directory (the same place VERSION is read from).
const DefaultPath = "docs/RELEASE-NOTES.md"

// RepoURL is the base for "../../issues/N"-style links in the notes, which
// are relative to the repository page on GitHub.
const RepoURL = "https://github.com/nullata/nullGuard"

var (
	mu    sync.RWMutex
	notes string
)

// LoadFrom reads the notes file once at startup. A missing file is only a
// warning: the modal then reports that there are no notes.
func LoadFrom(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("Warning: could not read release notes %q: %v", path, err)
		return
	}
	mu.Lock()
	notes = string(data)
	mu.Unlock()
}

// HTML returns the rendered notes for the given version, or "" if the file
// has no section for it.
func HTML(version string) string {
	mu.RLock()
	text := notes
	mu.RUnlock()
	return notesHTML(version, text)
}

var headingRe = regexp.MustCompile(`(?m)^## \[([^\]]+)\]`)

// section returns the markdown under "## [version]", or "" if there is none.
func section(version, text string) string {
	re := regexp.MustCompile(`(?m)^## \[` + regexp.QuoteMeta(version) + `\][^\n]*\n`)
	loc := re.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	rest := text[loc[1]:]
	if next := regexp.MustCompile(`(?m)^## `).FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	return strings.TrimSpace(rest)
}

// versions returns the versions whose notes are shown for version: itself,
// then, for a patch release, the earlier releases with the same major.minor
// (so 1.4.2 also shows 1.4.1 and 1.4.0). Newest first, as in the file.
func versions(version, text string) []string {
	var listed []string
	for _, m := range headingRe.FindAllStringSubmatch(text, -1) {
		listed = append(listed, m[1])
	}
	start := -1
	for i, v := range listed {
		if v == version {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	base := minor(version)
	var out []string
	for _, v := range listed[start:] {
		if minor(v) != base {
			break
		}
		out = append(out, v)
	}
	return out
}

// minor returns "major.minor" of a version string.
func minor(v string) string {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return v
	}
	return parts[0] + "." + parts[1]
}

func notesHTML(version, text string) string {
	shown := versions(version, text)
	if len(shown) <= 1 {
		return render(section(version, text))
	}
	var b strings.Builder
	for _, v := range shown {
		b.WriteString("<h3>v" + html.EscapeString(v) + "</h3>")
		b.WriteString(render(section(v, text)))
	}
	return b.String()
}

var (
	boldRe  = regexp.MustCompile(`\*\*(.+?)\*\*`)
	linkRe  = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	issueRe = regexp.MustCompile(`^(?:\.\./)+issues/(\d+)$`)
	codeRe  = regexp.MustCompile("`[^`]*`")
	// placeholder for a code span while bold/links are applied
	placeholderRe = regexp.MustCompile("\x00(\\d+)\x00")
)

// linkURL maps a link target from the notes to an absolute URL, or "" when
// the link should render as plain text. Text is already HTML-escaped, so
// the result is safe inside a double-quoted attribute.
func linkURL(target string) string {
	if m := issueRe.FindStringSubmatch(target); m != nil {
		return RepoURL + "/issues/" + m[1]
	}
	if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") {
		return target
	}
	return ""
}

// inline renders bold, code spans and links in one line of text. Code spans
// are swapped for placeholders first, so nothing applies inside them while
// bold and links can still wrap around them ("**via `wg syncconf`**").
func inline(text string) string {
	// NUL delimits the placeholders, so it must not occur in the input
	escaped := html.EscapeString(strings.ReplaceAll(text, "\x00", ""))

	var codes []string
	escaped = codeRe.ReplaceAllStringFunc(escaped, func(m string) string {
		codes = append(codes, "<code>"+m[1:len(m)-1]+"</code>")
		return "\x00" + strconv.Itoa(len(codes)-1) + "\x00"
	})

	escaped = linkRe.ReplaceAllStringFunc(escaped, func(m string) string {
		sub := linkRe.FindStringSubmatch(m)
		if url := linkURL(sub[2]); url != "" {
			return `<a href="` + url + `" target="_blank" rel="noopener noreferrer">` + sub[1] + `</a>`
		}
		return sub[1]
	})
	escaped = boldRe.ReplaceAllString(escaped, "<strong>$1</strong>")

	return placeholderRe.ReplaceAllStringFunc(escaped, func(m string) string {
		i, _ := strconv.Atoi(m[1 : len(m)-1])
		return codes[i]
	})
}

// render converts a section's markdown to HTML.
func render(markdown string) string {
	var out strings.Builder
	depth := 0 // open <ul> levels: 0, 1 or 2
	itemOpen := [3]bool{}

	closeTo := func(level int) {
		for depth > level {
			if itemOpen[depth] {
				out.WriteString("</li>")
				itemOpen[depth] = false
			}
			out.WriteString("</ul>")
			depth--
		}
	}

	for _, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(raw)
		nested := strings.HasPrefix(raw, "  ") && strings.HasPrefix(line, "- ")
		bullet := strings.HasPrefix(line, "- ")

		switch {
		case bullet:
			level := 1
			if nested && depth >= 1 {
				level = 2
			}
			closeTo(level)
			if depth < level {
				out.WriteString("<ul>")
				depth = level
			} else if itemOpen[level] {
				out.WriteString("</li>")
			}
			out.WriteString("<li>" + inline(line[2:]))
			itemOpen[level] = true
		case strings.HasPrefix(line, "### "):
			closeTo(0)
			out.WriteString("<h4>" + inline(line[4:]) + "</h4>")
		case line != "":
			closeTo(0)
			out.WriteString("<p>" + inline(line) + "</p>")
		}
	}
	closeTo(0)
	return out.String()
}

// Unseen reports whether the admin has not yet dismissed the notes for
// version. False when there are no notes for it, so the modal never opens
// itself on an empty body.
func Unseen(adminID uint, version string) (bool, error) {
	if HTML(version) == "" {
		return false, nil
	}
	admin, err := repository.GetAdminByID(adminID)
	if err != nil {
		return false, err
	}
	return admin.LastSeenReleaseNotes == nil || *admin.LastSeenReleaseNotes != version, nil
}

// MarkSeen records that the admin has seen the notes for version.
func MarkSeen(adminID uint, version string) error {
	return repository.SetAdminLastSeenReleaseNotes(adminID, version)
}
