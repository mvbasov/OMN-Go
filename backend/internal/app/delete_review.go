package app

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"net.basov.omngo/backend/internal/exchange"
	"net.basov.omngo/backend/internal/render"
	"net.basov.omngo/backend/internal/storage"
)

var reviewCSS = render.LoadTemplate("delete_review.css")
var reviewJS = render.LoadTemplate("delete_review.js")
var reviewTemplate = render.LoadTemplate("delete_review.html")

type trashChoice struct {
	item storage.TrashItem
	dest string
	hash string
}

type fileReview struct {
	action   string
	scopes   []deleteScope
	minutes  int
	revision uint64
	choices  []trashChoice
	addEntry bool
}

func scopeText(g deleteScope) string {
	kinds := "all eligible types"
	if len(g.Exts) > 0 {
		kinds = strings.Join(g.Exts, ", ")
	}
	return g.Dir + "/ · " + kinds
}

func customScope(root *os.Root, dir string) (deleteScope, bool) {
	g := deleteScope{Dir: dir, Label: "Directory"}
	ext := ".json"
	if strings.HasPrefix(dir, "md/incoming/") || dir == "md/incoming" {
		ext = ".md"
		g.Exts = []string{ext}
	} else if !strings.HasPrefix(dir, "html/") {
		return g, false
	}
	if _, err := storage.CheckPath(root, dir, true); err != nil {
		return g, false
	}
	return g, storage.TrashTarget(dir + "/example" + ext)
}

func (v *fileReview) selectScopes(root *os.Root, r *http.Request) bool {
	v.minutes, _ = strconv.Atoi(r.PostFormValue("minutes"))
	if v.minutes != 5 && v.minutes != 10 && v.minutes != 15 {
		return false
	}
	groups := deleteGroups()
	for _, id := range r.PostForm["group"] {
		i, err := strconv.Atoi(id)
		if err != nil || i < 0 || i >= len(groups) {
			return false
		}
		v.scopes = append(v.scopes, groups[i])
	}
	for _, raw := range r.PostForm["dir"] {
		dir := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		if dir == "" {
			continue
		}
		g, ok := customScope(root, dir)
		if !ok {
			return false
		}
		v.scopes = slices.DeleteFunc(v.scopes, func(other deleteScope) bool { return other.Dir == dir })
		v.scopes = append(v.scopes, g)
	}
	return len(v.scopes) > 0 && len(v.scopes) <= 32
}

func (v *fileReview) selectTrash(root *os.Root, r *http.Request) bool {
	v.addEntry = r.PostFormValue("incoming") == "1"
	ids := r.PostForm["entry"]
	destinations := map[string]bool{}
	if len(ids) == 0 || len(ids) > 100 {
		return false
	}
	items, _, err := storage.TrashList(root)
	if err != nil {
		return false
	}
	for _, item := range items {
		if !slices.Contains(ids, item.ID) {
			continue
		}
		dest := item.Name
		if alt := r.PostFormValue("rename"); alt != "" && v.action == "restore" {
			if len(ids) != 1 || !storage.SafeName(alt) || path.Base(alt) != alt || path.Ext(alt) != path.Ext(dest) {
				return false
			}
			dest = path.Dir(dest) + "/" + alt
			if !storage.TrashTarget(dest) {
				return false
			}
		}
		if v.action == "restore" && destinations[dest] {
			return false
		}
		destinations[dest] = true
		hash, err := item.Digest(root)
		if err != nil {
			return false
		}
		v.choices = append(v.choices, trashChoice{item, dest, hash})
	}
	return len(v.choices) == len(ids)
}

// Only the separate review form receives the secret.
func (a *App) reviewDelete(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid selection.", 400)
		return
	}
	d := &a.deletion
	d.mu.Lock()
	d.left()
	v := fileReview{action: r.PostFormValue("operation"), revision: d.revision}
	if d.reviews >= 8 {
		d.mu.Unlock()
		http.Error(w, "Close earlier reviews or wait two minutes.", 429)
		return
	}
	d.reviews++
	d.mu.Unlock()
	release := func() { d.mu.Lock(); d.reviews--; d.mu.Unlock() }
	root, err := os.OpenRoot(a.StorageDir)
	if err != nil {
		release()
		http.Error(w, "Cannot open storage.", 500)
		return
	}
	defer root.Close()
	valid := false
	switch v.action {
	case "allow":
		valid = v.selectScopes(root, r)
	case "restore", "purge":
		valid = v.selectTrash(root, r)
	}
	if !valid {
		release()
		http.Error(w, "Check the selection, directory and file names. Go back and try again.", 400)
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		release()
		http.Error(w, "Cannot start a private review.", 503)
		return
	}
	host := listener.Addr().String()
	link := "/" + rand.Text()
	secret := rand.Text()
	start := time.Now()
	var used atomic.Bool
	back := "/Config.html"
	if v.action != "allow" {
		back = "/OMNGoTrash.html"
	}
	base := "http://127.0.0.1:" + strconv.Itoa(a.serverPort())
	if strings.HasPrefix(r.Host, "localhost:") {
		base = "http://localhost:" + strconv.Itoa(a.serverPort())
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	srv.Handler = http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		out.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		out.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		out.Header().Set("X-Content-Type-Options", "nosniff")
		out.Header().Set("Referrer-Policy", "same-origin")
		if req.Host == host && req.Method == "GET" && req.URL.Path == "/review.js" {
			out.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			fmt.Fprint(out, reviewJS)
			return
		}
		if req.Host == host && req.Method == "GET" && req.URL.Path == "/review.css" {
			out.Header().Set("Content-Type", "text/css")
			fmt.Fprint(out, reviewCSS)
			return
		}
		if req.Host != host || req.URL.Path != link || !a.isLocalConnection(req) || used.Load() || remaining(start, 2*time.Minute) == 0 {
			http.NotFound(out, req)
			return
		}
		if req.Method == "GET" {
			render.WriteHTMLHeader(out)
			v.show(out, secret, base+back)
			return
		}
		req.Body = http.MaxBytesReader(out, req.Body, 2048)
		if req.Method != "POST" || req.Header.Get("Origin") != "http://"+host || req.PostFormValue("secret") != secret || remaining(start, 2*time.Minute) == 0 || !used.CompareAndSwap(false, true) {
			http.Error(out, "Review expired or invalid.", 403)
			return
		}
		message := "Canceled."
		if req.PostFormValue("decision") == "approve" {
			message = a.applyReview(v)
		}
		out.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(out, message)
		time.AfterFunc(time.Second, func() { srv.Close() })
	})
	timer := time.AfterFunc(2*time.Minute, func() { srv.Close() })
	go func() { defer release(); defer timer.Stop(); srv.Serve(listener) }()
	http.Redirect(w, r, "http://"+host+link, http.StatusSeeOther)
}

func (v fileReview) show(w http.ResponseWriter, secret, back string) {
	var lines []string
	var size int64
	for _, g := range v.scopes {
		lines = append(lines, scopeText(g))
	}
	for _, c := range v.choices {
		line := c.item.When + " UTC · " + c.item.Name
		if v.action == "restore" && v.addEntry && strings.HasPrefix(c.dest, "md/incoming/") {
			line += " · Add any missing entry to Incoming notes"
		}
		if c.item.Name != c.dest {
			line += " → " + c.dest
		}
		lines = append(lines, line)
		size += c.item.Info.Size()
	}
	title := "Restore files"
	info := fmt.Sprintf("%d selected · %d bytes. Existing files will stay in place.", len(lines), size)
	switch v.action {
	case "allow":
		title = fmt.Sprintf("Allow deletion for %d minutes", v.minutes)
		info = "Any local note script can move matching files to Trash, including new files. Subdirectories are excluded. Git sync can remove tracked files from other devices."
	case "purge":
		title = "Delete permanently"
		info = fmt.Sprintf("%d selected · %d bytes. You cannot restore these files from Trash after deletion.", len(lines), size)
	}
	fmt.Fprint(w, render.Fill(reviewTemplate, map[string]string{
		"TITLE":  render.EscapeHTML(title),
		"INFO":   render.EscapeHTML(info),
		"FILES":  render.EscapeHTML(strings.Join(lines, "\n")),
		"SECRET": secret,
		"BACK":   render.EscapeHTML(back),
	}))
}

func (a *App) applyReview(v fileReview) string {
	a.fileOps.Lock()
	defer a.fileOps.Unlock()
	root, err := os.OpenRoot(a.StorageDir)
	if err != nil {
		return "Cannot open storage."
	}
	defer root.Close()
	if v.action == "allow" {
		d := &a.deletion
		d.mu.Lock()
		defer d.mu.Unlock()
		d.left()
		if d.revision != v.revision {
			return "Permissions changed. Review them again."
		}
		for _, g := range v.scopes {
			if g.Label == "Directory" {
				if _, ok := customScope(root, g.Dir); !ok {
					return "Directory changed."
				}
			}
		}
		d.reset(v.scopes, time.Duration(v.minutes)*time.Minute)
		return fmt.Sprintf("File deletion is on for %d minutes.", v.minutes)
	}
	for _, c := range v.choices {
		hash, err := c.item.Digest(root)
		if err != nil || hash != c.hash {
			return "Trash changed. Review the selection again."
		}
	}
	var results []string
	for _, c := range v.choices {
		msg := "Deleted permanently."
		purge := v.action == "purge"
		if !purge {
			if _, err := root.Lstat(c.dest); !errors.Is(err, fs.ErrNotExist) {
				msg = "Destination exists. Select one entry and use a different name."
				if _, e := storage.CheckPath(root, c.dest, false); e == nil {
					if f, e := root.Open(c.dest); e == nil {
						h, e := storage.SHA256Hex(f)
						f.Close()
						if e == nil && h == c.hash {
							msg = "An identical file exists."
						}
					}
				}
				results = append(results, c.dest+" · "+msg)
				continue
			}
			if strings.HasPrefix(c.dest, "md/") {
				if _, err := storage.CheckPath(root, noteCachePath(c.dest), false); !errors.Is(err, fs.ErrNotExist) {
					results = append(results, c.dest+" · Check the HTML page or select a different name.")
					continue
				}
			}
		}
		if err := c.item.Apply(root, purge, c.dest); err != nil {
			msg = "Operation failed. Check Trash and the original directory."
		} else if !purge {
			msg = "Restored."
			a.markSearchIndexDirty()
			if v.addEntry && strings.HasPrefix(c.dest, "md/incoming/") {
				src, e := readIncoming(root)
				if e != nil {
					msg += " Check Incoming notes."
				} else if !exchange.HasArrival(src, c.dest) {
					if clearNoteCache(root, indexFile) != nil || a.exchange().RestoreArrival(c.dest, time.Now()) != nil {
						msg += " Check Incoming notes."
					}
				}
			}
		}
		results = append(results, c.dest+" · "+msg)
	}
	return strings.Join(results, "\n")
}

func (a *App) serveTrash(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	root, err := os.OpenRoot(a.StorageDir)
	if err != nil {
		http.Error(w, "Cannot open storage.", 500)
		return
	}
	defer root.Close()
	items, skipped, err := storage.TrashList(root)
	if err != nil {
		http.Error(w, "Cannot read Trash.", 500)
		return
	}
	var b strings.Builder
	var total int64
	for _, item := range items {
		total += item.Info.Size()
	}
	fmt.Fprintf(&b, `<div class="omn-card"><h2 class="omn-card-title">Trash</h2><p>%d files · %d bytes on this device</p>`, len(items), total)
	if skipped > 0 {
		fmt.Fprintf(&b, "<p>Check %d unrecognized entries in local-trash/ with a file manager.</p>", skipped)
	}
	if len(items) > 0 {
		b.WriteString(`<form action="/api/delete/review" method="post"><p>Choose versions to restore or delete permanently. Check the selection on the next page.</p>`)
		for _, item := range items {
			fmt.Fprintf(&b, `<label class="omn-trash-row"><input type="checkbox" name="entry" value="%s"><span><strong>%s</strong><br><small>%s UTC · %d bytes</small></span></label>`, render.EscapeHTML(item.ID), render.EscapeHTML(item.Name), item.When, item.Info.Size())
		}
		b.WriteString(`<p><label>New name for one restored file (optional)<br><input name="rename" autocomplete="off"></label></p>
 <p><label><input name="incoming" value="1" type="checkbox" checked> Add missing entries for restored incoming notes</label></p>
 <button class="omn-btn" name="operation" value="restore">Restore</button>
 <button class="omn-btn" name="operation" value="purge">Delete permanently</button></form>`)
	}
	b.WriteString(`<p><a href="/Config.html">Config</a></p></div>`)
	a.renderPage(w, 200, "OMNGoTrash", render.PageHeader("Trash", "System"), b.String())
}
