package httpx

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// A handler behind AuthMiddleware or mux sees a WithContext COPY of the
// request, so net/http's own cleanup, which looks at the original, never finds
// the parsed form and its temp files stayed on Core's disk.
func TestParseMultipartLeavesNoTempFile(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{"parsed", "", false},
		// ParseMultipartForm reports a bad query only AFTER it spooled the body.
		{"bad query, body already spooled", "x=%zz", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
				t.Setenv(k, dir)
			}
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("file", "world.zip")
			fw.Write(make([]byte, 64<<10))
			mw.Close()

			r := httptest.NewRequest(http.MethodPost, "/", &body)
			r.URL.RawQuery = c.query
			r.Header.Set("Content-Type", mw.FormDataContentType())
			r = r.WithContext(context.Background())

			done, err := ParseMultipart(r, 1)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want an error: %v", err, c.wantErr)
			}
			if err == nil {
				if n := countFiles(t, dir); n != 1 {
					t.Fatalf("%d temp files while the form is in use, want 1", n)
				}
			}
			done()
			if n := countFiles(t, dir); n != 0 {
				t.Fatalf("%d temp files left behind", n)
			}
		})
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}
