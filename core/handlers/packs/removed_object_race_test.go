package packs

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dylaris-core/models"
)

// racingStore stands for a second request that removes the same file while
// this one runs.
type racingStore struct {
	*authoringCaptureStore
	root string
}

func (s *racingStore) CreateModversion(v *models.Modversion) (int, error) {
	if err := os.Remove(filepath.Join(s.root, filepath.FromSlash(v.StorageKey))); err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	return s.authoringCaptureStore.CreateModversion(v)
}
func (s *racingStore) CreatePackBuild(*models.PackBuild) (int, error) { return 12, nil }
func (s *racingStore) CopyUploadedModversion(int, int, string) (int, error) {
	return 0, sql.ErrNoRows
}

func newRacing(t *testing.T) (*PacksHandler, *racingStore) {
	h, fs, root := newPackCleanup(t)
	st := &racingStore{authoringCaptureStore: &authoringCaptureStore{packCleanupStore: fs}, root: root}
	h.d.Store, h.d.CoreStorage.Store = st, st
	return h, st
}

// The same file in two builds is one object. Removing it from the other build
// between the put and the row deleted the object this row points at.
func TestAnUploadRemovedBeforeItsRowIsStoredAgain(t *testing.T) {
	for _, name := range []string{"settings.toml", "configs.zip"} {
		t.Run(name, func(t *testing.T) {
			h, st := newRacing(t)
			data := []byte("enabled=true")
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			if name == "configs.zip" {
				data = zipBytes(t, map[string]string{"config/a.toml": "enabled=true"})
				_ = mw.WriteField("archive", "true")
			}
			part, _ := mw.CreateFormFile("file", name)
			_, _ = part.Write(data)
			_ = mw.WriteField("contentType", models.ContentTypeConfig)
			_ = mw.Close()
			r := packReq("POST", map[string]string{"id": "1", "buildId": "10"}, body.String())
			r.Header.Set("Content-Type", mw.FormDataContentType())
			w := httptest.NewRecorder()
			h.UploadContent(w, r)
			if w.Code != 200 || st.savedVersion == nil {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if fi, err := os.Stat(filepath.Join(st.root, filepath.FromSlash(st.savedVersion.StorageKey))); err != nil || fi.Size() != st.savedVersion.Filesize {
				t.Errorf("the saved row points at an object that is not there: %v", err)
			}
		})
	}
}

// A migration reads the content, asks Modrinth for a while, then copies the
// uploads. One removed meanwhile has no object left to share.
func TestMigrationReportsAnUploadRemovedMeanwhile(t *testing.T) {
	h, st := newRacing(t)
	st.builds[0].Loader, st.builds[0].Minecraft = "forge", "1.20.1"
	st.existing = []models.BuildContentEntry{{Modversion: models.Modversion{ID: 5, StorageKey: "packs/o/mods/x/x.zip"}, Side: models.SideBoth, ModSlug: "x", PrettyName: "x.jar", ContentType: models.ContentTypeMod}}
	w := httptest.NewRecorder()
	h.MigrateBuild(w, packReq("POST", map[string]string{"id": "1", "buildId": "10"}, `{"versionString":"next","minecraft":"1.20.2","loaderVersion":"48.1.0"}`))
	var out struct{ Uploads, Failed []migratedItem }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Uploads) != 0 || len(out.Failed) != 1 || len(st.sides) != 0 {
		t.Fatalf("uploads %+v, failed %+v, attached %d: want it reported as failed", out.Uploads, out.Failed, len(st.sides))
	}
}
