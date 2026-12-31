package storage

import (
	"os"
	"testing"
)

func TestTrashTargets(t *testing.T) {
	for _, name := range []string{"html/db_backup/log/a.jsonl", "html/DB_BACKUP/db/a.jsonl", "html/user_json/../user_json/a.json", "md/incoming/Incoming.md", "md/Home.md", "html/js/omn-go-custom.js", "html/js/OMN-Go/omn-go-core.js", "html/doc/log.txt", "html/doc/cache.html", "html/data/.git/index", "html/data/x.sqlite", "html/doc/*.json", "html/doc/x.omn-tmp", "html/doc//x.json", "html/doc/x.json.", "local-trash/x/file.json"} {
		if TrashTarget(name) {
			t.Errorf("Unexpected access to %q.", name)
		}
	}
	for _, name := range []string{"html/projects/demo/data.json", "md/incoming/Work/Plan.md", "html/user_contacts/A.vcf"} {
		if !TrashTarget(name) {
			t.Errorf("Cannot select %q.", name)
		}
	}
}

func TestTrashLinksAndConflicts(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const dir = "html/user_json"
	const name = dir + "/a.json"
	if err := makeDirs(root, dir); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(name, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := CheckPath(root, name, false)
	if err != nil {
		t.Fatal(err)
	}
	if root.Symlink("user_json", "html/link") == nil {
		if _, err := MoveToTrash(root, "html/link/a.json", info); err == nil {
			t.Fatal("Moved a file through a link.")
		}
	}
	id, err := MoveToTrash(root, name, info)
	if err != nil {
		t.Fatal(err)
	}
	item, err := readItem(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(name, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{name, "html/other/a.json", dir + "/a.js"} {
		if item.Apply(root, false, dest) == nil {
			t.Fatal(dest)
		}
	}
	if b, err := root.ReadFile(name); err != nil || string(b) != "second" {
		t.Fatal("The new file changed.")
	}
	if err := root.WriteFile(trashDir+"/"+id+"/extra", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if list, n, err := TrashList(root); err != nil || len(list) != 0 || n != 1 {
		t.Fatal(list, n, err)
	}
	if item.Apply(root, true, name) == nil {
		t.Fatal("Deleted an unrecognized entry.")
	}
	if b, err := root.ReadFile(item.file()); err != nil || string(b) != "first" {
		t.Fatal("The copy in Trash changed.")
	}
}
