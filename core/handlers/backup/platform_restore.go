package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"dylaris-core/handlers/httpx"
	"dylaris-core/services"
	"dylaris-core/services/corestorage"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"
)

// Reading a platform bundle back.
//
// The database goes into a NEW database the operator names, never over the one
// Core is running on. Same shape as the in-panel database migration, and for
// the same reason: the live Core keeps working throughout, a failed restore
// costs nothing, and the operator switches over by restarting with the new DB_*
// values once they can see it worked.

// maxBundleMemory is what a multipart upload keeps in RAM before Go spools the
// rest to a temp file. A bundle is measured in gigabytes; this is only the
// threshold, not a limit on the upload.
const maxBundleMemory = 32 << 20

// bundleSourceTimeout bounds opening the operator's target database.
const bundleSourceTimeout = 10 * time.Second

type restoreTargetRequest struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	DBName   string `json:"dbName"`
	SSLMode  string `json:"sslMode"`
}

func (t restoreTargetRequest) params() services.DBConnParams {
	return services.DBConnParams{
		Host:     strings.TrimSpace(t.Host),
		Port:     strings.TrimSpace(t.Port),
		User:     strings.TrimSpace(t.User),
		Password: t.Password,
		DBName:   strings.TrimSpace(t.DBName),
		SSLMode:  strings.TrimSpace(t.SSLMode),
	}
}

type restoreRequest struct {
	Passphrase string                            `json:"passphrase"`
	Components services.PlatformRestoreSelection `json:"components"`
	Target     restoreTargetRequest              `json:"target"`
	// MetricsTarget is a SECOND new database, for the statistics dump. It is a
	// separate deployment at the source, and TimescaleDB restores it only into
	// a superuser connection on a database with the same extension version.
	MetricsTarget restoreTargetRequest `json:"metricsTarget"`
	// Overwrite confirms a target that already holds tables. Refused without
	// it: a restore over an existing schema leaves rows from two installations
	// in one database with nothing afterwards saying which came from where.
	Overwrite bool `json:"overwrite"`
}

// InspectBundle POST /api/platform-backups/inspect
//
// Multipart: `bundle` is the file, `passphrase` is optional. Without it the
// plaintext header comes back and nothing else, which is enough to tell three
// downloaded bundles apart before typing anything.
func (h *PlatformBackupHandler) InspectBundle(w http.ResponseWriter, r *http.Request) {
	done, err := httpx.ParseMultipart(r, maxBundleMemory)
	if err != nil {
		httpx.SendJSONError(w, "Could not read the upload", http.StatusBadRequest)
		return
	}
	defer done()
	file, _, err := r.FormFile("bundle")
	if err != nil {
		httpx.SendJSONError(w, "No bundle was uploaded", http.StatusBadRequest)
		return
	}
	defer file.Close()

	header, manifest, ierr := services.Inspect(file, r.FormValue("passphrase"))
	if header == nil {
		httpx.SendJSONError(w, "This is not a Dylaris backup bundle", http.StatusBadRequest)
		return
	}
	out := map[string]any{
		"success":   true,
		"source":    header.Source,
		"createdAt": header.CreatedAt,
		"schema":    header.Schema,
		// The passphrase is only CONFIRMED when the manifest came back: the
		// verifier in the header is what decides, and it decides before any
		// payload is decrypted.
		"passphraseOk": manifest != nil,
	}
	if manifest != nil {
		out["selection"] = manifest.Selection
		out["components"] = manifest.Components
		out["carriesClusterSecret"] = manifest.ClusterSecret != ""
	} else if ierr != nil && r.FormValue("passphrase") != "" {
		out["message"] = ierr.Error()
	}
	json.NewEncoder(w).Encode(out)
}

// RestoreBundle POST /api/platform-backups/restore
//
// Multipart: `bundle` is the file, `request` is the JSON above.
func (h *PlatformBackupHandler) RestoreBundle(w http.ResponseWriter, r *http.Request) {
	done, err := httpx.ParseMultipart(r, maxBundleMemory)
	if err != nil {
		httpx.SendJSONError(w, "Could not read the upload", http.StatusBadRequest)
		return
	}
	defer done()
	var req restoreRequest
	if err := json.Unmarshal([]byte(r.FormValue("request")), &req); err != nil {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}
	file, _, err := r.FormFile("bundle")
	if err != nil {
		httpx.SendJSONError(w, "No bundle was uploaded", http.StatusBadRequest)
		return
	}
	defer file.Close()

	h.runRestore(w, r, file, req)
}

// RestoreRun POST /api/platform-backups/runs/{id}/restore
//
// The same restore, reading the bundle out of the storage it was written to
// rather than back up through an upload. This is the ordinary case on the
// instance that made it; the upload is for carrying one to a different Dylaris.
func (h *PlatformBackupHandler) RestoreRun(w http.ResponseWriter, r *http.Request) {
	var req restoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid run id", http.StatusBadRequest)
		return
	}
	run, err := h.d.Store.GetPlatformBackupRun(id)
	if err != nil || run == nil {
		httpx.SendJSONError(w, "Run not found", http.StatusNotFound)
		return
	}
	if run.Status != "success" || run.StorageKey == "" {
		httpx.SendJSONError(w, "This run produced no archive", http.StatusConflict)
		return
	}
	bs, err := services.ResolveJobStorage(h.d.Store, run.StorageID, "")
	if err != nil {
		httpx.SendJSONError(w, "The storage this run wrote to is not available", http.StatusConflict)
		return
	}
	// The bundle is read on the restore's detached context too: an S3 body (or a
	// node-local stream) opened on r.Context() is cut off when the tab closes,
	// and pg_restore then rolls back on the truncated input.
	restoreCtx, cancelRestore := context.WithTimeout(context.WithoutCancel(r.Context()), platformRunBudget)
	defer cancelRestore()
	st, err := backupstorage.Open(restoreCtx, bs, NewBackupHandler(h.d).backupDeps())
	if err != nil {
		httpx.SendJSONError(w, "Could not open the storage", 500)
		return
	}
	rc, err := st.Get(restoreCtx, run.StorageKey)
	if err != nil {
		httpx.SendJSONError(w, "The archive could not be read", 500)
		return
	}
	defer rc.Close()

	h.runRestore(w, r, rc, req)
}

func (h *PlatformBackupHandler) runRestore(w http.ResponseWriter, r *http.Request, src io.Reader, req restoreRequest) {
	if req.Passphrase == "" {
		httpx.SendJSONError(w, "The backup passphrase is required", http.StatusBadRequest)
		return
	}
	if !req.Components.Any() {
		httpx.SendJSONError(w, services.ErrNothingSelected.Error(), http.StatusBadRequest)
		return
	}

	restorer, cleanup, err := h.restorer(r.Context(), req)
	if err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if cleanup != nil {
		defer cleanup()
	}

	// Not on the request's context, for the reason RunJob gives: a closed tab
	// stopped pg_restore halfway, which the single transaction rolls back - a
	// lost restore all the same.
	restoreCtx, cancelRestore := context.WithTimeout(context.WithoutCancel(r.Context()), platformRunBudget)
	defer cancelRestore()
	res, rerr := restorer.Restore(restoreCtx, src, req.Passphrase, req.Components, req.Overwrite)
	if rerr != nil {
		status := 500
		switch {
		// A role without the right to recreate the extension is the operator's
		// choice of target, not Core failing, so it is answered like the other two.
		case errors.Is(rerr, services.ErrTargetNotEmpty), errors.Is(rerr, services.ErrNothingSelected),
			errors.Is(rerr, services.ErrTargetNeedsSuperuser), errors.Is(rerr, services.ErrMetricsTargetNotReady):
			status = http.StatusConflict
		case errors.Is(rerr, services.ErrBundleWrongPassphrase):
			status = http.StatusForbidden
		}
		w.WriteHeader(status)
		// The partial result is returned with the failure: an operator needs to
		// know which components landed before it stopped, not only that it did.
		json.NewEncoder(w).Encode(map[string]any{"success": false, "message": rerr.Error(), "result": res})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "result": res})
}

// restorer builds the restorer for one request, and returns the cleanup for the
// connection it may have opened to the operator's target database.
func (h *PlatformBackupHandler) restorer(ctx context.Context, req restoreRequest) (*services.PlatformRestorer, func(), error) {
	rst := &services.PlatformRestorer{
		ClusterSecret: h.d.ClusterSecret,
		WorkDir:       h.d.PlatformBackupWorkDir,
		OpenCoreStorageWriter: func(area string) (services.CoreStorageWriter, error) {
			if area != "modpacks" {
				return nil, fmt.Errorf("unknown Core storage area %q", area)
			}
			prov, err := h.d.CoreStorage.BuildProvider(corestorage.PrefixModpacks)
			if err != nil {
				return nil, err
			}
			return &coreStorageAreaWriter{prov: prov}, nil
		},
	}
	var closers []func()
	cleanup := func() {
		for _, c := range closers {
			c()
		}
	}
	if req.Components.MetricsDB && req.Components.Database &&
		sameDatabase(req.MetricsTarget.params(), req.Target.params()) {
		// Two dumps into one database: the second either fails on the first's
		// tables or, with overwrite, drops them.
		return nil, nil, errors.New("the statistics database and the platform database must be restored into two different databases")
	}
	// Never over the databases this Core runs on. With overwrite the restore
	// is --clean --single-transaction: it replaces the live platform with the
	// snapshot and everything since is gone. The comment promising this held
	// had no check behind it. Compared by host, port and name, so an alias for
	// the same server is not caught; that is the operator's to get right.
	// Each target against BOTH live databases: a statistics restore aimed at
	// the platform database destroys it just as well.
	var liveDBs []services.DBConnParams
	if h.d.PlatformDB.Name != "" {
		liveDBs = append(liveDBs, services.DBConnParams{Host: h.d.PlatformDB.Host, Port: h.d.PlatformDB.Port, DBName: h.d.PlatformDB.Name})
	}
	if h.d.Store != nil {
		if m := services.LoadMetricsDBTarget(h.d.Store); m.Configured() {
			liveDBs = append(liveDBs, services.DBConnParams{Host: m.Host, Port: m.Port, DBName: m.DBName})
		}
	}
	for _, live := range liveDBs {
		if (req.Components.Database && sameDatabase(req.Target.params(), live)) ||
			(req.Components.MetricsDB && sameDatabase(req.MetricsTarget.params(), live)) {
			return nil, nil, errors.New("that is a database this Core is running on; restore into a different one and point Core at it once it is checked")
		}
	}
	if req.Components.MetricsDB {
		mdb, err := h.wireMetricsRestore(ctx, rst, req.MetricsTarget)
		if err != nil {
			return nil, nil, err
		}
		closers = append(closers, func() { mdb.Close() })
	}
	if !req.Components.Database {
		// No target is needed, and asking for one would refuse a perfectly good
		// "restore only the modpacks".
		return rst, cleanup, nil
	}

	params := req.Target.params()
	if params.Host == "" || params.DBName == "" || params.User == "" {
		cleanup()
		return nil, nil, errors.New("restoring the database needs a target database to restore into")
	}
	db, err := params.Open(ctx, bundleSourceTimeout)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	major, err := services.PGServerMajor(db)
	if err != nil {
		db.Close()
		cleanup()
		return nil, nil, err
	}
	pg := params.PG()

	rst.RestoreDatabaseInto = func(ctx context.Context, src io.Reader) error {
		_, rerr := services.RestoreDatabase(ctx, pg, major, src)
		return rerr
	}
	rst.TargetIsEmpty = func(ctx context.Context) (bool, error) { return targetIsEmpty(ctx, db) }
	rst.OpenTarget = func(context.Context) (services.ResealTarget, io.Closer, error) {
		// The SAME connection the emptiness check used, deliberately: opening a
		// second one to a database that was just rewritten is one more way for
		// the reseal to run against something other than what was restored.
		return store.NewPostgresStore(db), nil, nil
	}
	closers = append(closers, func() { db.Close() })
	return rst, cleanup, nil
}

// sameDatabase reports whether two targets name the same database. The port
// defaults like libpq's, so "" and "5432" are one server.
func sameDatabase(a, b services.DBConnParams) bool {
	port := func(p string) string {
		if p == "" {
			return "5432"
		}
		return p
	}
	return strings.EqualFold(a.Host, b.Host) && port(a.Port) == port(b.Port) && a.DBName == b.DBName
}

// wireMetricsRestore opens the statistics target and refuses it before anything
// is written if the documented TimescaleDB procedure cannot run there.
func (h *PlatformBackupHandler) wireMetricsRestore(ctx context.Context, rst *services.PlatformRestorer,
	target restoreTargetRequest) (*sql.DB, error) {

	params := target.params()
	if params.Host == "" || params.DBName == "" || params.User == "" {
		return nil, errors.New("restoring the statistics database needs a second target database to restore into")
	}
	db, err := params.Open(ctx, bundleSourceTimeout)
	if err != nil {
		return nil, err
	}
	major, err := services.PGServerMajor(db)
	if err == nil {
		err = services.CheckMetricsRestoreTarget(ctx, db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	pg := params.PG()
	rst.RestoreMetricsInto = func(ctx context.Context, src io.Reader, sourceVersion string) error {
		return services.RestoreMetricsDB(ctx, db, pg, major, src, sourceVersion)
	}
	return db, nil
}

// targetIsEmpty reports whether the operator's database holds any table of its
// own yet.
func targetIsEmpty(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'`).Scan(&n)
	if err != nil {
		return false, err
	}
	return n == 0, nil
}

// coreStorageAreaWriter writes one object into a scoped Core storage area.
type coreStorageAreaWriter struct {
	prov interface {
		WriteFile(ctx context.Context, path string, content io.Reader) error
	}
}

func (w *coreStorageAreaWriter) Write(ctx context.Context, key string, r io.Reader) error {
	return w.prov.WriteFile(ctx, key, r)
}
