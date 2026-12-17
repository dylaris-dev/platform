package packs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gorilla/mux"

	"dylaris-core/models"
)

// importRows keeps builds and content the way the database does, so a test can
// see what an import that went wrong leaves behind.
type importRows struct {
	*packCleanupStore
	mu           sync.Mutex
	nextID       int
	keys         map[int]string // modversion id -> storage key
	attached     map[int]int    // modversion id -> build id
	versions     []string
	failCreateMV int // the n-th CreateModversion fails
	failAttach   bool
}

func (s *importRows) id() int { s.nextID++; return 100 + s.nextID }
func (s *importRows) ListPackBuilds(int) ([]models.PackBuild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]models.PackBuild(nil), s.builds...), nil
}
func (s *importRows) CreatePackBuild(b *models.PackBuild) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.builds {
		if o.VersionString == b.VersionString || b.ImportVersionID != "" && o.ImportVersionID == b.ImportVersionID {
			return 0, errors.New("duplicate key value violates unique constraint")
		}
	}
	c := *b
	c.ID, c.CreatedAt = s.id(), time.Now()
	s.builds = append(s.builds, c)
	return c.ID, nil
}
func (s *importRows) UpdatePackBuild(b *models.PackBuild) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.builds {
		if s.builds[i].ID == b.ID {
			s.builds[i] = *b
		}
	}
	return nil
}
func (s *importRows) DeletePackBuild(id, _ int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.builds {
		if s.builds[i].ID == id {
			s.builds = append(s.builds[:i], s.builds[i+1:]...)
			break
		}
	}
	for mv, b := range s.attached {
		if b == id {
			delete(s.attached, mv)
			delete(s.keys, mv)
		}
	}
	return nil
}
func (s *importRows) CreateModversion(v *models.Modversion) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if utf8.RuneCountInString(v.Version) > 64 {
		return 0, errors.New("value too long for type character varying(64)")
	}
	s.versions = append(s.versions, v.Version)
	if len(s.versions) == s.failCreateMV {
		return 0, errors.New("db down")
	}
	id := s.id()
	s.keys[id] = v.StorageKey
	return id, nil
}
func (s *importRows) AttachModversionToBuild(build, mv int, _ string) (int, error) {
	if s.failAttach {
		return 0, errors.New("db down")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached[mv] = build
	return 1, nil
}
func (s *importRows) DeleteUnusedModversion(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attached[id] == 0 {
		delete(s.keys, id)
	}
	return nil
}
func (s *importRows) DetachFromBuild(build, mv int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attached[mv] != build {
		return "", nil
	}
	key := s.keys[mv]
	delete(s.attached, mv)
	delete(s.keys, mv)
	return key, nil
}
func (s *importRows) CountModversionsByStorageKey(k string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, key := range s.keys {
		if key == k {
			n++
		}
	}
	return n, nil
}
func (s *importRows) ListBuildContentStorageKeys(id int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for mv, b := range s.attached {
		if b == id {
			out = append(out, s.keys[mv])
		}
	}
	return out, nil
}
func (s *importRows) AddPackAudit(string, int, string, string, string, map[string]any) error {
	return nil
}
func (s *importRows) ListModrinthBoundPacks() ([]models.Pack, error) {
	return []models.Pack{*s.pack}, nil
}

func storedContent(t *testing.T, root string) []string {
	t.Helper()
	var left []string
	filepath.Walk(filepath.Join(root, "packs"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			left = append(left, p)
		}
		return nil
	})
	return left
}

// newImportRows is a pack bound to "proj" with no builds of its own yet.
func newImportRows(t *testing.T) (*PacksHandler, *importRows, string) {
	t.Helper()
	h, base, root := newPackCleanup(t)
	base.pack.ModrinthProjectID = "proj"
	base.builds = nil
	s := &importRows{packCleanupStore: base, keys: map[int]string{}, attached: map[int]int{}}
	h.d.Store = s
	h.d.CoreStorage.Store = s
	h.SetPATLoader(&publishBindingPAT{})
	return h, s, root
}

// importVersionJSON is one entry of Modrinth's version list, published on the
// given day of October 2026 with the pack as its .mrpack.
func importVersionJSON(id, number string, day, size int, sha1 string) string {
	return fmt.Sprintf(`{"id":%q,"project_id":"proj","version_number":%q,"version_type":"release","date_published":"2026-10-%02dT00:00:00Z","game_versions":["1.20.1"],"loaders":["forge"],
	 "files":[{"filename":"p.mrpack","url":"https://cdn.modrinth.com/data/proj/versions/%s/p.mrpack","primary":true,"size":%d,"hashes":{"sha1":%q}}]}`, id, number, day, id, size, sha1)
}

// fakeModrinth answers the version list, every .mrpack with pack, and leaves
// the rest to other.
func fakeModrinth(t *testing.T, versions string, pack []byte, other func(*http.Request) (*http.Response, error)) {
	t.Helper()
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = modrinthAddTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/v2/project/proj/version":
			return answer(200, "["+versions+"]"), nil
		case strings.HasSuffix(r.URL.Path, "/p.mrpack"):
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			return answer(200, string(pack)), nil
		case r.URL.Path == "/v2/versions":
			return answer(200, "[]"), nil
		case other != nil:
			return other(r)
		}
		return nil, fmt.Errorf("unexpected request %s %s", r.Method, r.URL)
	})
}

func answer(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func importV1(h *PacksHandler, ctx context.Context) *httptest.ResponseRecorder {
	r := packReq(http.MethodPost, nil, "")
	r = mux.SetURLVars(r.WithContext(context.WithValue(ctx, "userID", cleanupOwner)), map[string]string{"id": "1", "versionId": "v1"})
	w := httptest.NewRecorder()
	h.ImportModrinthVersion(w, r)
	return w
}

// The rows that named the objects of a failed import went with its build, so
// nothing could find the objects again, and every retry stored a new set.
func TestAFailedImportLeavesNoObjects(t *testing.T) {
	pack := zipOf(t, map[string]string{
		"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[]}`,
		"overrides/config/a":  "a", "overrides/config/b": "b", "overrides/config/c": "c",
	})
	for name, breakIt := range map[string]func(*importRows){
		"version row": func(s *importRows) { s.failCreateMV = 3 },
		"attach":      func(s *importRows) { s.failAttach = true },
	} {
		t.Run(name, func(t *testing.T) {
			h, s, root := newImportRows(t)
			breakIt(s)
			fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, nil)
			if w := importV1(h, context.Background()); w.Code != http.StatusInternalServerError {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if left := storedContent(t, root); len(left) != 0 || len(s.builds) != 0 || len(s.keys) != 0 {
				t.Errorf("left objects %v, builds %v, rows %v", left, s.builds, s.keys)
			}
		})
	}
}

// Only a file that is gone for good may be missing from an imported build: it
// is frozen and never imported again.
func TestImportGivesUpWhenAFileIsOnlyUnavailableNow(t *testing.T) {
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[
	 {"path":"mods/x.jar","downloads":["https://github.com/a/b/releases/download/1/x.jar"]}]}`})
	for _, tc := range []struct {
		name   string
		file   func(cancel func()) (*http.Response, error)
		status int
		builds int
	}{
		{"gone", func(func()) (*http.Response, error) { return answer(404, ""), nil }, 200, 1},
		{"server error", func(func()) (*http.Response, error) { return answer(503, ""), nil }, 502, 0},
		{"tab closed", func(cancel func()) (*http.Response, error) { cancel(); return nil, context.Canceled }, 502, 0},
		{"tab closed after the last file", func(cancel func()) (*http.Response, error) { cancel(); return answer(404, ""), nil }, 503, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, _ := newImportRows(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, func(*http.Request) (*http.Response, error) { return tc.file(cancel) })
			w := importV1(h, ctx)
			if w.Code != tc.status || len(s.builds) != tc.builds {
				t.Fatalf("status %d (%s) with %d builds, want %d with %d", w.Code, w.Body, len(s.builds), tc.status, tc.builds)
			}
		})
	}
}

// A referenced file's name went into a 64 character column.
func TestImportTakesALongFileName(t *testing.T) {
	name := strings.Repeat("create-enchantment-", 4) + "1.21.1.jar"
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[
	 {"path":"mods/` + name + `","hashes":{"sha1":"aa","sha512":"bb"},"downloads":["https://cdn.modrinth.com/data/pr/versions/ve/` + name + `"]}]}`})
	h, s, _ := newImportRows(t)
	fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, nil)
	if w := importV1(h, context.Background()); w.Code != 200 || len(s.builds) != 1 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// Two teammates (or a teammate and the background sync) importing one version
// at the same moment got a build each, the second renamed "1.0 (v1)".
func TestConcurrentImportsOfOneVersionMakeOneBuild(t *testing.T) {
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[]}`, "overrides/a": "a"})
	h, s, _ := newImportRows(t)
	fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, nil)
	// Both are past their look at the existing builds before either adds one.
	var both sync.WaitGroup
	both.Add(2)
	inner := http.DefaultTransport
	http.DefaultTransport = modrinthAddTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/p.mrpack") {
			both.Done()
			both.Wait()
		}
		return inner.RoundTrip(r)
	})
	codes := make(chan int, 2)
	for range 2 {
		go func() { codes <- importV1(h, context.Background()).Code }()
	}
	a, b := <-codes, <-codes
	if a+b != http.StatusOK+http.StatusConflict {
		t.Errorf("statuses %d and %d, want one 200 and one 409", a, b)
	}
	if len(s.builds) != 1 || s.builds[0].VersionString != "1.0" || !s.builds[0].Frozen {
		t.Fatalf("builds = %+v, want the one import", s.builds)
	}
}

func TestImportLooksAtWhatIsAlreadyThere(t *testing.T) {
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[]}`})
	for _, tc := range []struct {
		name   string
		have   models.PackBuild
		status int
		builds []string
	}{
		{"imported", models.PackBuild{VersionString: "1.0", ModrinthVersionID: "v1", ModrinthPublished: true}, 200, []string{"1.0"}},
		{"an import is running", models.PackBuild{VersionString: "1.0", ImportVersionID: "v1", CreatedAt: time.Now()}, 409, []string{"1.0"}},
		{"a Core died while importing", models.PackBuild{VersionString: "1.0", ImportVersionID: "v1", CreatedAt: time.Now().Add(-2 * time.Hour)}, 200, []string{"1.0"}},
		{"being published from here", models.PackBuild{VersionString: "1.0", Publishing: true}, 409, []string{"1.0"}},
		{"another build has the name", models.PackBuild{VersionString: "1.0"}, 200, []string{"1.0", "1.0 (v1)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, _ := newImportRows(t)
			tc.have.ID, tc.have.PackID = 7, 1
			s.builds = []models.PackBuild{tc.have}
			fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, nil)
			w := importV1(h, context.Background())
			var names []string
			for _, b := range s.builds {
				names = append(names, b.VersionString)
			}
			if w.Code != tc.status || strings.Join(names, ",") != strings.Join(tc.builds, ",") {
				t.Fatalf("status %d (%s), builds %v; want %d and %v", w.Code, w.Body, names, tc.status, tc.builds)
			}
			if tc.status == 200 && s.builds[len(s.builds)-1].Importing() {
				t.Error("the half build survived")
			}
		})
	}
}

// Half an import looks like the real version, so it is not listed.
func TestListBuildsHidesAnUnfinishedImport(t *testing.T) {
	h, s, _ := newImportRows(t)
	s.builds = []models.PackBuild{{ID: 7, PackID: 1, VersionString: "1.0", ImportVersionID: "v1", CreatedAt: time.Now()}, {ID: 8, PackID: 1, VersionString: "0.9", ImportVersionID: "v0", ModrinthPublished: true}}
	w := httptest.NewRecorder()
	h.ListBuilds(w, packReq(http.MethodGet, map[string]string{"id": "1"}, ""))
	var got struct{ Builds []models.PackBuild }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Builds) != 1 || got.Builds[0].ID != 8 {
		t.Fatalf("%v: %s", err, w.Body)
	}
}

// Each import holds the archive and its unpacked files in memory.
func TestImportsAreBounded(t *testing.T) {
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[]}`})
	h, s, _ := newImportRows(t)
	downloads := 0
	fakeModrinth(t, importVersionJSON("v1", "1.0", 1, 0, sha1hex(pack)), pack, nil)
	inner := http.DefaultTransport
	http.DefaultTransport = modrinthAddTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/p.mrpack") {
			downloads++
		}
		return inner.RoundTrip(r)
	})
	for range cap(importSlots) {
		importSlots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	w := importV1(h, ctx)
	for range cap(importSlots) {
		<-importSlots
	}
	if w.Code != http.StatusServiceUnavailable || downloads != 0 || len(s.builds) != 0 {
		t.Fatalf("with every slot taken: status %d, %d downloads, %d builds", w.Code, downloads, len(s.builds))
	}
}

// Three versions that can never import took all slots of every pass, and an
// archive over the cap or with a wrong checksum ended the pass.
func TestSyncGetsPastVersionsThatCanNeverImport(t *testing.T) {
	pack := zipOf(t, map[string]string{"modrinth.index.json": `{"dependencies":{"minecraft":"1.20.1"},"files":[]}`})
	h, s, _ := newImportRows(t)
	first := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	stale := models.PackBuild{ID: 6, PackID: 1, VersionString: "half", ImportVersionID: "v0", CreatedAt: time.Now().Add(-2 * time.Hour)}
	s.builds = []models.PackBuild{{ID: 5, PackID: 1, VersionString: "1", ModrinthVersionID: "v1", ModrinthPublished: true, PublishedAt: &first}, stale}
	good := sha1hex(pack)
	fakeModrinth(t, strings.Join([]string{
		importVersionJSON("v2", "2", 2, 0, "0000"),
		importVersionJSON("v3", "3", 3, maxImportMrpackBytes+1, good),
		importVersionJSON("v4", "4", 4, 0, "0000"),
		importVersionJSON("v5", "5", 5, 0, good), importVersionJSON("v6", "6", 6, 0, good),
		importVersionJSON("v7", "7", 7, 0, good), importVersionJSON("v8", "8", 8, 0, good),
	}, ","), pack, nil)
	h.syncModrinthPacks(context.Background())
	var names []string
	for _, b := range s.builds {
		names = append(names, b.VersionString)
	}
	if got := strings.Join(names, ","); got != "1,5,6,7" {
		t.Fatalf("builds after one pass = %s, want the next three good ones and no stale half", got)
	}
}

// Removed content kept its row, and with it the stored object, until the whole
// account was deleted.
func TestRemovingContentFreesItsObject(t *testing.T) {
	h, s, root := newImportRows(t)
	s.builds = []models.PackBuild{{ID: 10, PackID: 1, VersionString: "1"}}
	s.pack.ModrinthProjectID = ""
	const mine, shared = "packs/o/mods/a/a.zip", "packs/o/mods/s/s.zip"
	s.keys = map[int]string{1: mine, 2: shared, 3: shared}
	s.attached = map[int]int{1: 10, 2: 10, 3: 11}
	for _, k := range []string{mine, shared} {
		full := filepath.Join(root, filepath.FromSlash(k))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte("x"), 0o644)
	}
	for _, id := range []string{"1", "2", "3"} {
		w := httptest.NewRecorder()
		h.RemoveContent(w, packReq(http.MethodDelete, map[string]string{"id": "1", "buildId": "10", "modversionId": id}, ""))
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
	if exists(root, mine) || !exists(root, shared) {
		t.Errorf("own object kept=%v, object another build holds kept=%v", exists(root, mine), exists(root, shared))
	}
}

func TestAFailedAttachRemovesTheUpload(t *testing.T) {
	h, s, root := newImportRows(t)
	s.builds = []models.PackBuild{{ID: 10, PackID: 1, VersionString: "1"}}
	s.pack.ModrinthProjectID = ""
	s.failAttach = true
	h.d.Store = &contentListStore{s, nil}
	h.d.CoreStorage.Store = h.d.Store
	if w := uploadAuthoringConfig(t, h, 1, 10, models.ContentTypeConfig, []byte("x")); w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if left := storedContent(t, root); len(left) != 0 || len(s.keys) != 0 {
		t.Errorf("left %v, rows %v", left, s.keys)
	}
}

type contentListStore struct {
	*importRows
	content []models.BuildContentEntry
}

func (s *contentListStore) ListBuildContent(int) ([]models.BuildContentEntry, error) {
	return s.content, nil
}

// A storage that could not be opened was dropped, and the export answered 200
// with a pack missing every uploaded file.
func TestRenderMrpackFailsWithoutTheStorageItNeeds(t *testing.T) {
	uploaded := models.BuildContentEntry{Side: models.SideBoth}
	uploaded.StorageKey, uploaded.TargetPath = "packs/o/x.zip", "config/x"
	linked := modrinthEntry("mods/a.jar")
	for _, provider := range []string{"nonsense", "none"} {
		h, base, _ := newPackCleanup(t)
		base.settings["modpack_storage_provider"] = provider
		base.settings["modpack_storage_paths"] = ""
		if prov, err := h.d.CoreStorage.BuildModpackProvider(); err == nil && prov != nil {
			t.Fatalf("%s: the test needs an unusable storage", provider)
		}
		if _, err := h.renderMrpack(context.Background(), base.pack, &base.builds[0], []models.BuildContentEntry{linked, uploaded}); err == nil {
			t.Errorf("%s: rendered a pack without its uploaded content", provider)
		}
		// Nothing stored here goes into this one, so it needs no storage.
		if _, err := h.renderMrpack(context.Background(), base.pack, &base.builds[0], []models.BuildContentEntry{linked}); err != nil {
			t.Errorf("%s: a pack of references only: %v", provider, err)
		}
	}
}

// Modrinth can have the version although the publish never heard back. The
// next publish then uploaded it a second time.
func TestPublishFindsAVersionItAlreadyUploaded(t *testing.T) {
	for _, tc := range []struct {
		name     string
		earlier  bool // a previous attempt got through, this one starts over
		lost     bool // Modrinth takes the upload and the answer is lost
		tab      bool // the request is cancelled while uploading
		status   int
		uploads  int
		listFail bool
	}{
		{"the answer is lost", false, true, false, 200, 1, false},
		{"an earlier attempt got through", true, false, false, 200, 0, false},
		{"the tab is closed", false, false, true, 200, 1, false},
		{"nobody can tell", true, false, false, 502, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, root := newImportRows(t)
			b := models.PackBuild{ID: 10, PackID: 1, VersionString: "1", Minecraft: "1.20.1", Loader: "forge", Channel: models.ChannelBeta}
			archive := zipOf(t, map[string]string{"modrinth.index.json": "{}"})
			onModrinth := ""
			if tc.earlier {
				b.Frozen, b.MrpackStorageKey = true, "modpacks/f/pack.mrpack"
				if err := modpackProviderAt(t, root).Put(context.Background(), b.MrpackStorageKey, archive); err != nil {
					t.Fatal(err)
				}
				onModrinth = sha1hex(archive)
			}
			s.builds = []models.PackBuild{b}
			h.d.Store = &contentListStore{s, []models.BuildContentEntry{modrinthEntry("mods/a.jar")}}
			h.d.CoreStorage.Store = h.d.Store
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), "userID", cleanupOwner))
			defer cancel()
			uploads := 0
			old := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = old })
			http.DefaultTransport = modrinthAddTransport(func(r *http.Request) (*http.Response, error) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v2/version":
					uploads++
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						return nil, err
					}
					f, _, err := r.FormFile("primary")
					if err != nil {
						return nil, err
					}
					var got bytes.Buffer
					io.Copy(&got, f)
					onModrinth = sha1hex(got.Bytes())
					if tc.tab {
						cancel()
						if err := r.Context().Err(); err != nil {
							return nil, err
						}
					}
					if tc.lost {
						return nil, errors.New("connection reset")
					}
					return answer(200, `{"id":"up"}`), nil
				case r.URL.Path == "/v2/project/proj/version":
					if tc.listFail {
						return answer(500, ""), nil
					}
					return answer(200, "["+importVersionJSON("up", "1", 1, 0, onModrinth)+","+importVersionJSON("other", "1", 1, 0, "ff")+"]"), nil
				}
				return answer(404, ""), nil
			})
			r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"channel":"beta"}`)).WithContext(ctx)
			r = mux.SetURLVars(r, map[string]string{"id": "1", "buildId": "10"})
			w := httptest.NewRecorder()
			h.PublishModrinth(w, r)
			if w.Code != tc.status || uploads != tc.uploads {
				t.Fatalf("status %d with %d uploads (%s), want %d with %d", w.Code, uploads, w.Body, tc.status, tc.uploads)
			}
			if got := s.builds[0]; tc.status == 200 && (!got.ModrinthPublished || got.ModrinthVersionID != "up") {
				t.Errorf("not recorded: %+v", got)
			}
		})
	}
}
