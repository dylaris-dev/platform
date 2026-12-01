package httpx

import "net/http"

// ParseMultipart is r.ParseMultipartForm plus the cleanup net/http does not do
// here: it only removes the temp files of the request it created, and every
// handler holds a WithContext copy of that. Always defer done; on an error it
// is a no-op, the files are already gone.
func ParseMultipart(r *http.Request, maxMemory int64) (done func(), err error) {
	done = func() {
		if r.MultipartForm != nil {
			r.MultipartForm.RemoveAll()
		}
	}
	if err = r.ParseMultipartForm(maxMemory); err != nil {
		// A malformed query is reported only after the body was spooled.
		done()
		return func() {}, err
	}
	return done, nil
}
