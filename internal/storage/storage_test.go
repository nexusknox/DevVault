package storage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidKey(t *testing.T) {
	good := []string{"a.png", "org-logos/12-abc.png", "x/y/z_1.txt"}
	bad := []string{"", "/etc/passwd", "../x", "a/../../x", "a//b", "a/./b", ".hidden", "a/.tmp-1",
		`a\b`, "a b", "a/", "C:/x", strings.Repeat("a", 256)}
	for _, k := range good {
		if !ValidKey(k) {
			t.Errorf("ValidKey(%q) = false", k)
		}
	}
	for _, k := range bad {
		if ValidKey(k) {
			t.Errorf("ValidKey(%q) = true", k)
		}
	}
}

func TestLocalPutOpenDelete(t *testing.T) {
	dir := t.TempDir()
	l, err := OpenLocal(filepath.Join(dir, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	n, err := l.Put("org-logos/1-a.png", strings.NewReader("hello"))
	if err != nil || n != 5 {
		t.Fatalf("Put = %d, %v", n, err)
	}
	if _, err := l.Put("org-logos/1-a.png", strings.NewReader("replaced")); err != nil {
		t.Fatal(err)
	}
	f, err := l.Open("org-logos/1-a.png")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "replaced" {
		t.Errorf("content = %q", b)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "storage", "org-logos"))
	if len(entries) != 1 {
		t.Errorf("temporary files left behind: %d entries", len(entries))
	}

	if err := l.Delete("org-logos/1-a.png"); err != nil {
		t.Fatal(err)
	}
	if err := l.Delete("org-logos/1-a.png"); err != nil {
		t.Errorf("deleting a missing file: %v", err)
	}
	if _, err := l.Open("org-logos/1-a.png"); !errors.Is(err, ErrNotFound) {
		t.Errorf("open deleted file: %v", err)
	}
}

func TestLocalRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	os.WriteFile(secret, []byte("top secret"), 0o600)
	l, err := OpenLocal(filepath.Join(dir, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	if _, err := l.Put("../secret.txt", strings.NewReader("pwned")); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Put traversal: %v", err)
	}
	if _, err := l.Open("../secret.txt"); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Open traversal: %v", err)
	}
	if err := l.Delete("../secret.txt"); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("Delete traversal: %v", err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "top secret" {
		t.Error("file outside the root was modified")
	}
}

func TestLocalListAndDeleteObject(t *testing.T) {
	dir := t.TempDir()
	l, err := OpenLocal(filepath.Join(dir, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	if objs, err := l.List("repos"); err != nil || len(objs) != 0 {
		t.Fatalf("missing prefix: %v %v", objs, err)
	}
	l.Put("repos/1/a", strings.NewReader("a"))
	l.Put("repos/2/b", strings.NewReader("b"))
	l.Put("org-logos/x.png", strings.NewReader("x"))
	tmp := filepath.Join(dir, "storage", "repos", "1", ".tmp-0123")
	os.WriteFile(tmp, []byte("partial"), 0o600)

	objs, err := l.List("repos")
	if err != nil || len(objs) != 3 {
		t.Fatalf("List: %+v %v", objs, err)
	}
	var temp Object
	for _, o := range objs {
		if o.ModTime.IsZero() || time.Since(o.ModTime) > time.Hour {
			t.Errorf("mod time of %s: %v", o.Key, o.ModTime)
		}
		if o.Temp {
			temp = o
		}
	}
	if temp.Key != "repos/1/.tmp-0123" {
		t.Fatalf("temporary file not reported: %+v", objs)
	}
	if err := l.DeleteObject(temp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Error("temporary file not deleted")
	}
	if err := l.DeleteObject(Object{Key: "../secret/.tmp-1", Temp: true}); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("DeleteObject traversal: %v", err)
	}
	if err := l.DeleteObject(Object{Key: "repos/1/a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.List("../"); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("List traversal: %v", err)
	}
}
