package files

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"dylaris-core/handlers/handlertest"
)

// spoolRequest is a multipart request larger than the 32 MiB kept in memory,
// with Core's temp dir pointed at dir.
func spoolRequest(t *testing.T, dir, method, target, part string) *http.Request {
	t.Helper()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, dir)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile(part, "world.zip")
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(make([]byte, 44<<20))
	mw.Close()
	r := httptest.NewRequest(method, target, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	ctx := context.WithValue(r.Context(), "username", "u")
	return r.WithContext(context.WithValue(ctx, "isAdmin", true))
}

// Any signed-in account could spool an unbounded body onto Core's disk by
// leaving server_uuid out of the query: the fallback read it from the form,
// which parses the body, before any access check.
func TestFileRoutesWithoutServerUUIDDoNotReadTheBody(t *testing.T) {
	h := &FileHandler{d: Deps{}}
	for name, call := range map[string]http.HandlerFunc{
		"list":      h.GetFilesHandler,
		"content":   h.GetFileContentHandler,
		"download":  h.DownloadFileHandler,
		"selective": h.SelectiveDownloadHandler,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			r := spoolRequest(t, dir, http.MethodGet, "/api/files", "f")
			rec := httptest.NewRecorder()
			call(rec, r)
			if es, _ := os.ReadDir(dir); len(es) != 0 {
				t.Fatalf("the body was spooled to disk: %d files", len(es))
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
		})
	}
}

// Every upload over 32 MiB left its spool file on Core's disk for good.
func TestUploadRemovesItsSpoolFile(t *testing.T) {
	dir := t.TempDir()
	r := spoolRequest(t, dir, http.MethodPost, "/api/files/upload?server_uuid=s1", "not-files")
	rdb, _ := handlertest.Redis(t)
	rec := httptest.NewRecorder()
	(&FileHandler{d: quotaHTTPState(rdb)}).UploadFileHandler(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("the upload left %d spool files", len(es))
	}
}
