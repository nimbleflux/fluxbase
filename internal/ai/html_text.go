package ai

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// minPreferredMainText is how much text a <main> or <article> element must
// hold to be preferred over the rest of the page on length alone.
const minPreferredMainText = 200

// htmlToText extracts the visible text of an HTML document.
//
// Elements that render nothing (script, style, …) are dropped. Navigation,
// footers, asides and forms are held apart, and the text of a <main> or
// <article> element is returned instead of the whole page when it carries
// the content — a search hit's article should not be crowded out by the
// site chrome around it.
func htmlToText(doc []byte) string {
	e := &htmlTextExtractor{}
	z := html.NewTokenizer(bytes.NewReader(doc))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return e.result()
		case html.TextToken:
			e.text(z.Text())
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			e.start(string(name))
		case html.EndTagToken:
			name, _ := z.TagName()
			e.end(string(name))
		}
	}
}

// htmlTextExtractor is the state of one htmlToText pass.
type htmlTextExtractor struct {
	// stack holds the open elements in document order; each remembers
	// what it changed so closing it undoes exactly that.
	stack []htmlElement

	skip    int // inside an element that renders nothing
	aside   int // inside navigation, a footer, an aside or a form
	deep    int // inside <main> or <article>
	pre     int // inside <pre>
	inTitle bool

	page    strings.Builder // visible text outside the aside elements
	article strings.Builder // the same, inside <main>/<article> only
	title   strings.Builder

	// How many newlines wait for the next text: one after a line-level
	// element, two after a paragraph-level one, so the model can tell
	// paragraphs apart.
	pageBreak, artBreak int
}

type htmlElement struct {
	name               string
	skip, aside        bool
	deep, pre, isTitle bool // "isTitle" marks <title>
}

func (e *htmlTextExtractor) text(data []byte) {
	if e.inTitle {
		e.title.WriteString(collapseSpace(data))
		return
	}
	if e.skip > 0 || e.aside > 0 {
		return
	}
	s := string(data)
	if e.pre == 0 {
		s = collapseSpace(data)
	}
	if strings.TrimSpace(s) == "" {
		return
	}
	e.emit(&e.page, &e.pageBreak, s)
	if e.deep > 0 {
		e.emit(&e.article, &e.artBreak, s)
	}
}

func (e *htmlTextExtractor) start(name string) {
	if htmlVoidElements[name] {
		if name == "br" {
			e.breakLines(1)
		}
		return
	}
	el := htmlElement{name: name}
	switch {
	case htmlNonRenderedElements[name]:
		e.skip++
		el.skip = true
	case name == "pre":
		e.pre++
		el.pre = true
	case name == "main" || name == "article":
		e.deep++
		el.deep = true
	case name == "nav" || name == "aside" || name == "footer" || name == "form" ||
		(name == "header" && e.deep == 0):
		// A page-level header is the site's; inside an article it holds
		// the headline, which is content.
		e.aside++
		el.aside = true
	}
	// A <title> inside an <svg> is the icon's label, not the page's.
	if el.isTitle = name == "title" && e.skip == 0; el.isTitle {
		e.inTitle = true
	}
	if htmlBlockElements[name] {
		e.breakLines(1)
	}
	e.stack = append(e.stack, el)
}

func (e *htmlTextExtractor) end(name string) {
	if htmlVoidElements[name] {
		return
	}
	// Close the innermost open element of this name and whatever was opened
	// inside it: HTML lets authors omit end tags (<li>, <p>).
	i := len(e.stack) - 1
	for i >= 0 && e.stack[i].name != name {
		i--
	}
	if i < 0 {
		return
	}
	for j := len(e.stack) - 1; j >= i; j-- {
		el := e.stack[j]
		if el.skip {
			e.skip--
		}
		if el.aside {
			e.aside--
		}
		if el.deep {
			e.deep--
		}
		if el.pre {
			e.pre--
		}
		if el.isTitle {
			e.inTitle = false
			e.closeTitle()
		}
	}
	e.stack = e.stack[:i]
	if htmlParagraphElements[name] {
		e.breakLines(2)
	} else if htmlBlockElements[name] {
		e.breakLines(1)
	}
}

// emit writes text to a buffer, starting the waiting number of lines first.
func (e *htmlTextExtractor) emit(b *strings.Builder, pending *int, s string) {
	if *pending > 0 {
		b.WriteString(strings.Repeat("\n", *pending))
		*pending = 0
		s = strings.TrimLeft(s, " ")
	}
	b.WriteString(s)
}

// breakLines asks for n newlines before the next text. A larger request
// already waiting is kept.
func (e *htmlTextExtractor) breakLines(n int) {
	e.pageBreak, e.artBreak = max(e.pageBreak, n), max(e.artBreak, n)
}

func (e *htmlTextExtractor) closeTitle() {
	t := strings.TrimSpace(e.title.String())
	if t != "" {
		e.emit(&e.page, &e.pageBreak, t)
		e.breakLines(2)
	}
}

// result picks the article's text when it carries the content, else the
// page's.
func (e *htmlTextExtractor) result() string {
	article := normalizeLines(e.article.String())
	page := normalizeLines(e.page.String())
	switch {
	case article == "":
		return page
	case page == "", len([]rune(article)) >= minPreferredMainText, 2*len(article) >= len(page):
		return article
	default:
		return page
	}
}

// normalizeLines trims every line and collapses runs of blank lines to one.
func normalizeLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		if line = strings.TrimSpace(line); line == "" {
			blank = len(out) > 0
			continue
		}
		if blank {
			out = append(out, "")
			blank = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// collapseSpace replaces each run of whitespace with a single space and
// keeps one space at either edge when the text had whitespace there. Inline
// neighbours must stay apart ("a <b>b</b>" must not read "ab"), and whether
// they do is decided here, the only place that sees the raw text.
func collapseSpace(data []byte) string {
	var body strings.Builder
	body.Grow(len(data))
	space := false
	for _, r := range string(data) {
		if unicode.IsSpace(r) {
			space = body.Len() > 0
			continue
		}
		if space {
			body.WriteByte(' ')
		}
		space = false
		body.WriteRune(r)
	}
	if body.Len() == 0 {
		return ""
	}
	var b strings.Builder
	if first, _ := utf8.DecodeRune(data); unicode.IsSpace(first) {
		b.WriteByte(' ')
	}
	b.WriteString(body.String())
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

// htmlVoidElements have no end tag, so nothing of them is pushed on the stack.
var htmlVoidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true, "wbr": true,
}

// htmlNonRenderedElements put nothing on the page.
var htmlNonRenderedElements = map[string]bool{
	"script": true, "style": true, "noscript": true, "noembed": true, "noframes": true,
	"template": true, "svg": true, "math": true, "iframe": true, "object": true,
	"canvas": true, "select": true, "textarea": true, "dialog": true,
}

// htmlParagraphElements end a paragraph: what follows them starts after a
// blank line.
var htmlParagraphElements = map[string]bool{
	"blockquote": true, "div": true, "dl": true, "figure": true, "h1": true, "h2": true,
	"h3": true, "h4": true, "h5": true, "h6": true, "ol": true, "p": true, "pre": true,
	"table": true, "tr": true, "ul": true,
}

// htmlBlockElements start a line of their own.
var htmlBlockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true, "body": true,
	"caption": true, "dd": true, "details": true, "dir": true, "div": true, "dl": true,
	"dt": true, "fieldset": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "html": true, "legend": true, "li": true, "main": true,
	"menu": true, "nav": true, "ol": true, "p": true, "pre": true, "section": true,
	"summary": true, "table": true, "tbody": true, "td": true, "tfoot": true, "th": true,
	"thead": true, "title": true, "tr": true, "ul": true,
}
