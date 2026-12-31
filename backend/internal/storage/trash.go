package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"net.basov.omngo/backend/frontend"
)

const trashDir = LocalOnlyPrefix + "trash"
const trashTime = "20060102-150405.000"

// Reject aliases before path normalization.
func SafeName(name string) bool {
	if !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:*?[]<>|\"~") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.TrimSpace(part) != part || strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

// TrashTarget excludes derived files and files that OMN-Go can install again.
func TrashTarget(name string) bool {
	if !SafeName(name) {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, "md/incoming/") {
		return strings.HasSuffix(name, ".md") && lower != "md/incoming/incoming.md"
	}
	if !strings.HasPrefix(name, "html/") || path.Dir(name) == "html" || IsSyncedNoteFile(name) || strings.HasSuffix(lower, TempSuffix) {
		return false
	}
	switch path.Ext(lower) {
	case ".html", ".htm", ".md", ".sqlite", ".db", ".sqlite3", "":
		return false
	}
	if strings.HasPrefix(lower, "html/db_backup/") || strings.HasPrefix(lower, "html/js/omn-go/") || strings.HasPrefix(lower, "html/css/omn-go/") {
		return false
	}
	for _, p := range []string{"html/js/omn-go-custom.js", "html/css/omn-go-custom.css", "html/json/bookmarker-tags.json"} {
		if strings.EqualFold(name, p) {
			return false
		}
	}
	for _, p := range VersionDependentAssets {
		if strings.EqualFold(name, p) {
			return false
		}
	}
	_, err := fs.Stat(frontend.Static, name)
	return errors.Is(err, fs.ErrNotExist)
}

// Reject links in each path component.
func CheckPath(root *os.Root, name string, dir bool) (fs.FileInfo, error) {
	if !SafeName(name) {
		return nil, fs.ErrInvalid
	}
	var info fs.FileInfo
	var err error
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' {
			continue
		}
		info, err = root.Lstat(name[:i])
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fs.ErrPermission
		}
		if i < len(name) || dir {
			if !info.IsDir() {
				return nil, fs.ErrInvalid
			}
		} else if !info.Mode().IsRegular() {
			return nil, fs.ErrInvalid
		}
	}
	return info, nil
}

func makeDirs(root *os.Root, dir string) error {
	if !SafeName(dir) {
		return fs.ErrInvalid
	}
	for i := 0; i <= len(dir); i++ {
		if i < len(dir) && dir[i] != '/' {
			continue
		}
		if err := root.Mkdir(dir[:i], 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if _, err := CheckPath(root, dir[:i], true); err != nil {
			return err
		}
	}
	return nil
}

type TrashItem struct {
	ID   string
	Name string
	When string
	Info fs.FileInfo
}

func (item TrashItem) file() string { return trashDir + "/" + item.ID + "/" + item.Name }

// Keep one original relative path per entry. Directory creation reserves its ID.
func MoveToTrash(root *os.Root, name string, expected fs.FileInfo) (string, error) {
	if !TrashTarget(name) {
		return "", fs.ErrPermission
	}
	if err := makeDirs(root, trashDir); err != nil {
		return "", err
	}
	for {
		id := time.Now().UTC().Format(trashTime) + "-" + rand.Text()
		base := trashDir + "/" + id
		if err := root.Mkdir(base, 0700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return "", err
		}
		item := TrashItem{ID: id, Name: name}
		dst := item.file()
		if err := makeDirs(root, path.Dir(dst)); err != nil {
			item.clean(root)
			return "", err
		}
		info, err := CheckPath(root, name, false)
		if err != nil || !os.SameFile(info, expected) || info.Size() != expected.Size() || !info.ModTime().Equal(expected.ModTime()) {
			item.clean(root)
			return "", fs.ErrInvalid
		}
		if _, err := root.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
			return "", fs.ErrExist
		}
		if err := root.Rename(name, dst); err != nil {
			item.clean(root)
			return "", err
		}
		return id, nil
	}
}

func (item TrashItem) clean(root *os.Root) {
	for d := path.Dir(item.file()); d != trashDir && d != "."; d = path.Dir(d) {
		if root.Remove(d) != nil {
			break
		}
	}
}

// Each directory must have one child.
func readItem(root *os.Root, id string) (TrashItem, error) {
	var item TrashItem
	if len(id) < 46 || !SafeName(id) || strings.Contains(id, "/") || id[19] != '-' {
		return item, fs.ErrInvalid
	}
	t, err := time.Parse(trashTime, id[:19])
	if err != nil {
		return item, err
	}
	base := trashDir + "/" + id
	if _, err := CheckPath(root, base, true); err != nil {
		return item, err
	}
	dir := base
	for {
		f, err := root.Open(dir)
		if err != nil {
			return item, err
		}
		list, err := f.ReadDir(2)
		f.Close()
		if err != nil || len(list) != 1 || !SafeName(list[0].Name()) {
			return item, fs.ErrInvalid
		}
		dir += "/" + list[0].Name()
		if list[0].IsDir() {
			if _, err = CheckPath(root, dir, true); err != nil {
				return item, err
			}
			continue
		}
		name := strings.TrimPrefix(dir, base+"/")
		if !TrashTarget(name) {
			return item, fs.ErrPermission
		}
		info, err := CheckPath(root, dir, false)
		return TrashItem{id, name, t.UTC().Format("2006-01-02 15:04:05.000"), info}, err
	}
}

func TrashList(root *os.Root) ([]TrashItem, int, error) {
	if _, err := CheckPath(root, trashDir, true); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	list, err := fs.ReadDir(root.FS(), trashDir)
	if err != nil {
		return nil, 0, err
	}
	var items []TrashItem
	skipped := 0
	for i := len(list) - 1; i >= 0; i-- {
		item, err := readItem(root, list[i].Name())
		if err != nil {
			skipped++
			continue
		}
		items = append(items, item)
	}
	return items, skipped, nil
}

// Keep the copy in Trash until the restored file is complete.
func (item TrashItem) Apply(root *os.Root, purge bool, dest string) error {
	now, err := readItem(root, item.ID)
	if err != nil || now.Name != item.Name || !os.SameFile(now.Info, item.Info) || now.Info.Size() != item.Info.Size() || !now.Info.ModTime().Equal(item.Info.ModTime()) {
		return fs.ErrInvalid
	}
	if !purge {
		if !TrashTarget(dest) || path.Dir(dest) != path.Dir(item.Name) || path.Ext(dest) != path.Ext(item.Name) {
			return fs.ErrPermission
		}
		if err := makeDirs(root, path.Dir(dest)); err != nil {
			return err
		}
		src, err := root.Open(item.file())
		if err != nil {
			return err
		}
		out, err := root.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			src.Close()
			return err
		}
		n, err := io.Copy(out, src)
		src.Close()
		if err == nil {
			err = out.Sync()
		}
		if e := out.Close(); err == nil {
			err = e
		}
		if err != nil || n != item.Info.Size() {
			root.Remove(dest)
			return fmt.Errorf("cannot restore the file")
		}
		root.Chtimes(dest, time.Now(), item.Info.ModTime())
	}
	if err := root.Remove(item.file()); err != nil {
		return err
	}
	item.clean(root)
	return nil
}

func (item TrashItem) Digest(root *os.Root) (string, error) {
	if _, err := CheckPath(root, item.file(), false); err != nil {
		return "", err
	}
	f, err := root.Open(item.file())
	if err != nil {
		return "", err
	}
	defer f.Close()
	return SHA256Hex(f)
}

func SHA256Hex(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
