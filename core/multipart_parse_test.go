package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every multipart body is parsed through httpx.ParseMultipart, which removes
// the temp files. The net/http calls that parse as a side effect (FormValue,
// FormFile) parse an UNCAPPED body for any method, so they are only allowed in
// a file that parsed deliberately first.
func TestMultipartIsParsedInOnePlace(t *testing.T) {
	parse := regexp.MustCompile(`\.ParseMultipartForm\(`)
	implicit := regexp.MustCompile(`\.(FormFile|FormValue|PostFormValue)\(`)
	scanned := 0
	err := filepath.WalkDir("handlers", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		slash := filepath.ToSlash(path)
		if parse.Match(src) && slash != "handlers/httpx/multipart.go" {
			t.Errorf("%s parses a multipart body itself; use httpx.ParseMultipart", slash)
		}
		if implicit.Match(src) && !strings.Contains(string(src), "httpx.ParseMultipart(") {
			t.Errorf("%s reads a form without httpx.ParseMultipart, so the read itself spools the body to disk", slash)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("scanned %d files, the walk is broken", scanned)
	}
}
