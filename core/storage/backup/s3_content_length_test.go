package backup

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// AWS S3 refuses a PutObject without a Content-Length (MissingContentLength).
// An unseekable body without a known size, which is also what an empty object
// looks like, used to go out chunked.
func TestPutAlwaysSendsAContentLength(t *testing.T) {
	var length int64
	var chunked bool
	var body string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		length, chunked, body = r.ContentLength, len(r.TransferEncoding) > 0, string(b)
	}))
	defer srv.Close()

	raw, _ := json.Marshal(S3Config{Endpoint: srv.URL, Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s", ForcePathStyle: true})
	st, err := NewS3(context.Background(), raw)
	if err != nil {
		t.Fatalf("NewS3: %v", err)
	}
	st.client = s3.New(st.client.Options(), func(o *s3.Options) { o.HTTPClient = srv.Client() })

	for _, tc := range []struct {
		name, body string
		size       int64
		seekable   bool
	}{
		{"empty object", "", 0, false},
		{"unknown size", "hello", 0, false},
		{"known size", "hello", 5, false},
		{"empty seekable object", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r io.Reader = strings.NewReader(tc.body)
			if !tc.seekable {
				r = onlyReader{r}
			}
			if err := st.Put(context.Background(), "k", r, tc.size); err != nil {
				t.Fatalf("Put: %v", err)
			}
			if chunked || length != int64(len(tc.body)) || body != tc.body {
				t.Errorf("sent Content-Length %d, chunked %v, body %q; want length %d, not chunked", length, chunked, body, len(tc.body))
			}
		})
	}
}
