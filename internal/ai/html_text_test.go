package ai

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestHTMLToText pins what fetch_url hands the model for a page: the
// visible text with its structure as lines, and none of the page chrome.
func TestHTMLToText(t *testing.T) {
	article := strings.Repeat("Shares closed higher after a quiet session. ", 6)

	cases := []struct {
		name string
		doc  string
		want string
	}{
		{
			name: "page chrome is dropped and structure becomes lines",
			doc: `<html><head><title>Zoo</title><style>p{color:red}</style><script>var x=1;</script></head>
				<body><nav>Home About</nav><header><a href="/">Logo</a></header>
				<h1>Opening hours</h1><p>Open <b>daily</b> 9–18.</p>
				<footer>© Zoo</footer></body></html>`,
			want: "Zoo\n\nOpening hours\n\nOpen daily 9–18.",
		},
		{
			name: "an article that carries the content replaces the chrome around it",
			doc: `<title>News</title><header>Sign in · Menu</header><main><article>
				<header><h1>Markets rise</h1><p>By A. Reporter</p></header>
				<p>` + article + `</p></article></main><footer>Contact · Legal</footer>`,
			want: "Markets rise\n\nBy A. Reporter\n\n" + strings.TrimSpace(article),
		},
		{
			name: "a short main element does not hide the rest of the page",
			doc:  `<body><h1>Guide</h1><main><p>Short.</p></main><p>Everything else worth reading is outside the main element here.</p></body>`,
			want: "Guide\n\nShort.\n\nEverything else worth reading is outside the main element here.",
		},
		{
			name: "a short main element on a short page is the same text either way",
			doc:  `<main><p>Short.</p></main>`,
			want: "Short.",
		},
		{
			name: "navigation, asides and forms are not content",
			doc:  `<body><p>A.</p><aside>Ad</aside><nav>Menu</nav><p>B.</p><form><input placeholder="Search"><label>Find</label><button>Go</button></form></body>`,
			want: "A.\n\nB.",
		},
		{
			name: "a header inside an article holds the headline and stays",
			doc:  `<article><header><h1>Title</h1></header><p>` + article + `</p></article>`,
			want: "Title\n\n" + strings.TrimSpace(article),
		},
		{
			name: "entities are decoded and runs of whitespace collapse",
			doc:  `<p>Fish &amp; chips &lt;3 caf&eacute; &nbsp;x&nbsp;</p>`,
			want: "Fish & chips <3 café x",
		},
		{
			name: "inline neighbours keep the space the markup had between them",
			doc:  `<p>a <b>b</b> c<i>d</i> e</p>`,
			want: "a b cd e",
		},
		{
			name: "preformatted text keeps its line breaks",
			doc:  "<pre>line one\n   indented line two</pre><p>after</p>",
			want: "line one\nindented line two\n\nafter",
		},
		{
			name: "table cells each get a line, rows a paragraph",
			doc:  `<table><tr><th>Name</th><th>Price</th></tr><tr><td>Zoo</td><td>€12</td></tr></table>`,
			want: "Name\nPrice\n\nZoo\n€12",
		},
		{
			name: "omitted end tags still separate the items",
			doc:  `<ul><li>First item<li>Second item</ul><p>After the list`,
			want: "First item\nSecond item\n\nAfter the list",
		},
		{
			name: "stray end tags and a self-closing br are survived",
			doc:  `<p>A </br></span></div>B</p><p>C<br/>D</p>`,
			want: "A B\n\nC\nD",
		},
		{
			name: "a script may contain markup-looking text",
			doc:  `<script>if (a<b) { s = "</div>" }</script><p>ok</p>`,
			want: "ok",
		},
		{
			name: "a title inside an svg is the icon's label, not the page's",
			doc:  `<svg xmlns="http://www.w3.org/2000/svg"><title>Icon</title><path d="M0 0"/></svg><p>Body</p>`,
			want: "Body",
		},
		{
			name: "a document cut off mid-way yields what there was",
			doc:  `<p>Started and never fin`,
			want: "Started and never fin",
		},
		{
			name: "blank lines between paragraphs collapse to one",
			doc:  "<p>One</p>\n\n\n<p>Two</p>",
			want: "One\n\nTwo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, htmlToText([]byte(tc.doc)))
		})
	}
}

func TestHTMLToText_NothingReadable(t *testing.T) {
	for _, doc := range []string{"", "<html><head><title>x</title></head><body><script>1</script></body></html>"} {
		out := htmlToText([]byte(doc))
		assert.Equal(t, strings.TrimSpace(out), out, "no leading or trailing whitespace: %q", doc)
		if doc == "" {
			assert.Empty(t, out)
		}
	}
}
