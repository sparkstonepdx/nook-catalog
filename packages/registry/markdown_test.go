package main

import (
	"strings"
	"testing"
)

func TestMarkdown(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"# Kit\n\nSome *em*, **strong**, ~~gone~~ and `a<b>`.", "<h1>Kit</h1>\n<p>Some <em>em</em>, <strong>strong</strong>, <del>gone</del> and <code>a&lt;b&gt;</code>.</p>\n"},
		{"Title\n=====\nSub\n---", "<h1>Title</h1>\n<h2>Sub</h2>\n"},
		{"```ts\nconst a = 1 < 2\n```", "<pre><code class=\"language-ts\">const a = 1 &lt; 2</code></pre>\n"},
		{"    indented\n    code", "<pre><code>indented\ncode</code></pre>\n"},
		{"- one\n- two\n  - nested\n- three", "<ul>\n<li>one</li>\n<li>two<ul>\n<li>nested</li>\n</ul></li>\n<li>three</li>\n</ul>\n"},
		{"3. c\n4. d", "<ol start=\"3\">\n<li>c</li>\n<li>d</li>\n</ol>\n"},
		{"> quoted\n> more", "<blockquote>\n<p>quoted\nmore</p>\n</blockquote>\n"},
		{"---", "<hr>\n"},
		{"| a | b |\n|:--|--:|\n| 1 | `x\\|y` |", "<div class=\"table\"><table>\n<thead>\n<tr><th style=\"text-align:left\">a</th><th style=\"text-align:right\">b</th></tr>\n</thead>\n<tbody>\n<tr><td style=\"text-align:left\">1</td><td style=\"text-align:right\"><code>x|y</code></td></tr>\n</tbody>\n</table></div>\n"},
		{"[docs](https://x.dev/a?b=1&c=2)", `<p><a href="https://x.dev/a?b=1&amp;c=2" rel="nofollow noopener" target="_blank">docs</a></p>` + "\n"},
		{"[here](./guide.md) and <https://x.dev>", `<p><a href="./guide.md">here</a> and <a href="https://x.dev" rel="nofollow noopener" target="_blank">https://x.dev</a></p>` + "\n"},
		{"snake_case_name and 2 * 3 * 4", "<p>snake_case_name and 2 * 3 * 4</p>\n"},
		{`\*not em\*`, "<p>*not em*</p>\n"},
	} {
		if got := string(renderMarkdown(c.in)); got != c.want {
			t.Errorf("%q\n got: %q\nwant: %q", c.in, got, c.want)
		}
	}
}

// Nothing a readme says becomes markup of its own.
func TestMarkdownIsSafe(t *testing.T) {
	for _, in := range []string{
		"<script>alert(1)</script>",
		"<img src=x onerror=alert(1)>",
		"[x](javascript:alert(1))",
		"[x](JaVaScRiPt:alert(1))",
		"[x](data:text/html,<script>alert(1)</script>)",
		"[x](//evil.example/)",
		"![x](https://tracker.example/pixel.gif)",
		"[x](https://a\" onmouseover=\"alert(1))",
		"**<b>bold</b>**",
		"| <i>a</i> |\n|---|\n| <svg onload=alert(1)> |",
		"```\n</code></pre><script>alert(1)</script>\n```",
		"<https://a.example/\"><script>>",
	} {
		got := string(renderMarkdown(in))
		low := strings.ToLower(got)
		for _, bad := range []string{"<script", "<img", "<svg", "<b>", "<i>", "javascript:", "data:", "//evil", "onerror=\"", "onmouseover=\""} {
			if strings.Contains(low, bad) {
				t.Errorf("%q renders %q, which has %q", in, got, bad)
			}
		}
	}
	if got := string(renderMarkdown("![logo](https://x.dev/logo.png)")); !strings.Contains(got, `href="https://x.dev/logo.png"`) || strings.Contains(got, "<img") {
		t.Errorf("an image should show as a link: %q", got)
	}
}
