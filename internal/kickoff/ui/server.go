package ui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

//go:embed page
var page embed.FS

// secretHeader carries the run's secret. A page of another website can't send
// it: it doesn't know the secret, and the browser refuses the header.
const secretHeader = "X-Kickoff-Secret"

// pollWait is how long a state request waits for a change.
const pollWait = 25 * time.Second

// server is the review page and the prototype, each on its own port and so its
// own origin: the scripts of a prototype can't reach the review page.
type server struct {
	session   *session
	url       string // the page's address, with the secret after the #
	secret    string
	review    *http.Server
	prototype *http.Server

	loaded   chan struct{} // closed once a browser loaded the page
	loadOnce sync.Once

	uploads sync.RWMutex // read-locked while a zip is received
	closed  bool         // no more uploads
}

// listen is a variable so tests can break the connection.
var listen = net.Listen

// startServer listens on two free ports of this computer only. It calls fail
// when one of them stops working.
func startServer(l kickoff.Layout, f flow, fail func(error)) (*server, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("make the review page's secret: %w", err)
	}
	reviewL, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("start the review page: %w", err)
	}
	prototypeL, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		reviewL.Close()
		return nil, fmt.Errorf("start the prototype's address: %w", err)
	}
	reviewURL, prototypeURL := "http://"+reviewL.Addr().String(), "http://"+prototypeL.Addr().String()
	session, err := newSession(l, f, prototypeURL)
	if err != nil {
		return nil, errors.Join(err, reviewL.Close(), prototypeL.Close())
	}
	s := &server{session: session, secret: hex.EncodeToString(raw), loaded: make(chan struct{})}
	// The part after the # stays in the browser: it is in no request, no log
	// and no referrer.
	s.url = reviewURL + "/#" + s.secret
	s.review = &http.Server{Handler: onlyHost(reviewL.Addr().String(), s.reviewHandler(reviewURL, prototypeURL)), ReadHeaderTimeout: 10 * time.Second}
	s.prototype = &http.Server{Handler: onlyHost(prototypeL.Addr().String(), prototypeHandler(l, reviewURL)), ReadHeaderTimeout: 10 * time.Second}
	serve := func(srv *http.Server, l net.Listener, what string) {
		if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			fail(fmt.Errorf("the local server of %s stopped working: %w; approved steps are kept, run `%s` again to continue", what, err, f.Command))
		}
	}
	go serve(s.review, reviewL, "the review page")
	go serve(s.prototype, prototypeL, "the prototype")
	return s, nil
}

// waitLoaded opens the page and waits until the browser loaded it. That open
// did not fail is not enough: in a remote session, for example, it can start
// and show nothing.
func (s *server) waitLoaded(ctx context.Context, open func(url string) error) error {
	opened := make(chan error, 1)
	go func() { opened <- open(s.url) }()
	deadline := time.After(openWait)
	for {
		select {
		case <-s.loaded:
			return nil
		case err := <-opened:
			if err != nil {
				return fmt.Errorf("%w: %w", ErrNotOpened, err)
			}
		case <-deadline:
			return fmt.Errorf("%w: it was not loaded within %v", ErrNotOpened, openWait)
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// close ends both servers, letting a response that is on its way arrive.
func (s *server) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, srv := range []*http.Server{s.review, s.prototype} {
		if srv.Shutdown(ctx) != nil {
			srv.Close()
		}
	}
	s.closeUploads()
}

// onlyHost refuses a request for another host name, so a website can't reach
// this server through a name it points at 127.0.0.1 (DNS rebinding).
func onlyHost(host string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "unknown host: open the address kickoff printed in the terminal", http.StatusForbidden)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *server) reviewHandler(self, prototypeURL string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { servePage(w, "index.html") })
	mux.HandleFunc("GET /{file}", func(w http.ResponseWriter, r *http.Request) { servePage(w, r.PathValue("file")) })
	mux.HandleFunc("GET /api/state", s.withSecret(self, s.getState))
	mux.HandleFunc("GET /api/step", s.withSecret(self, s.getStep))
	mux.HandleFunc("POST /api/answer", s.withSecret(self, s.postAnswer))
	mux.HandleFunc("POST /api/message", s.withSecret(self, s.postMessage))
	mux.HandleFunc("POST /api/halt", s.withSecret(self, s.postHalt))
	mux.HandleFunc("POST /api/mockups", s.withSecret(self, s.postMockups))
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-src " + prototypeURL +
		"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

// servePage serves one file of the page folder; a new file there needs no
// change here.
func servePage(w http.ResponseWriter, name string) {
	kind := prototypeTypes[path.Ext(name)]
	data, err := page.ReadFile("page/" + name)
	if err != nil || kind == "" {
		http.Error(w, "there is no such file on this page", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Write(data)
}

// withSecret refuses a request without the run's secret, or one another
// website sent.
func (s *server) withSecret(self string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(secretHeader)), []byte(s.secret)) != 1 {
			fail(w, http.StatusForbidden, "this page has no valid key: open the address kickoff printed in the terminal")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != self {
			fail(w, http.StatusForbidden, "the request comes from another website")
			return
		}
		next(w, r)
	}
}

func fail(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// getState answers with the view once it is newer than ?seen=<version>, or
// after pollWait with the same one.
func (s *server) getState(w http.ResponseWriter, r *http.Request) {
	seen := -1
	if q := r.URL.Query().Get("seen"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil {
			fail(w, http.StatusBadRequest, "seen is not a number")
			return
		}
		seen = n
	}
	timeout := time.After(pollWait)
	se := s.session
	if seen < 0 { // the page was loaded
		s.loadOnce.Do(func() { close(s.loaded) })
		se.readStories()
	}
	for waited := false; ; {
		se.mu.Lock()
		v, changed := se.view, se.changed
		se.mu.Unlock()
		if v.Version != seen || waited {
			v.useCaseStates = se.useCaseStates()
			data, err := json.Marshal(v)
			if err != nil {
				fail(w, http.StatusInternalServerError, err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write(data); err != nil {
				return // the page is gone; the next one asks again
			}
			se.mu.Lock()
			se.delivered = max(se.delivered, v.Version)
			se.wake()
			se.mu.Unlock()
			return
		}
		select {
		case <-changed:
		case <-timeout:
			waited = true
		case <-r.Context().Done():
			return
		}
	}
}

func (s *server) postAnswer(w http.ResponseWriter, r *http.Request) {
	var req request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "unreadable answer: "+err.Error())
		return
	}
	if err := req.fillText(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.session.submit(req); errors.Is(err, errStale) {
		fail(w, http.StatusConflict, err.Error())
		return
	} else if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// prototypeTypes are set explicitly: on Windows the registry can give .js or
// .css a type the browser refuses.
var prototypeTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".svg": "image/svg+xml",
}

// prototypeHandler serves the files in docs/prototype and nothing else: os.Root
// refuses a path or a link that leads outside the folder, and the folder
// itself must not be a link. Its pages get the script that points at parts on the way.
func prototypeHandler(l kickoff.Layout, reviewURL string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		if err := kickoff.RefuseLinkedPrototype(l); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		// Opened per request: an open folder can't be replaced on Windows.
		root, err := os.OpenRoot(l.Abs(kickoff.PrototypeDir))
		if err != nil {
			http.Error(w, "no prototype yet", http.StatusNotFound)
			return
		}
		defer root.Close()
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' "+reviewURL)
		if servePointed(w, r, root, reviewURL) {
			return
		}
		if t := prototypeTypes[strings.ToLower(path.Ext(r.URL.Path))]; t != "" {
			w.Header().Set("Content-Type", t)
		}
		http.FileServerFS(root.FS()).ServeHTTP(w, r)
	})
}

// generalGroup holds the pages that name no kind of user.
const generalGroup = "General"

// prototypePages lists the pages and images in docs/prototype, grouped by kind of
// user: the general group first, then the others in the order of their pages.
func prototypePages(l kickoff.Layout) ([]prototypePage, error) {
	if err := kickoff.RefuseLinkedPrototype(l); err != nil {
		return nil, err
	}
	dir := l.Abs(kickoff.PrototypeDir)
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".html", ".htm", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list the prototype: %w", err)
	}
	rank := func(f string) int {
		switch {
		case f == "index.html":
			return 0
		case f == "screens.html":
			return 1
		case strings.HasSuffix(strings.ToLower(f), ".html"), strings.HasSuffix(strings.ToLower(f), ".htm"):
			return 2
		}
		return 3
	}
	sort.SliceStable(files, func(i, j int) bool { return rank(files[i]) < rank(files[j]) })
	pages := make([]prototypePage, 0, len(files))
	groups := []string{generalGroup}
	for i, f := range files {
		m := prototypePage{File: f, Title: f, Group: generalGroup, Start: i == 0}
		if rank(f) < 3 {
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
			if err != nil {
				return nil, fmt.Errorf("read the title of the prototype %s: %w", f, err)
			}
			if t := pageTitle(string(data)); t != "" {
				m.Title = t
			}
			if a := pageActor(string(data)); a != "" {
				m.Group = a
			}
		}
		// "customer" and "Customer" are one group.
		at := slices.IndexFunc(groups, func(g string) bool { return strings.EqualFold(g, m.Group) })
		if at < 0 {
			at = len(groups)
			groups = append(groups, m.Group)
		}
		m.Group = groups[at]
		pages = append(pages, m)
	}
	sort.SliceStable(pages, func(i, j int) bool {
		return slices.Index(groups, pages[i].Group) < slices.Index(groups, pages[j].Group)
	})
	return pages, nil
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlContent = regexp.MustCompile(`(?i)<(body|svg)[\s>]`)
	htmlTitle   = regexp.MustCompile(`(?is)<title(?:\s[^>]*)?>(.*?)</title\s*>`)
	htmlActor   = regexp.MustCompile(`(?is)<!--\s*actors?:(.*?)-->`)
)

// pageTitle is the text of the page's <title>, or "" when it has none. The
// <title> of a drawing inside the page is not the page's.
func pageTitle(page string) string {
	page = htmlComment.ReplaceAllString(page, "")
	if at := htmlContent.FindStringIndex(page); at != nil {
		page = page[:at[0]]
	}
	m := htmlTitle.FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return plainText(m[1])
}

// pageActor is the first kind of user the page names in a comment such as
// <!-- actor: Customer -->, or "" when it names none.
func pageActor(page string) string {
	for _, m := range htmlActor.FindAllStringSubmatch(page, -1) {
		for _, name := range strings.FieldsFunc(m[1], func(r rune) bool { return strings.ContainsRune(",;\r\n", r) }) {
			if name = plainText(name); name != "" {
				return name
			}
		}
	}
	return ""
}

// plainText resolves entities such as &amp; and puts the text on one line.
func plainText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}
