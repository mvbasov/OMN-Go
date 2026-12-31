package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"net.basov.omngo/backend/internal/exchange"
	"net.basov.omngo/backend/internal/storage"
)

func deletionCall(a *App, action string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return routeServe(a, httptest.NewRequest("POST", "/api/delete/"+action, strings.NewReader(string(b))))
}

func mustStore(t *testing.T, a *App, name, text string) {
	t.Helper()
	f := a.layout().File(name)
	if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func allowIncoming(a *App) {
	a.deletion.reset([]deleteScope{{"md/incoming", "Incoming notes", []string{".md"}}}, 5*time.Minute)
}

func prepareFile(t *testing.T, a *App, name, text, row string) deleteRequest {
	t.Helper()
	sha, _ := storage.SHA256Hex(strings.NewReader(text))
	resp := deletionCall(a, "prepare", deleteRequest{Name: name, SHA: sha, Row: row})
	var result deleteRequest
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &result) != nil || result.Token == "" || result.Name != name {
		t.Fatalf("Prepare failed. %s", resp.Body.String())
	}
	return result
}

func TestIncomingTrashAndRestore(t *testing.T) {
	a := newTestApp(t)
	allowIncoming(a)
	const name = "md/incoming/My note.md"
	const installed = "md/Tools/Permanent.md"
	const before = "Title: Incoming notes\n\n<!-- omn-go-incoming-list -->\n"
	const line = "* <span class=\"omn-incoming-when\">2026-12-31 13:15</span> · [My note](My%20note.html) · [✓ Installed 2.0](/Tools/Permanent.html)\n"
	const after = "\nKeep this line.\n"
	src := before + line + after
	mustStore(t, a, indexFile, src)
	mustStore(t, a, name, "v1")
	mustStore(t, a, installed, "keep")
	mustStore(t, a, "html/incoming/My note.html", "stale")
	row := exchange.Arrivals(src)[name]
	if row.ID == "" {
		t.Fatal("Missing entry.")
	}
	read := deletionCall(a, "read", deleteRequest{Name: name, Row: row.ID})
	if read.Body.String() != "v1" {
		t.Fatal(read.Body.String())
	}
	q := prepareFile(t, a, name, "v1", row.ID)
	mustStore(t, a, indexFile, before+"New arrival\n"+line+after)
	rec := deletionCall(a, "confirm", q)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"indexUpdated":true`) {
		t.Fatal(rec.Body.String())
	}
	for _, path := range []string{name, "html/incoming/My note.html"} {
		if _, err := os.Stat(a.layout().File(path)); !os.IsNotExist(err) {
			t.Fatal(path)
		}
	}
	for path, want := range map[string]string{installed: "keep", indexFile: before + "New arrival\n" + after} {
		b, err := os.ReadFile(a.layout().File(path))
		if err != nil || string(b) != want {
			t.Fatalf("%s changed. %q", path, b)
		}
	}
	mustStore(t, a, name, "v2")
	if deletionCall(a, "confirm", q).Code != 410 {
		t.Fatal("The token worked twice.")
	}
	q = prepareFile(t, a, name, "v2", "")
	if deletionCall(a, "confirm", q).Code != 200 {
		t.Fatal("The second move failed.")
	}
	root, err := os.OpenRoot(a.StorageDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	items, skip, err := storage.TrashList(root)
	if err != nil || skip != 0 || len(items) != 2 || items[0].ID == items[1].ID {
		t.Fatalf("Check Trash. %v %d %v", items, skip, err)
	}
	review := func(i int, action string) string {
		hash, err := items[i].Digest(root)
		if err != nil {
			t.Fatal(err)
		}
		return a.applyReview(fileReview{action: action, choices: []trashChoice{{items[i], name, hash}}})
	}
	if got := review(0, "restore"); !strings.Contains(got, "Restored") {
		t.Fatal(got)
	}
	if got := review(1, "restore"); !strings.Contains(got, "exists") {
		t.Fatal(got)
	}
	if got := review(1, "purge"); !strings.Contains(got, "permanently") {
		t.Fatal(got)
	}
	items, _, err = storage.TrashList(root)
	if err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestDeletionChecks(t *testing.T) {
	const name = "md/incoming/Plan.md"
	a := newTestApp(t)
	mustStore(t, a, name, "abc")
	if deletionCall(a, "prepare", deleteRequest{Name: name}).Code != 403 {
		t.Fatal("Deletion must start disabled.")
	}
	allowIncoming(a)
	if deletionCall(a, "prepare", deleteRequest{Name: name, SHA: strings.Repeat("0", 64)}).Code != 409 {
		t.Fatal("Wrong digest accepted.")
	}
	if deletionCall(a, "read", deleteRequest{Name: "md/incoming/Missing.md", Row: "missing"}).Code != 404 {
		t.Fatal("A missing file must stay absent.")
	}
	if _, err := os.Stat(a.layout().MD("incoming/Missing.md")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, bad := range []string{indexFile, "md/incoming/../Plan.md", "md/incoming/sub/Plan.md", "md/incoming/x.txt", "md/Plan.md", "html/user_json/a.json", "/md/incoming/Plan.md"} {
		if deletionCall(a, "prepare", deleteRequest{Name: bad}).Code == 200 {
			t.Fatal(bad)
		}
	}
	q := prepareFile(t, a, name, "abc", "")
	q.Name = "md/incoming/Other.md"
	if deletionCall(a, "confirm", q).Code != 409 {
		t.Fatal("Wrong name accepted.")
	}
	q = prepareFile(t, a, name, "abc", "")
	mustStore(t, a, name, "xyz")
	if deletionCall(a, "confirm", q).Code != 409 {
		t.Fatal("Changed contents accepted.")
	}
	q = prepareFile(t, a, name, "xyz", "")
	tok := a.deletion.tokens[q.Token]
	tok.start = time.Now().Add(-31 * time.Second)
	a.deletion.tokens[q.Token] = tok
	if deletionCall(a, "confirm", q).Code != 410 {
		t.Fatal("Expired token accepted.")
	}
	q = prepareFile(t, a, name, "xyz", "")
	a.deletion.start = time.Now().Add(-6 * time.Minute)
	if deletionCall(a, "confirm", q).Code != 403 {
		t.Fatal("Expired grant accepted.")
	}
	allowIncoming(a)
	if deletionCall(a, "confirm", q).Code != 410 {
		t.Fatal("The grant revived an old token.")
	}
	q = prepareFile(t, a, name, "xyz", "")
	var group sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		group.Go(func() { codes <- deletionCall(a, "confirm", q).Code })
	}
	group.Wait()
	if x, y := <-codes, <-codes; x+y != 610 {
		t.Fatalf("Concurrent results %d, %d", x, y)
	}
}

func TestDeleteApproval(t *testing.T) {
	a := newTestApp(t)
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}}
	for _, minutes := range []int{5, 10, 15} {
		form := url.Values{"operation": {"allow"}, "group": {"0"}, "minutes": {fmt.Sprint(minutes)}}
		req := httptest.NewRequest("POST", "/api/delete/review", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := routeServe(a, req)
		link := w.Header().Get("Location")
		if w.Code != 303 || !strings.HasPrefix(link, "http://127.0.0.1:") {
			t.Fatal(w.Code)
		}
		res, err := client.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "form-action 'none'") || !strings.Contains(string(body), `src="/review.js"`) {
			t.Fatal("The review must use a background request.")
		}
		m := regexp.MustCompile(`name="secret" value="([^"]+)"`).FindSubmatch(body)
		if len(m) != 2 || len(a.deletion.scopes) != 0 {
			t.Fatal("Review must wait for approval.")
		}
		send := func(origin string) int {
			data := url.Values{"secret": {string(m[1])}, "decision": {"approve"}}
			post, _ := http.NewRequest("POST", link, strings.NewReader(data.Encode()))
			post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			post.Header.Set("Origin", origin)
			out, e := client.Do(post)
			if e != nil {
				t.Fatal(e)
			}
			io.Copy(io.Discard, out.Body)
			out.Body.Close()
			if out.StatusCode == 200 && !strings.HasPrefix(out.Header.Get("Content-Type"), "text/plain") {
				t.Fatal("The review must return plain text.")
			}
			return out.StatusCode
		}
		if send("http://127.0.0.1:8080") != 403 || send("null") != 403 {
			t.Fatal("Foreign approval accepted.")
		}
		u, _ := url.Parse(link)
		if send("http://"+u.Host) != 200 || send("http://"+u.Host) == 200 {
			t.Fatal("Check the approval token.")
		}
		a.deletion.mu.Lock()
		duration := a.deletion.duration
		a.deletion.mu.Unlock()
		if duration != time.Duration(minutes)*time.Minute {
			t.Fatal(duration)
		}
		routeReq(a, "POST", "/api/delete/restrict")
	}
	req := httptest.NewRequest("GET", "/api/delete/status", nil)
	req.RemoteAddr = "192.0.2.3:9080"
	if routeServe(a, req).Code == 200 {
		t.Fatal("The LAN client has access.")
	}
}

func TestDeletionRowAndPermissionChanges(t *testing.T) {
	a := newTestApp(t)
	allowIncoming(a)
	const line = "* <span class=\"omn-incoming-when\">2026-12-31 13:15</span> · [Test](Plan)"
	const name = "md/incoming/Plan.md"
	mustStore(t, a, indexFile, line)
	mustStore(t, a, name, "ok")
	row := exchange.Arrivals(line)[name]
	if row.ID == "" {
		t.Fatal("Missing entry.")
	}
	q := prepareFile(t, a, name, "ok", row.ID)
	mustStore(t, a, indexFile, line+" · [Installed](/Plan.html)")
	if deletionCall(a, "confirm", q).Code != 409 {
		t.Fatal("Accepted a change to the entry.")
	}
	old := fileReview{action: "allow", minutes: 15, revision: a.deletion.revision, scopes: a.deletion.scopes}
	q = prepareFile(t, a, name, "ok", "")
	routeReq(a, "POST", "/api/delete/restrict")
	a.applyReview(old)
	if deletionCall(a, "confirm", q).Code != 403 || len(a.deletion.scopes) != 0 {
		t.Fatal("The old review restored permission.")
	}
	if b, err := os.ReadFile(a.layout().File(name)); err != nil || string(b) != "ok" {
		t.Fatal("The file changed.")
	}
}

func TestDeletionConfigAndDigest(t *testing.T) {
	a := newTestApp(t)
	resp := postForm(t, a.handleConfigPost, "/api/config", url.Values{"delete_minutes": {"15"}})
	if resp.Code != 400 || len(a.deletion.scopes) != 0 {
		t.Fatal("Config accepted a deletion setting.")
	}
	for _, input := range []string{"", "Hello, 世界\r\n", "Hello, 世界\n", "\x00\xff\x01"} {
		req := httptest.NewRequest("POST", "/api/sha256", strings.NewReader(input))
		resp := routeServe(a, req)
		var got deleteRequest
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &got) != nil || got.SHA != fmt.Sprintf("%x", sha256.Sum256([]byte(input))) {
			t.Fatal("Incorrect SHA-256 digest.")
		}
	}
	scopes := deleteGroups()[:2]
	if permits(scopes, "html/user_contacts/x.json") || permits(scopes, "html/user_json/sub/x.json") || !permits(scopes, "html/user_json/x.jsonl") {
		t.Fatal("Incorrect file selection.")
	}
}
