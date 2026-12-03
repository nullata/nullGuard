// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package releasenotes

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sample = `# Release notes

## [1.5.0] - 2026-10-02

### Fixed
- **Big fix** ([#18](../../issues/18)): details.

## [1.4.2] - 2026-09-18

### Fixed
- Patch two.

## [1.4.1] - 2026-08-30

### Fixed
- Patch one.

## [1.4.0] - 2026-08-27

### Added
- Minor release.

## [1.3.1] - 2026-08-26

### Fixed
- Older.
`

func TestSection(t *testing.T) {
	got := section("1.4.2", sample)
	if got != "### Fixed\n- Patch two." {
		t.Fatalf("section(1.4.2) = %q", got)
	}
	if got := section("9.9.9", sample); got != "" {
		t.Fatalf("missing version should be empty, got %q", got)
	}
	// "1.4" must not match the "1.4.x" headings
	if got := section("1.4", sample); got != "" {
		t.Fatalf("partial version matched: %q", got)
	}
	// last section runs to end of file
	if got := section("1.3.1", sample); got != "### Fixed\n- Older." {
		t.Fatalf("last section = %q", got)
	}
}

func TestVersions(t *testing.T) {
	cases := []struct {
		version string
		want    []string
	}{
		{"1.5.0", []string{"1.5.0"}},
		{"1.4.2", []string{"1.4.2", "1.4.1", "1.4.0"}},
		{"1.4.1", []string{"1.4.1", "1.4.0"}},
		{"1.4.0", []string{"1.4.0"}},
		{"1.3.1", []string{"1.3.1"}},
		{"dev", nil},
		{"2.0.0", nil},
	}
	for _, tc := range cases {
		if got := versions(tc.version, sample); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("versions(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestNotesHTML_PatchShowsBaseReleases(t *testing.T) {
	got := notesHTML("1.4.2", sample)
	for _, want := range []string{"<h3>v1.4.2</h3>", "<h3>v1.4.1</h3>", "<h3>v1.4.0</h3>", "Patch two.", "Minor release."} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Older.") || strings.Contains(got, "Big fix") {
		t.Fatalf("other minor releases leaked in:\n%s", got)
	}
	if i, j := strings.Index(got, "v1.4.2"), strings.Index(got, "v1.4.0"); i > j {
		t.Fatal("newest release must come first")
	}

	// a single-version release has no version heading
	if got := notesHTML("1.5.0", sample); strings.Contains(got, "<h3>") {
		t.Fatalf("single release should not get a version heading:\n%s", got)
	}
	if got := notesHTML("dev", sample); got != "" {
		t.Fatalf("unknown version should render nothing, got %q", got)
	}
}

func TestRender(t *testing.T) {
	md := strings.Join([]string{
		"Intro paragraph.",
		"",
		"### Changed",
		"- **API behaviour** (unchanged shape):",
		"  - The request now **waits**.",
		"  - The `message` text varies.",
		"- Second top item, see [#23](../../issues/23).",
		"### Fixed",
		"- Last.",
	}, "\n")
	want := "<p>Intro paragraph.</p>" +
		"<h4>Changed</h4>" +
		"<ul><li><strong>API behaviour</strong> (unchanged shape):" +
		"<ul><li>The request now <strong>waits</strong>.</li><li>The <code>message</code> text varies.</li></ul></li>" +
		`<li>Second top item, see <a href="https://github.com/nullata/nullGuard/issues/23" target="_blank" rel="noopener noreferrer">#23</a>.</li></ul>` +
		"<h4>Fixed</h4>" +
		"<ul><li>Last.</li></ul>"
	if got := render(md); got != want {
		t.Fatalf("render mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestInline_EscapesAndRestrictsLinks(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"html escaped", `<script>alert(1)</script> & "x"`, `&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34;x&#34;`},
		{"bold not applied in code", "`**x**` and **y**", "<code>**x**</code> and <strong>y</strong>"},
		{"code content escaped", "`<b>`", "<code>&lt;b&gt;</code>"},
		{"javascript link dropped", "[click](javascript:void)", "click"},
		{"relative non-issue link dropped", "[doc](../README.md)", "doc"},
		{"https link kept", "[wg](https://wireguard.com)", `<a href="https://wireguard.com" target="_blank" rel="noopener noreferrer">wg</a>`},
		{"quote cannot break out of href", `[x](https://a.b/"onmouseover=alert(1))`, `<a href="https://a.b/&#34;onmouseover=alert(1" target="_blank" rel="noopener noreferrer">x</a>)`},
		{"link not applied in code", "`[a](https://x.y)`", "<code>[a](https://x.y)</code>"},
		{"bold wraps a code span", "**apply via `wg syncconf`** now", "<strong>apply via <code>wg syncconf</code></strong> now"},
		{"link text with code", "[`x`](https://x.y)", `<a href="https://x.y" target="_blank" rel="noopener noreferrer"><code>x</code></a>`},
		{"unmatched backtick stays literal", "a ` b **c**", "a ` b <strong>c</strong>"},
		{"NUL in input cannot forge a placeholder", "\x000\x00 `x`", "0 <code>x</code>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := inline(tc.in); got != tc.want {
				t.Fatalf("inline(%q)\n got: %s\nwant: %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestLoadFromAndHTML(t *testing.T) {
	t.Cleanup(func() { notes = "" })

	LoadFrom(filepath.Join(t.TempDir(), "missing.md"))
	if got := HTML("1.5.0"); got != "" {
		t.Fatalf("missing file should yield no notes, got %q", got)
	}

	p := filepath.Join(t.TempDir(), "RELEASE-NOTES.md")
	if err := os.WriteFile(p, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	LoadFrom(p)
	if got := HTML("1.5.0"); !strings.Contains(got, "Big fix") {
		t.Fatalf("loaded notes not rendered: %q", got)
	}
}

// The shipped notes file must have a section for the version in VERSION,
// or the modal would show "no notes" after a release.
func TestShippedNotesCoverCurrentVersion(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	v, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		t.Skipf("no VERSION file: %v", err)
	}
	text, err := os.ReadFile(filepath.Join(root, DefaultPath))
	if err != nil {
		t.Fatalf("read %s: %v", DefaultPath, err)
	}
	version := strings.TrimSpace(string(v))
	if notesHTML(version, string(text)) == "" {
		t.Fatalf("%s has no section for VERSION %s", DefaultPath, version)
	}
}

// Every bold/code marker in the shipped notes must render: a literal "**"
// in the HTML means the renderer missed a construct the notes use.
func TestShippedNotesRenderCleanly(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "..", DefaultPath))
	if err != nil {
		t.Fatalf("read %s: %v", DefaultPath, err)
	}
	for _, m := range headingRe.FindAllStringSubmatch(string(text), -1) {
		out := render(section(m[1], string(text)))
		if strings.Contains(out, "**") {
			t.Errorf("v%s renders a literal \"**\"", m[1])
		}
		if strings.Contains(out, "](") {
			t.Errorf("v%s renders an unconverted link", m[1])
		}
	}
}
