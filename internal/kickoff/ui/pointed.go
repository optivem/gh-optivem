package ui

import (
	"bytes"
	"html"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// prototypeScript is added to every HTML page while it is served.
const (
	prototypeScript    = "/__kickoff/prototype_page.js"
	prototypeScriptTag = `<script src="` + prototypeScript + `"></script>`
	imageQuery         = "kickoff-image" // asks for an image inside a page
)

// servePointed serves a prototype page with that script, so the user can point at
// its parts. An image is served inside a page that has the script when it is
// asked for with ?kickoff-image or fills a frame by itself, as after a click on
// a link to it; an <img> gets the file. It returns false for every other
// request. The file on disk is never changed.
func servePointed(w http.ResponseWriter, r *http.Request, root *os.Root, reviewURL string) bool {
	if r.URL.Path == prototypeScript {
		script, err := page.ReadFile("page/prototype_page.js")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return true
		}
		w.Header().Set("Content-Type", prototypeTypes[".js"])
		w.Write([]byte(strings.Replace(string(script), "REVIEW_ORIGIN", reviewURL, 1)))
		return true
	}
	// A page that a prototype's own script reads as data stays as it is.
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "", "document", "iframe", "frame":
	default:
		return false
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if strings.HasSuffix(r.URL.Path, "/") {
		name = path.Join(name, "index.html")
	}
	kind := prototypeKind(name)
	dest := r.Header.Get("Sec-Fetch-Dest")
	if kind == "" || kind == kindImage && r.URL.RawQuery != imageQuery && dest != "iframe" && dest != "frame" {
		return false
	}
	info, err := root.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return false // the file server says why
	}
	w.Header().Set("Content-Type", prototypeTypes[".html"])
	if kind == kindImage {
		serveBytes(w, r, imagePage(path.Base(name)))
		return true
	}
	data, err := root.ReadFile(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return true
	}
	serveBytes(w, r, withScript(data))
	return true
}

const (
	kindPage  = "page"
	kindImage = "image"
)

func prototypeKind(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return kindPage
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return kindImage
	}
	return ""
}

// withScript puts the script behind everything else, where a page without
// <head> or <body> takes it too and a doctype stays first. The script removes
// its own tag, so the page's styles and scripts see the page as it was written.
func withScript(data []byte) []byte {
	if bytes.HasPrefix(data, []byte{0xFE, 0xFF}) || bytes.HasPrefix(data, []byte{0xFF, 0xFE}) {
		return data // UTF-16: the tag would be unreadable text at the end
	}
	return append(data[:len(data):len(data)], "\n"+prototypeScriptTag...)
}

func imagePage(file string) []byte {
	name := html.EscapeString(file)
	return withScript([]byte(`<!doctype html>
<html data-kickoff-image>
<meta charset="utf-8">
<title>` + name + `</title>
<style>body { margin: 0; } img { display: block; max-width: 100%; }</style>
<body><img src="./` + html.EscapeString(url.PathEscape(file)) + `" alt="` + name + `">`))
}

func serveBytes(w http.ResponseWriter, r *http.Request, data []byte) {
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}
