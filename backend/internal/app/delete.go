package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"net.basov.omngo/backend/internal/config"
	"net.basov.omngo/backend/internal/exchange"
	"net.basov.omngo/backend/internal/storage"
)

type deletionState struct {
	mu       sync.Mutex
	revision uint64
	start    time.Time
	duration time.Duration
	scopes   []deleteScope
	tokens   map[string]deleteToken
	reviews  int
}

type deleteScope struct {
	Dir   string   `json:"dir"`
	Label string   `json:"label"`
	Exts  []string `json:"extensions"`
}

func deleteGroups() []deleteScope {
	var groups []deleteScope
	for _, tree := range config.UserFileTrees {
		groups = append(groups, deleteScope{"html/" + tree.Dir, tree.Label, tree.Exts})
	}
	return append(groups, deleteScope{"md/incoming", "Incoming notes", []string{".md"}},
		deleteScope{"html/js/add-ons", "Add-on scripts", []string{".js", ".mjs"}},
		deleteScope{"html/json", "JSON data", []string{".json"}})
}

func permits(scopes []deleteScope, name string) bool {
	if !storage.TrashTarget(name) {
		return false
	}
	for _, g := range scopes {
		if path.Dir(name) == g.Dir && (len(g.Exts) == 0 || slices.Contains(g.Exts, strings.ToLower(path.Ext(name)))) {
			return true
		}
	}
	return false
}

// Count sleep time. Reject a clock reading before the start.
func remaining(start time.Time, d time.Duration) time.Duration {
	now := time.Now()
	wall := now.UnixMilli() - start.UnixMilli()
	if d <= 0 || wall < 0 || wall >= d.Milliseconds() {
		return 0
	}
	return max(0, d-max(now.Sub(start), time.Duration(wall)*time.Millisecond))
}

func (d *deletionState) reset(scopes []deleteScope, duration time.Duration) {
	d.revision++
	d.scopes = scopes
	d.start = time.Now()
	d.duration = duration
	d.tokens = make(map[string]deleteToken)
}

func (d *deletionState) left() time.Duration {
	left := remaining(d.start, d.duration)
	if left == 0 && len(d.scopes) > 0 {
		d.reset(nil, 0)
	}
	return left
}

type deleteToken struct {
	name, digest, row string
	info              fs.FileInfo
	start             time.Time
	duration          time.Duration
}

type deleteRequest struct {
	Name  string `json:"name"`
	SHA   string `json:"sha256"`
	Row   string `json:"incomingRow"`
	Token string `json:"token"`
}

func (a *App) localDelete(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !a.isLocalConnection(r) {
		a.deleteError(w, 403, "Use this device.")
		return false
	}
	return true
}

func (a *App) deleteError(w http.ResponseWriter, code int, msg string) {
	a.writeJSON(w, code, map[string]string{"error": msg})
}

func (a *App) deleteStatus(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	d := &a.deletion
	d.mu.Lock()
	left := d.left()
	scopes := slices.Clone(d.scopes)
	rev := d.revision
	d.mu.Unlock()
	result := map[string]any{"remainingMs": left.Milliseconds(), "revision": rev, "scopes": scopes, "groups": deleteGroups()}
	if left > 0 && r.URL.Query().Get("incoming") == "1" {
		root, err := os.OpenRoot(a.StorageDir)
		if err != nil {
			a.deleteError(w, 500, "Cannot open storage.")
			return
		}
		defer root.Close()
		src, err := readIncoming(root)
		if err != nil {
			a.deleteError(w, 409, "Cannot read Incoming notes.")
			return
		}
		var rows []exchange.Arrival
		for name, row := range exchange.Arrivals(src) {
			if !permits(scopes, name) {
				continue
			}
			if _, err := storage.CheckPath(root, name, false); err == nil {
				rows = append(rows, row)
			}
		}
		result["rows"] = rows
	}
	a.writeJSON(w, 200, result)
}

func (a *App) restrictDelete(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if r.ParseForm() != nil {
		a.deleteError(w, 400, "Invalid selection.")
		return
	}
	dir := r.PostFormValue("remove")
	d := &a.deletion
	d.mu.Lock()
	left := d.left()
	if dir == "" {
		d.reset(nil, 0)
	} else {
		scopes := slices.DeleteFunc(slices.Clone(d.scopes), func(g deleteScope) bool { return g.Dir == dir })
		if len(scopes) == 0 {
			left = 0
		}
		if len(scopes) != len(d.scopes) {
			d.revision++
			d.scopes = scopes
			d.tokens = nil
			if left == 0 {
				d.duration = 0
			}
		}
	}
	d.mu.Unlock()
	a.deleteStatus(w, r)
}

const indexFile = "md/" + exchange.IncomingIndexName + ".md"

func readIncoming(root *os.Root) (string, error) {
	if _, err := storage.CheckPath(root, indexFile, false); err != nil {
		return "", err
	}
	b, err := root.ReadFile(indexFile)
	return string(b), err
}

func (a *App) hashBytes(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	digest, err := storage.SHA256Hex(http.MaxBytesReader(w, r.Body, a.maxUploadBytes()))
	if err != nil {
		a.deleteError(w, 413, "Cannot read the data within the upload limit.")
		return
	}
	a.writeJSON(w, 200, map[string]string{"sha256": digest})
}

func (a *App) deletionAPI(w http.ResponseWriter, r *http.Request) {
	if !a.localDelete(w, r) {
		return
	}
	var q deleteRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(&struct{}{}) != io.EOF || !storage.SafeName(q.Name) {
		a.deleteError(w, 400, "Invalid file request.")
		return
	}
	confirm := r.URL.Path == "/api/delete/confirm"
	read := r.URL.Path == "/api/delete/read"
	d := &a.deletion
	// Lock files before permissions. Release permissions during hashing.
	a.fileOps.Lock()
	defer a.fileOps.Unlock()
	d.mu.Lock()
	left := d.left()
	rev := d.revision
	t, ok := d.tokens[q.Token]
	if confirm {
		delete(d.tokens, q.Token)
	}
	allowed := left > 0 && permits(d.scopes, q.Name)
	d.mu.Unlock()
	fail := func(code int, msg string) { a.deleteError(w, code, msg) }
	if !allowed {
		fail(403, "File deletion is off or this file is outside the selection.")
		return
	}
	if confirm {
		if !ok || remaining(t.start, t.duration) == 0 {
			fail(410, "The token is invalid or expired.")
			return
		}
		if q.Name != t.name {
			fail(409, "The file name changed.")
			return
		}
		q.SHA, q.Row = t.digest, t.row
	} else if !read {
		if b, err := hex.DecodeString(q.SHA); err != nil || len(b) != sha256.Size || q.SHA != strings.ToLower(q.SHA) {
			fail(400, "Invalid SHA-256 digest.")
			return
		}
	}
	root, err := os.OpenRoot(a.StorageDir)
	if err != nil {
		fail(500, "Cannot open storage.")
		return
	}
	defer root.Close()
	info, err := storage.CheckPath(root, q.Name, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			fail(404, "The file is absent.")
		} else {
			fail(403, "Cannot access this file.")
		}
		return
	}
	if read && q.Row == "" {
		fail(400, "Select an incoming entry.")
		return
	}
	if q.Row != "" {
		src, e := readIncoming(root)
		if e != nil || exchange.Arrivals(src)[q.Name].ID != q.Row {
			fail(409, "The incoming entry changed. Reload the page.")
			return
		}
	}
	f, err := root.Open(q.Name)
	if err != nil {
		fail(409, "Cannot open the selected file.")
		return
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		f.Close()
		fail(409, "The file changed.")
		return
	}
	if read {
		limit := a.maxUploadBytes()
		if info.Size() > limit {
			f.Close()
			fail(413, "The file exceeds the upload limit.")
			return
		}
		b, e := io.ReadAll(io.LimitReader(f, limit+1))
		f.Close()
		if e != nil || int64(len(b)) != info.Size() {
			fail(409, "The file changed.")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(b)
		return
	}
	digest, err := storage.SHA256Hex(f)
	f.Close()
	if err != nil || digest != q.SHA || confirm && (!os.SameFile(t.info, info) || t.info.Size() != info.Size() || !t.info.ModTime().Equal(info.ModTime())) {
		fail(409, "The file changed. Review it again.")
		return
	}
	d.mu.Lock()
	left = d.left()
	if left <= 0 || rev != d.revision {
		d.mu.Unlock()
		fail(403, "File permission changed.")
		return
	}
	if !confirm {
		for k, v := range d.tokens {
			if remaining(v.start, v.duration) == 0 {
				delete(d.tokens, k)
			}
		}
		if len(d.tokens) >= 128 {
			d.mu.Unlock()
			fail(429, "Too many pending requests.")
			return
		}
		token := rand.Text()
		ttl := min(30*time.Second, left)
		if d.tokens == nil {
			d.tokens = map[string]deleteToken{}
		}
		d.tokens[token] = deleteToken{q.Name, digest, q.Row, info, time.Now(), ttl}
		d.mu.Unlock()
		a.writeJSON(w, 200, map[string]any{"name": q.Name, "size": info.Size(), "modified": info.ModTime().UTC(), "token": token, "expiresInMs": ttl.Milliseconds()})
		return
	}
	if err := clearNoteCache(root, q.Name); err != nil {
		d.mu.Unlock()
		fail(500, "Cannot clear the page cache.")
		return
	}
	if remaining(t.start, t.duration) == 0 || d.left() == 0 {
		d.mu.Unlock()
		fail(410, "The token expired.")
		return
	}
	id, err := storage.MoveToTrash(root, q.Name, info)
	d.mu.Unlock()
	if err != nil {
		fail(500, "Cannot move the file to Trash.")
		return
	}
	result := map[string]any{"moved": true, "name": q.Name, "id": id}
	if q.Row != "" {
		src, e := readIncoming(root)
		after, match := exchange.WithoutArrival(src, q.Name, q.Row)
		updated := e == nil && match && clearNoteCache(root, indexFile) == nil && a.writeNoteSource(exchange.IncomingIndexName, []byte(after)) == nil
		result["indexUpdated"] = updated
		if !updated {
			result["warning"] = "The file is in Trash. Check the remaining entry in Incoming notes."
		}
	}
	a.markSearchIndexDirty()
	a.writeJSON(w, 200, result)
}

func noteCachePath(name string) string {
	return "html/" + strings.TrimSuffix(name[3:], ".md") + ".html"
}

func clearNoteCache(root *os.Root, name string) error {
	if !strings.HasPrefix(name, "md/") {
		return nil
	}
	cache := noteCachePath(name)
	_, err := storage.CheckPath(root, cache, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return root.Remove(cache)
}
