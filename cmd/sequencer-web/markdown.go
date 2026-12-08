package main

import (
	"bytes"
	"html/template"
	"log"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// markdown renders GitHub-flavored markdown (tables, strikethrough, autolinks,
// task lists). It is not built WithUnsafe, so it drops raw HTML and links with
// dangerous schemes such as javascript:.
var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// renderMarkdown renders src for a page. Its output may be marked safe
// (template.HTML) because the renderer never passes through the source's own
// HTML: the user's markdown cannot inject markup or scripts.
func renderMarkdown(src string) template.HTML {
	var buf bytes.Buffer
	if err := markdown.Convert([]byte(src), &buf); err != nil {
		log.Printf("rendering markdown: %v", err)
		return template.HTML("<pre>" + template.HTMLEscapeString(src) + "</pre>")
	}
	return template.HTML(buf.String())
}
