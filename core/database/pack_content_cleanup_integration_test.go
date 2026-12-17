package database

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
)

// Only build_modversions cascaded with a build, so a deleted build's (or
// pack's) content rows survived and kept their storage objects referenced for
// good. A row another build still holds must stay.
func TestIntegrationPackDeletesDropContentOnlyTheirBuildsHeld(t *testing.T) {
	db := freshSchemaDB(t)
	st := store.NewPostgresStore(db)

	var owner string
	if err := db.QueryRow(`INSERT INTO users (username, password, role) VALUES ('content-owner', 'x', 'user') RETURNING id`).Scan(&owner); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	ins := func(q string, args ...any) (id int) {
		t.Helper()
		if err := db.QueryRow(q, args...).Scan(&id); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
		return id
	}
	p := ins(`INSERT INTO packs (owner_id, internal_name, internal_slug) VALUES ($1, 'P', 'p') RETURNING id`, owner)
	q := ins(`INSERT INTO packs (owner_id, internal_name, internal_slug) VALUES ($1, 'Q', 'q') RETURNING id`, owner)
	b1 := ins(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '1') RETURNING id`, p)
	b2 := ins(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '2') RETURNING id`, p)
	b3 := ins(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '1') RETURNING id`, q)
	mod := ins(`INSERT INTO mods (owner_id, slug) VALUES ($1, 'm') RETURNING id`, owner)
	mv := map[string]int{}
	for key, builds := range map[string][]int{"a": {b1}, "b": {b1, b2}, "c": {b2, b3}, "d": {b3}} {
		mv[key] = ins(`INSERT INTO modversions (mod_id, storage_key) VALUES ($1, $2) RETURNING id`, mod, "packs/"+owner+"/mods/m/"+key+".zip")
		for _, b := range builds {
			if _, err := db.Exec(`INSERT INTO build_modversions (build_id, modversion_id) VALUES ($1, $2)`, b, mv[key]); err != nil {
				t.Fatal(err)
			}
		}
	}
	left := func() string {
		var keys []string
		for k, id := range mv {
			var n int
			db.QueryRow(`SELECT COUNT(*) FROM modversions WHERE id=$1`, id).Scan(&n)
			if n == 1 {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, "")
	}
	base := func(keys []string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, k := range keys {
			out = append(out, strings.TrimSuffix(k[strings.LastIndex(k, "/")+1:], ".zip"))
		}
		sort.Strings(out)
		return strings.Join(out, "")
	}

	if got := base(st.ListBuildContentStorageKeys(b1)); got != "ab" {
		t.Fatalf("build content = %q, want ab", got)
	}
	if err := st.DeletePackBuild(b1, q); err != nil || left() != "abcd" {
		t.Fatalf("a build deleted through the wrong pack removed content: %v, left %s", err, left())
	}
	if err := st.DeletePackBuild(b1, p); err != nil || left() != "bcd" {
		t.Fatalf("after the build delete: %v, left %s, want bcd", err, left())
	}
	if err := st.DeletePack(p, "00000000-0000-4000-8000-000000000000"); err != nil || left() != "bcd" {
		t.Fatalf("another owner's pack delete removed content: %v, left %s", err, left())
	}
	if err := st.DeletePack(p, owner); err != nil || left() != "cd" {
		t.Fatalf("after the pack delete: %v, left %s, want cd", err, left())
	}
	if got := base(st.ListOwnerContentStorageKeys(owner)); got != "cd" {
		t.Fatalf("owner content = %q, want cd", got)
	}
}

// One publish of a build at a time; a published build is never claimed, and a
// claim a dead Core left behind expires.
func TestIntegrationPackBuildPublishClaim(t *testing.T) {
	db := freshSchemaDB(t)
	st := store.NewPostgresStore(db)
	var owner string
	var pack, build int
	if err := db.QueryRow(`INSERT INTO users (username, password, role) VALUES ('publish-owner', 'x', 'user') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO packs (owner_id, internal_name, internal_slug) VALUES ($1, 'P', 'p') RETURNING id`, owner).Scan(&pack); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '1') RETURNING id`, pack).Scan(&build); err != nil {
		t.Fatal(err)
	}
	claim := func(want bool, why string) {
		t.Helper()
		if got, err := st.ClaimPackBuildPublish(build); err != nil || got != want {
			t.Fatalf("%s: claimed=%v err=%v, want %v", why, got, err, want)
		}
	}
	claim(true, "first")
	claim(false, "second while the first runs")
	if err := st.ReleasePackBuildPublish(build); err != nil {
		t.Fatal(err)
	}
	claim(true, "after the release")
	if _, err := db.Exec(`UPDATE pack_builds SET publish_claimed_at = NOW() - interval '1 hour' WHERE id=$1`, build); err != nil {
		t.Fatal(err)
	}
	claim(true, "a stale claim")
	st.ReleasePackBuildPublish(build)
	if _, err := db.Exec(`UPDATE pack_builds SET modrinth_published = TRUE WHERE id=$1`, build); err != nil {
		t.Fatal(err)
	}
	claim(false, "a published build")
}

// Content taken out of a build kept its row, and with it the stored object.
func TestIntegrationDetachDropsContentNoBuildHolds(t *testing.T) {
	db := freshSchemaDB(t)
	st := store.NewPostgresStore(db)
	var owner string
	if err := db.QueryRow(`INSERT INTO users (username, password, role) VALUES ('detach-owner', 'x', 'user') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	ins := func(q string, args ...any) (id int) {
		t.Helper()
		if err := db.QueryRow(q, args...).Scan(&id); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
		return id
	}
	pack := ins(`INSERT INTO packs (owner_id, internal_name, internal_slug) VALUES ($1, 'P', 'p') RETURNING id`, owner)
	b1 := ins(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '1') RETURNING id`, pack)
	b2 := ins(`INSERT INTO pack_builds (pack_id, version_string) VALUES ($1, '2') RETURNING id`, pack)
	mod := ins(`INSERT INTO mods (owner_id, slug) VALUES ($1, 'm') RETURNING id`, owner)
	shared := ins(`INSERT INTO modversions (mod_id, storage_key) VALUES ($1, 'shared') RETURNING id`, mod)
	loose := ins(`INSERT INTO modversions (mod_id) VALUES ($1) RETURNING id`, mod)
	for _, b := range []int{b1, b2} {
		if _, err := st.AttachModversionToBuild(b, shared, "both"); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(id int) (ok bool) {
		t.Helper()
		if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM modversions WHERE id=$1)`, id).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if key, err := st.DetachFromBuild(b1, shared); err != nil || key != "" || !exists(shared) {
		t.Fatalf("while another build holds it: key %q, err %v, row there %v", key, err, exists(shared))
	}
	// Not in that build: somebody else's id must not be deletable through it.
	if key, err := st.DetachFromBuild(b1, loose); err != nil || key != "" || !exists(loose) {
		t.Fatalf("an id from elsewhere: key %q, err %v, row there %v", key, err, exists(loose))
	}
	if err := st.DeleteUnusedModversion(shared); err != nil || !exists(shared) {
		t.Fatalf("a modversion in use was deleted (err %v)", err)
	}
	if key, err := st.DetachFromBuild(b2, shared); err != nil || key != "shared" || exists(shared) {
		t.Fatalf("out of its last build: key %q, err %v, row there %v", key, err, exists(shared))
	}
	if err := st.DeleteUnusedModversion(loose); err != nil || exists(loose) {
		t.Fatalf("an unused modversion stays (err %v)", err)
	}
}

// Two imports of one Modrinth version must not both get a build.
func TestIntegrationOneBuildPerImportedVersion(t *testing.T) {
	db := freshSchemaDB(t)
	st := store.NewPostgresStore(db)
	var owner string
	if err := db.QueryRow(`INSERT INTO users (username, password, role) VALUES ('import-owner', 'x', 'user') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	var packs [2]int
	for i, slug := range []string{"a", "b"} {
		if err := db.QueryRow(`INSERT INTO packs (owner_id, internal_name, internal_slug) VALUES ($1, 'P', $2) RETURNING id`, owner, slug).Scan(&packs[i]); err != nil {
			t.Fatal(err)
		}
	}
	create := func(pack int, name, version string) (int, error) {
		return st.CreatePackBuild(&models.PackBuild{PackID: pack, VersionString: name, ImportVersionID: version})
	}
	id, err := create(packs[0], "1.0", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(packs[0], "1.0 (v1)", "v1"); err == nil {
		t.Error("a second build for the same version was accepted")
	}
	for _, ok := range []struct {
		pack          int
		name, version string
	}{{packs[1], "1.0", "v1"}, {packs[0], "2.0", "v2"}, {packs[0], "own", ""}, {packs[0], "own 2", ""}} {
		if _, err := create(ok.pack, ok.name, ok.version); err != nil {
			t.Errorf("%+v refused: %v", ok, err)
		}
	}
	b, err := st.GetPackBuild(id)
	if err != nil || !b.Importing() || b.Publishing {
		t.Fatalf("new import row = %+v, %v", b, err)
	}
	if _, err := st.ClaimPackBuildPublish(id); err != nil {
		t.Fatal(err)
	}
	b.ModrinthPublished = true
	if err := st.UpdatePackBuild(b); err != nil {
		t.Fatal(err)
	}
	if b, err = st.GetPackBuild(id); err != nil || b.Importing() || !b.Publishing || b.ImportVersionID != "v1" {
		t.Fatalf("finished and claimed = %+v, %v", b, err)
	}
	if _, err := db.Exec(`UPDATE pack_builds SET publish_claimed_at = NOW() - interval '1 hour' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if b, err = st.GetPackBuild(id); err != nil || b.Publishing {
		t.Fatalf("an expired claim still counts: %+v, %v", b, err)
	}
}

// A copied upload shares its stored object with the source row, so the copy
// must see the source row or not happen: a removal that won deletes the object.
func TestIntegrationCopyOfAnUploadNeedsItsSourceRow(t *testing.T) {
	db := freshSchemaDB(t)
	st := store.NewPostgresStore(db)
	var owner string
	if err := db.QueryRow(`INSERT INTO users (username, password, role) VALUES ('copy-owner', 'x', 'user') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	var mod, src int
	if err := db.QueryRow(`INSERT INTO mods (owner_id, slug) VALUES ($1, 'm') RETURNING id`, owner).Scan(&mod); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO modversions (mod_id, version, filesize, storage_key, sha1, source, target_path)
		VALUES ($1, 'u-1', 9, 'k', 'abc', 'upload', 'mods/x.jar') RETURNING id`, mod).Scan(&src); err != nil {
		t.Fatal(err)
	}
	id, err := st.CopyUploadedModversion(src, mod, "k")
	if err != nil || id == src {
		t.Fatalf("copy: id %d, err %v", id, err)
	}
	if mv, err := st.GetModversion(id); err != nil || mv == nil || mv.StorageKey != "k" || mv.Version != "u-1" || mv.Filesize != 9 || mv.SHA1 != "abc" || mv.TargetPath != "mods/x.jar" || mv.Source != "upload" {
		t.Fatalf("copied row %+v, err %v", mv, err)
	}
	if _, err := st.CopyUploadedModversion(src, mod, "other"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a source that points elsewhere now: %v, want no rows", err)
	}

	// A removal in flight: the copy waits for it and then finds nothing.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM modversions WHERE id=$1`, src); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := st.CopyUploadedModversion(src, mod, "k"); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("the copy did not wait for the removal: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("after the removal: %v, want no rows", err)
	}
}
