package store

import (
	"database/sql"
	"dylaris-core/models"
	"encoding/json"
	"errors"
	"time"

	"github.com/lib/pq"
)

// ───────────── Storages ─────────────

// backupStorageCols is the read shape. owner_id is last so the existing scans
// stay readable; every read goes through scanBackupStorage.
const backupStorageCols = `id, name, provider, config, secret_enc, is_default, created_at, owner_id, upload_cap_mbit`

func (s *PostgresStore) scanBackupStorage(row interface{ Scan(...interface{}) error }) (*models.BackupStorage, string, error) {
	var bs models.BackupStorage
	var cfg []byte
	var secretEnc string
	var owner sql.NullString
	var capMbit sql.NullInt64
	if err := row.Scan(&bs.ID, &bs.Name, &bs.Provider, &cfg, &secretEnc, &bs.IsDefault, &bs.CreatedAt, &owner, &capMbit); err != nil {
		return nil, "", err
	}
	if capMbit.Valid {
		v := capMbit.Int64
		bs.UploadCapMbit = &v
	}
	bs.Config = json.RawMessage(cfg)
	if owner.Valid {
		v := owner.String
		bs.OwnerID = &v
	}
	return &bs, secretEnc, nil
}

// ListBackupStorages returns the PLATFORM's own storages, which is every row
// that existed before tenants could bring their own.
//
// Deliberately not "all rows": this feeds the admin screen and the storage
// dropdown, and a tenant's private bucket must not be offerable as a target for
// somebody else's backups.
func (s *PostgresStore) ListBackupStorages() ([]models.BackupStorage, error) {
	return s.listBackupStorages(`owner_id IS NULL`)
}

// ListBackupStoragesByOwner returns one tenant's own storages, and only theirs.
func (s *PostgresStore) ListBackupStoragesByOwner(ownerID string) ([]models.BackupStorage, error) {
	return s.listBackupStorages(`owner_id = $1`, ownerID)
}

// ListAllBackupStorages returns the platform's and every tenant's storages.
func (s *PostgresStore) ListAllBackupStorages() ([]models.BackupStorage, error) {
	return s.listBackupStorages(`TRUE`)
}

func (s *PostgresStore) listBackupStorages(where string, args ...interface{}) ([]models.BackupStorage, error) {
	rows, err := s.db.Query(`SELECT `+backupStorageCols+` FROM backup_storages WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupStorage
	for rows.Next() {
		bs, secretEnc, err := s.scanBackupStorage(rows)
		if err != nil {
			continue
		}
		// List is an enumeration path: strip the secret from config so it never
		// leaves Core, even for a legacy row still carrying it in plaintext.
		cleaned, had := stripBackupStorageSecret(bs.Provider, bs.Config)
		bs.Config = cleaned
		bs.SecretSet = secretEnc != "" || had
		out = append(out, *bs)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetBackupStorage(id int) (*models.BackupStorage, error) {
	bs, secretEnc, err := s.scanBackupStorage(
		s.db.QueryRow(`SELECT `+backupStorageCols+` FROM backup_storages WHERE id = $1`, id))
	if err != nil {
		return nil, err
	}
	s.hydrateBackupStorageForBuild(bs, secretEnc)
	return bs, nil
}

// GetDefaultBackupStorage is the PLATFORM default: the last step of the chain,
// used for anyone who has not set one of their own.
func (s *PostgresStore) GetDefaultBackupStorage() (*models.BackupStorage, error) {
	bs, secretEnc, err := s.scanBackupStorage(s.db.QueryRow(
		`SELECT ` + backupStorageCols + ` FROM backup_storages WHERE is_default = TRUE AND owner_id IS NULL LIMIT 1`))
	if err == sql.ErrNoRows {
		// Fall back to the first configured PLATFORM storage when no default is
		// set. Scoped, or an install with no platform default would start
		// writing everybody's backups into whichever tenant happened to hold
		// the lowest-id bucket.
		bs, secretEnc, err = s.scanBackupStorage(s.db.QueryRow(
			`SELECT ` + backupStorageCols + ` FROM backup_storages WHERE owner_id IS NULL ORDER BY id LIMIT 1`))
		if err == sql.ErrNoRows {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	s.hydrateBackupStorageForBuild(bs, secretEnc)
	return bs, nil
}

// GetUserDefaultBackupStorage is a tenant's own default, or nil when they have
// not connected one. nil is not an error: it means "ask the next scope".
func (s *PostgresStore) GetUserDefaultBackupStorage(ownerID string) (*models.BackupStorage, error) {
	if ownerID == "" {
		return nil, nil
	}
	bs, secretEnc, err := s.scanBackupStorage(s.db.QueryRow(
		`SELECT `+backupStorageCols+` FROM backup_storages WHERE owner_id = $1 AND is_default = TRUE LIMIT 1`, ownerID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.hydrateBackupStorageForBuild(bs, secretEnc)
	return bs, nil
}

// hydrateBackupStorageForBuild prepares a storage read for a provider build:
// it decrypts secret_enc (falling back to a legacy plaintext secret still in
// config), re-injects the secret into Config where factory.Open and the node
// transport expect it, and sets SecretSet. Called only by the id/default reads,
// never by the list path.
func (s *PostgresStore) hydrateBackupStorageForBuild(bs *models.BackupStorage, secretEnc string) {
	secret := s.decodeBackupStorageSecret(secretEnc)
	if secret == "" {
		// Legacy row: the secret may still sit plaintext inside config.
		_, secret = splitBackupStorageSecret(bs.Provider, bs.Config)
	}
	bs.Config = injectBackupStorageSecret(bs.Provider, bs.Config, secret)
	bs.SecretSet = secret != ""
}

// CreateBackupStorage inserts a storage. When isDefault, it clears the previous
// default in the SAME transaction as the insert: the clear and the row that is
// supposed to replace it have to stand or fall together, or a rejected insert
// (a duplicate name is the reachable one) leaves the platform with no default
// at all - and GetDefaultBackupStorage then silently falls back to the
// lowest-id storage, so scheduled backups start writing somewhere else while
// the request that caused it reported failure. Same shape as CreatePlan.
func (s *PostgresStore) CreateBackupStorage(bs *models.BackupStorage) (int, error) {
	cleanCfg, secret := splitBackupStorageSecret(bs.Provider, bs.Config)
	cfg := []byte(cleanCfg)
	if len(cfg) == 0 {
		cfg = []byte("{}")
	}
	// Encrypt BEFORE any DB write so a fail-closed (no key) leaves no side
	// effect - never clears another default without persisting this row.
	enc, err := s.encodeBackupStorageSecret(secret)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit
	if bs.IsDefault {
		if err = clearOtherDefaults(tx, bs.OwnerID, 0); err != nil {
			return 0, err
		}
	}
	var id int
	err = tx.QueryRow(
		`INSERT INTO backup_storages (name, provider, config, secret_enc, is_default, owner_id, upload_cap_mbit) VALUES ($1, $2, $3::jsonb, $4, $5, $6, $7) RETURNING id`,
		bs.Name, bs.Provider, string(cfg), enc, bs.IsDefault, nullableString(bs.OwnerID), nullableCap(bs.UploadCapMbit),
	).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, ErrNameTaken
		}
		return 0, err
	}
	return id, tx.Commit()
}

// UpdateBackupStorage updates a storage in place, honoring the single-default
// invariant. Transactional for the same reason as CreateBackupStorage: a rename
// onto an existing name must not survive as a cleared default. Returns
// sql.ErrNoRows when the id does not exist, so the handler can answer 404
// instead of reporting a write that never happened.
func (s *PostgresStore) UpdateBackupStorage(bs *models.BackupStorage) error {
	cleanCfg, secret := splitBackupStorageSecret(bs.Provider, bs.Config)
	cfg := []byte(cleanCfg)
	if len(cfg) == 0 {
		cfg = []byte("{}")
	}
	enc, err := s.encodeBackupStorageSecret(secret)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // no-op after a successful Commit
	if bs.IsDefault {
		if err = clearOtherDefaults(tx, bs.OwnerID, bs.ID); err != nil {
			return err
		}
	}
	// owner_id is NOT in the SET list: ownership is decided once, at creation.
	// Moving a storage between scopes would either hand a tenant's credentials
	// to the platform or the platform's to a tenant, and neither is a thing an
	// edit form should be able to do.
	res, err := tx.Exec(
		`UPDATE backup_storages SET name = $1, provider = $2, config = $3::jsonb, secret_enc = $4, is_default = $5, upload_cap_mbit = $6 WHERE id = $7`,
		bs.Name, bs.Provider, string(cfg), enc, bs.IsDefault, nullableCap(bs.UploadCapMbit), bs.ID,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrNameTaken
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// clearOtherDefaults clears the default flag WITHIN one scope: the platform's
// rows when ownerID is nil, one tenant's rows otherwise. excludeID is the row
// about to become the default, and 0 on an insert where there is no row yet.
//
// The scoping is the point. Without it a tenant marking their own bucket as
// their default would clear the PLATFORM default, and every other tenant would
// silently fall through to whichever storage happened to have the lowest id.
func clearOtherDefaults(tx *sql.Tx, ownerID *string, excludeID int) error {
	if ownerID == nil {
		_, err := tx.Exec(
			`UPDATE backup_storages SET is_default = FALSE WHERE is_default = TRUE AND owner_id IS NULL AND id != $1`, excludeID)
		return err
	}
	_, err := tx.Exec(
		`UPDATE backup_storages SET is_default = FALSE WHERE is_default = TRUE AND owner_id = $1 AND id != $2`, *ownerID, excludeID)
	return err
}

// DeleteBackupStorage removes a storage nothing points at, and refuses one that
// a backup or a schedule still names with ErrStorageInUse.
//
// The references are ON DELETE SET NULL, and a NULL storage resolves to the
// PLATFORM default (ResolveRunStorage): a tenant's archives would be billed as
// ours, a restore would stop the server and then fetch a key that bucket never
// held, and a delete would drop the row on S3's "missing key is success" and
// leave the real archive behind.
//
// A failed PLATFORM run does not count: it holds no usable archive, retention
// never prunes it and no route deletes one, so it would pin its storage for good.
//
// FOR UPDATE conflicts with the KEY SHARE lock an inserting run takes on this
// row, so a run being created right now is either committed and counted, or
// waits and then fails its foreign key.

func (s *PostgresStore) DeleteBackupStorage(id int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int
	if err := tx.QueryRow(`SELECT id FROM backup_storages WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var inUse bool
	if err := tx.QueryRow(backupStorageInUseQuery, id).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return ErrStorageInUse
	}
	if _, err := tx.Exec(`DELETE FROM backup_storages WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit()
}

const backupStorageInUseQuery = `SELECT
		EXISTS (SELECT 1 FROM backup_runs WHERE storage_id = $1) OR
		EXISTS (SELECT 1 FROM backup_jobs WHERE storage_id = $1) OR
		EXISTS (SELECT 1 FROM platform_backup_runs WHERE storage_id = $1 AND status <> 'failed') OR
		EXISTS (SELECT 1 FROM platform_backup_jobs WHERE storage_id = $1) OR
		EXISTS (SELECT 1 FROM user_storage_prefs WHERE backups_storage_id = $1 OR templates_storage_id = $1) OR
		EXISTS (SELECT 1 FROM templates WHERE backup_storage_id = $1) OR
		-- A default storage also holds what names no storage at all: jobs and
		-- runs from before the column resolve to it.
		(EXISTS (SELECT 1 FROM backup_storages WHERE id = $1 AND is_default) AND (
			EXISTS (SELECT 1 FROM backup_runs WHERE storage_id IS NULL) OR
			EXISTS (SELECT 1 FROM backup_jobs WHERE storage_id IS NULL)))`

// BackupStorageInUse reports whether runs, jobs, storage preferences or
// templates still name the storage, the same question a delete asks.
func (s *PostgresStore) BackupStorageInUse(id int) (bool, error) {
	var inUse bool
	err := s.db.QueryRow(backupStorageInUseQuery, id).Scan(&inUse)
	return inUse, err
}

// BackupStorageUsage counts what names the storage, per kind.
func (s *PostgresStore) BackupStorageUsage(id int) (models.BackupStorageUsage, error) {
	var u models.BackupStorageUsage
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM backup_jobs WHERE storage_id = $1),
		(SELECT COUNT(*) FROM backup_runs WHERE storage_id = $1),
		(SELECT COUNT(*) FROM templates WHERE backup_storage_id = $1),
		(SELECT COUNT(*) FROM user_storage_prefs WHERE backups_storage_id = $1 OR templates_storage_id = $1)`, id).
		Scan(&u.Jobs, &u.Runs, &u.Templates, &u.Prefs)
	return u, err
}

// ───────────── Jobs ─────────────

func (s *PostgresStore) scanJob(row interface{ Scan(...interface{}) error }) (*models.BackupJob, error) {
	var j models.BackupJob
	var subServer sql.NullString
	var storageID sql.NullInt64
	var lastRun, nextRun, lastSkip sql.NullTime
	var includes, excludes pq.StringArray
	err := row.Scan(
		&j.ID, &j.ServerID, &subServer, &j.Name, &j.Schedule,
		&includes, &excludes, &j.RetentionCount,
		&storageID, &j.Enabled, &lastRun, &nextRun, &j.CreatedAt,
		&lastSkip, &j.LastSkipReason, &j.Timezone,
	)
	if err != nil {
		return nil, err
	}
	if subServer.Valid {
		s := subServer.String
		j.SubServer = &s
	}
	if storageID.Valid {
		id := int(storageID.Int64)
		j.StorageID = &id
	}
	if lastRun.Valid {
		t := lastRun.Time
		j.LastRunAt = &t
	}
	if nextRun.Valid {
		t := nextRun.Time
		j.NextRunAt = &t
	}
	if lastSkip.Valid {
		t := lastSkip.Time
		j.LastSkipAt = &t
	}
	j.IncludePatterns = []string(includes)
	j.ExcludePatterns = []string(excludes)
	return &j, nil
}

const backupJobCols = `id, server_id, sub_server, name, schedule, include_patterns, exclude_patterns, retention_count, storage_id, enabled, last_run_at, next_run_at, created_at, last_skip_at, last_skip_reason, timezone`

func (s *PostgresStore) ListBackupJobs(serverID int) ([]models.BackupJob, error) {
	rows, err := s.db.Query(`SELECT `+backupJobCols+` FROM backup_jobs WHERE server_id = $1 ORDER BY id`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupJob
	for rows.Next() {
		j, err := s.scanJob(rows)
		if err != nil {
			continue
		}
		out = append(out, *j)
	}
	return out, nil
}

func (s *PostgresStore) GetBackupJob(id int) (*models.BackupJob, error) {
	row := s.db.QueryRow(`SELECT `+backupJobCols+` FROM backup_jobs WHERE id = $1`, id)
	return s.scanJob(row)
}

func (s *PostgresStore) CreateBackupJob(j *models.BackupJob) (int, error) {
	var id int
	err := s.db.QueryRow(
		`INSERT INTO backup_jobs (server_id, sub_server, name, schedule, include_patterns, exclude_patterns, retention_count, storage_id, enabled, next_run_at, timezone)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		j.ServerID, nullableString(j.SubServer), j.Name, j.Schedule,
		textArray(j.IncludePatterns), textArray(j.ExcludePatterns),
		j.RetentionCount, nullableInt(j.StorageID), j.Enabled, nullableTime(j.NextRunAt), backupJobZone(j.Timezone),
	).Scan(&id)
	return id, err
}

func (s *PostgresStore) UpdateBackupJob(j *models.BackupJob) error {
	_, err := s.db.Exec(
		`UPDATE backup_jobs SET sub_server = $1, name = $2, schedule = $3, include_patterns = $4,
		 exclude_patterns = $5, retention_count = $6, storage_id = $7, enabled = $8, next_run_at = $9, timezone = $10 WHERE id = $11`,
		nullableString(j.SubServer), j.Name, j.Schedule,
		textArray(j.IncludePatterns), textArray(j.ExcludePatterns),
		j.RetentionCount, nullableInt(j.StorageID), j.Enabled, nullableTime(j.NextRunAt), backupJobZone(j.Timezone), j.ID,
	)
	return err
}

func (s *PostgresStore) DeleteBackupJob(id int) error {
	_, err := s.db.Exec(`DELETE FROM backup_jobs WHERE id = $1`, id)
	return err
}

func (s *PostgresStore) ListDueBackupJobs(now time.Time) ([]models.BackupJob, error) {
	rows, err := s.db.Query(
		`SELECT `+backupJobCols+` FROM backup_jobs WHERE enabled = TRUE AND next_run_at IS NOT NULL AND next_run_at <= $1`,
		now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupJob
	for rows.Next() {
		j, err := s.scanJob(rows)
		if err != nil {
			continue
		}
		out = append(out, *j)
	}
	// The scheduler runs exactly the jobs in this list and says nothing about
	// the ones it never saw, so a short read means backups that quietly do not
	// happen while the schedule still looks healthy in the panel.
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// SetBackupJobScheduled, like SetBackupJobSkipped, stores the new slot only while
// the row still holds the schedule, zone and planned slot it was computed from.
// Written regardless, the slot of the old schedule undid an edit made while the
// tick was working through its list.
func (s *PostgresStore) SetBackupJobScheduled(listed *models.BackupJob, lastRun time.Time, next *time.Time) error {
	_, err := s.db.Exec(`UPDATE backup_jobs SET next_run_at =
		CASE WHEN schedule = $2 AND timezone = $3 AND next_run_at IS NOT DISTINCT FROM $4::timestamptz
			THEN $1::timestamptz ELSE next_run_at END, last_run_at = $5 WHERE id = $6`,
		nullableTime(next), listed.Schedule, backupJobZone(listed.Timezone), nullableTime(listed.NextRunAt), lastRun, listed.ID)
	return err
}

func (s *PostgresStore) QueueBackupJob(jobID int, at time.Time) error {
	// LEAST ignores a NULL, so a manual job is armed for this one run.
	_, err := s.db.Exec(`UPDATE backup_jobs SET next_run_at = LEAST(next_run_at, $1::timestamptz) WHERE id = $2`, at, jobID)
	return err
}

func (s *PostgresStore) SetBackupJobRanByHand(jobID int, lastRun time.Time, next *time.Time) error {
	var v any
	if next != nil {
		v = *next
	}
	_, err := s.db.Exec(`UPDATE backup_jobs SET last_run_at = $1, next_run_at = COALESCE(next_run_at, $2) WHERE id = $3`,
		lastRun, v, jobID)
	return err
}

// BackupJobKept is what a job currently keeps: its successful runs, the ones
// retention counts.
type BackupJobKept struct {
	Runs  int   `json:"keptRuns"`
	Bytes int64 `json:"keptBytes"`
}

// BackupKeptByJob returns, per job of the server, the kept runs and their size.
// A job with no successful run is absent.
func (s *PostgresStore) BackupKeptByJob(serverID int) (map[int]BackupJobKept, error) {
	rows, err := s.db.Query(
		`SELECT br.job_id, COUNT(*), COALESCE(SUM(br.size_bytes), 0)
		 FROM backup_runs br JOIN backup_jobs bj ON bj.id = br.job_id
		 WHERE bj.server_id = $1 AND br.status = 'success'
		 GROUP BY br.job_id`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]BackupJobKept{}
	for rows.Next() {
		var id int
		var k BackupJobKept
		if err := rows.Scan(&id, &k.Runs, &k.Bytes); err != nil {
			return nil, err
		}
		out[id] = k
	}
	return out, rows.Err()
}

func (s *PostgresStore) SetBackupJobSkipped(listed *models.BackupJob, at time.Time, reason string, next *time.Time) error {
	_, err := s.db.Exec(`UPDATE backup_jobs SET next_run_at =
		CASE WHEN schedule = $2 AND timezone = $3 AND next_run_at IS NOT DISTINCT FROM $4::timestamptz
			THEN $1::timestamptz ELSE next_run_at END, last_skip_at = $5, last_skip_reason = $6 WHERE id = $7`,
		nullableTime(next), listed.Schedule, backupJobZone(listed.Timezone), nullableTime(listed.NextRunAt), at, reason, listed.ID)
	return err
}

// ───────────── Runs ─────────────

func (s *PostgresStore) scanRun(row interface{ Scan(...interface{}) error }) (*models.BackupRun, error) {
	var r models.BackupRun
	var completed sql.NullTime
	var storageID sql.NullInt64
	var uploadID sql.NullString
	var partSize, uploaded sql.NullInt64
	err := row.Scan(&r.ID, &r.JobID, &r.StartedAt, &completed, &r.Status, &r.SizeBytes, &r.StorageKey, &r.ErrorMessage, &r.InstallSnapshot, &r.Manifest, &storageID, &uploadID, &partSize, &uploaded)
	if err != nil {
		return nil, err
	}
	r.UploadID = uploadID.String
	r.PartSize = partSize.Int64
	if uploaded.Valid {
		v := uploaded.Int64
		r.UploadedBytes = &v
	}
	if completed.Valid {
		t := completed.Time
		r.CompletedAt = &t
	}
	if storageID.Valid {
		id := int(storageID.Int64)
		r.StorageID = &id
	}
	return &r, nil
}

const backupRunCols = `id, job_id, started_at, completed_at, status, size_bytes, storage_key, error_message, install_snapshot, manifest, storage_id, upload_id, part_size, uploaded_bytes`

func (s *PostgresStore) ListBackupRuns(jobID, limit int) ([]models.BackupRun, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+backupRunCols+` FROM backup_runs WHERE job_id = $1 ORDER BY started_at DESC LIMIT $2`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupRun
	for rows.Next() {
		r, err := s.scanRun(rows)
		if err != nil {
			continue
		}
		out = append(out, *r)
	}
	return out, nil
}

func (s *PostgresStore) GetBackupRun(id int) (*models.BackupRun, error) {
	row := s.db.QueryRow(`SELECT `+backupRunCols+` FROM backup_runs WHERE id = $1`, id)
	return s.scanRun(row)
}

func (s *PostgresStore) CreateBackupRun(r *models.BackupRun) (int, error) {
	var id int
	err := s.db.QueryRow(
		`INSERT INTO backup_runs (job_id, status, storage_key, storage_id) VALUES ($1, $2, $3, $4) RETURNING id`,
		r.JobID, r.Status, r.StorageKey, nullableInt(r.StorageID),
	).Scan(&id)
	return id, err
}

// StartBackupRunIfIdle creates a running run for a job only while no job of
// the same SERVER has a run in progress, and reports whether it did. Per job,
// a "full" and a "world" job due together ran side by side, and the first to
// finish switched world saving back on under the other's archive. Checked and
// inserted under a per-server advisory lock, so a check made beforehand cannot
// be overtaken.
func (s *PostgresStore) StartBackupRunIfIdle(r *models.BackupRun) (int, bool, error) {
	// The check-and-insert alone is not atomic under READ COMMITTED: two starts
	// at once (a double click on two replicas, a manual run beside the
	// scheduler) both saw no running row and both inserted. A lock per server
	// for the length of this transaction serialises them.
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(7312, (SELECT server_id FROM backup_jobs WHERE id = $1))`, r.JobID); err != nil {
		return 0, false, err
	}
	var id int
	err = tx.QueryRow(
		`INSERT INTO backup_runs (job_id, status, storage_key, storage_id)
		 SELECT $1, $2, $3, $4
		 WHERE NOT EXISTS (
		   SELECT 1 FROM backup_runs r JOIN backup_jobs j ON j.id = r.job_id
		   WHERE r.status = 'running'
		     AND j.server_id = (SELECT server_id FROM backup_jobs WHERE id = $1))
		 RETURNING id`,
		r.JobID, r.Status, r.StorageKey, nullableInt(r.StorageID),
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (s *PostgresStore) UpdateBackupRunStatus(id int, status, errorMsg string, sizeBytes int64, storageKey string, completed time.Time) error {
	var completedArg interface{} = completed
	if completed.IsZero() {
		completedArg = nil
	}
	// Progress ("running") is written after a read of the row, and the reaper
	// or a server move may close the run in between: it must not reopen one.
	_, err := s.db.Exec(
		`UPDATE backup_runs SET status = $1, error_message = $2, size_bytes = $3, storage_key = $4, completed_at = $5 WHERE id = $6 AND ($7 OR status = 'running')`,
		status, errorMsg, sizeBytes, storageKey, completedArg, id, status != "running",
	)
	return err
}

// SetBackupRunUpload records the multipart upload Core started for a run, but
// only while the run is still running and has no upload yet. It reports whether
// this call's upload is the one stored.
//
// Conditional because the node retries a part-URL request on another Core
// replica, so two replicas can each create an upload for the same run at the
// same moment. Exactly one write lands; the other caller aborts the upload it
// created and uses the stored one. The status condition keeps an upload from
// being attached to a run the reaper or a delete has already closed.
func (s *PostgresStore) SetBackupRunUpload(runID int, uploadID string, partSize int64) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE backup_runs SET upload_id = $1, part_size = $2 WHERE id = $3 AND upload_id IS NULL AND status = 'running'`,
		uploadID, partSize, runID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ReplaceBackupRunUpload swaps the run's upload for a fresh one, only while the
// run is running, its upload is still oldUploadID and was not completed. The
// same race as SetBackupRunUpload: of two replicas replacing one upload, one
// write lands and the other aborts its own.
func (s *PostgresStore) ReplaceBackupRunUpload(runID int, oldUploadID, uploadID string, partSize int64) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE backup_runs SET upload_id = $1, part_size = $2 WHERE id = $3 AND upload_id = $4 AND uploaded_bytes IS NULL AND status = 'running'`,
		uploadID, partSize, runID, oldUploadID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SetBackupRunUploaded records the size of the archive Core just completed for
// a run, and reports whether the run was still running to take it. A run that
// was closed while the completion was under way reports false, and the caller
// deletes the object: whoever closed the run has already discarded its upload,
// and an archive completed after that would be left with nothing pointing at it.
func (s *PostgresStore) SetBackupRunUploaded(runID int, size int64) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE backup_runs SET uploaded_bytes = $1, transfer_activity_at = NOW() WHERE id = $2 AND status = 'running'`,
		size, runID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// TouchBackupRunTransfer records that the node is still moving a run's archive.
func (s *PostgresStore) TouchBackupRunTransfer(runID int) error {
	_, err := s.db.Exec(`UPDATE backup_runs SET transfer_activity_at = NOW() WHERE id = $1 AND status = 'running'`, runID)
	return err
}

// ListAbandonedBackupRuns returns runs still marked "running" whose last sign of
// life - the start, or the node's latest part-URL request or completion - is
// before the cutoff, oldest first. GREATEST ignores a NULL, so a run that never
// reached its upload is measured from its start as before.
//
// A run is created and committed as "running" BEFORE the work is dispatched to
// a node, and the only thing that ever moves it off "running" is a result
// message the node publishes over Redis Pub/Sub. Pub/Sub is fire-and-forget:
// if no Core is subscribed at that moment - every Core restarting, a rolling
// deploy - the result is gone and the row stays "running" for good. A node that
// dies mid-backup has the same effect.
//
// Nothing cleaned these up. PruneOldBackupRuns only ever deletes rows with
// status "success", so an abandoned row is never retried, never pruned and
// never counted, it simply accumulates.
//
// The limit bounds one sweep. Reaping opens a storage connection per run to
// find out whether an archive exists, and the first sweep after this ships may
// find a long backlog; a cap keeps that off a single tick.
func (s *PostgresStore) ListAbandonedBackupRuns(quietSince time.Time, limit int) ([]models.BackupRun, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(
		// Runs on a node that is offline come last: the reaper leaves them to
		// wait, and listed first they filled every batch and held back the rest.
		`SELECT `+backupRunCols+` FROM backup_runs
		 WHERE status = 'running' AND GREATEST(started_at, transfer_activity_at) < $1
		 ORDER BY EXISTS (
		   SELECT 1 FROM backup_jobs j JOIN servers sv ON sv.id = j.server_id JOIN nodes n ON n.id = sv.node_id
		   WHERE j.id = backup_runs.job_id AND n.status <> 'online'), started_at ASC
		 LIMIT $2`,
		quietSince, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupRun
	for rows.Next() {
		r, err := s.scanRun(rows)
		if err != nil {
			continue
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteBackupRun(id int) error {
	_, err := s.db.Exec(`DELETE FROM backup_runs WHERE id = $1`, id)
	return err
}

// backupRunRestoring is true for a run a restore is still waiting on. Retention
// and a manual delete removed such an archive under the restore, which by then
// had usually stopped the server: the download failed and the server stayed
// down. Six hours, like the run reaper, so a restore whose result never
// arrived does not pin the archive forever.
const backupRunRestoring = `EXISTS (SELECT 1 FROM backup_restores br
			WHERE br.run_id = backup_runs.id AND br.status IN ('queued', 'running')
			AND br.requested_at > NOW() - INTERVAL '6 hours')`

// BackupRunRestoring reports whether a restore is waiting on this run.
func (s *PostgresStore) BackupRunRestoring(runID int) (bool, error) {
	var busy bool
	err := s.db.QueryRow(`SELECT `+backupRunRestoring+` FROM backup_runs WHERE id = $1`, runID).Scan(&busy)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return busy, err
}

// BackupJobRestoring reports whether a restore is waiting on any run of the job.
func (s *PostgresStore) BackupJobRestoring(jobID int) (bool, error) {
	var busy bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM backup_runs WHERE job_id = $1 AND `+backupRunRestoring+`)`, jobID).Scan(&busy)
	return busy, err
}

func (s *PostgresStore) PruneOldBackupRuns(jobID, keep int) ([]models.BackupRun, error) {
	if keep < 0 {
		keep = 0
	}
	// One statement that selects, re-checks the guard on the row it deletes and
	// returns only what it removed. The caller deletes the archive behind every
	// returned run, so a row whose DELETE failed, or that a restore claimed after
	// the selection, must not be in the answer.
	rows, err := s.db.Query(
		`DELETE FROM backup_runs WHERE id IN (
		   SELECT id FROM backup_runs
		   WHERE job_id = $1 AND status = 'success'
		     AND NOT `+backupRunRestoring+`
		   ORDER BY started_at DESC
		   OFFSET $2)
		 AND status = 'success' AND NOT `+backupRunRestoring+`
		 RETURNING `+backupRunCols,
		jobID, keep,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pruned []models.BackupRun
	for rows.Next() {
		r, err := s.scanRun(rows)
		if err != nil {
			return nil, err
		}
		pruned = append(pruned, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pruned, nil
}

// ───────────── Restores ─────────────

func (s *PostgresStore) scanRestore(row interface{ Scan(...interface{}) error }) (*models.BackupRestore, error) {
	var r models.BackupRestore
	var requestedBy sql.NullString
	var completed sql.NullTime
	var overlay sql.NullBool
	err := row.Scan(&r.ID, &r.RunID, &r.ServerID, &requestedBy, &r.RequestedAt, &completed, &r.Status, &r.ErrorMessage, &overlay)
	if err != nil {
		return nil, err
	}
	if requestedBy.Valid {
		v := requestedBy.String
		r.RequestedBy = &v
	}
	if completed.Valid {
		t := completed.Time
		r.CompletedAt = &t
	}
	if overlay.Valid {
		v := overlay.Bool
		r.Overlay = &v
	}
	return &r, nil
}

const backupRestoreCols = `id, run_id, server_id, requested_by, requested_at, completed_at, status, error_message, overlay`

func (s *PostgresStore) CreateBackupRestore(r *models.BackupRestore) (int, error) {
	var id int
	var requestedBy interface{} = nil
	if r.RequestedBy != nil {
		requestedBy = *r.RequestedBy
	}
	err := s.db.QueryRow(
		`INSERT INTO backup_restores (run_id, server_id, requested_by, status, overlay) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		r.RunID, r.ServerID, requestedBy, r.Status, r.Overlay,
	).Scan(&id)
	return id, err
}

func (s *PostgresStore) GetBackupRestore(id int) (*models.BackupRestore, error) {
	row := s.db.QueryRow(`SELECT `+backupRestoreCols+` FROM backup_restores WHERE id = $1`, id)
	return s.scanRestore(row)
}

func (s *PostgresStore) ListBackupRestores(serverID, limit int) ([]models.BackupRestore, error) {
	if limit <= 0 {
		limit = 25
	}
	rows, err := s.db.Query(
		`SELECT `+backupRestoreCols+` FROM backup_restores WHERE server_id = $1 ORDER BY requested_at DESC LIMIT $2`,
		serverID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.BackupRestore
	for rows.Next() {
		r, err := s.scanRestore(rows)
		if err != nil {
			continue
		}
		out = append(out, *r)
	}
	return out, nil
}

func (s *PostgresStore) UpdateBackupRestoreStatus(id int, status, errorMsg string, completed time.Time) (bool, error) {
	var completedArg interface{} = completed
	if completed.IsZero() {
		completedArg = nil
	}
	// A success is final: a restore the node ran again after its success
	// report (redelivered before the ACK) reports failed, and that must not
	// turn a restore that worked into a failure in the panel. A failed row
	// still takes a later success, the restore having replaced the world.
	// Anything else already final is left as it is, so of two callers holding
	// the same result only one changes the row.
	res, err := s.db.Exec(
		`UPDATE backup_restores SET status = $1, error_message = $2, completed_at = $3
		 WHERE id = $4 AND (status IN ('queued', 'running') OR (status = 'failed' AND $5))`,
		status, errorMsg, completedArg, id, status == "success",
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *PostgresStore) ListOpenBackupRestores() ([]models.AbandonedBackupRestore, error) {
	rows, err := s.db.Query(
		`SELECT br.id, sv.uuid FROM backup_restores br
		 JOIN servers sv ON sv.id = br.server_id
		 WHERE br.status IN ('queued', 'running')`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.AbandonedBackupRestore
	for rows.Next() {
		var r models.AbandonedBackupRestore
		if err := rows.Scan(&r.ID, &r.ServerUUID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListAbandonedBackupRestores(requestedBefore time.Time, limit int) ([]models.AbandonedBackupRestore, error) {
	rows, err := s.db.Query(
		`SELECT br.id, sv.uuid, sv.node_id, COALESCE(n.status, ''), COALESCE(n.token, ''), br.requested_at FROM backup_restores br
		 JOIN servers sv ON sv.id = br.server_id
		 LEFT JOIN nodes n ON n.id = sv.node_id
		 WHERE br.status IN ('queued', 'running') AND br.requested_at < $1
		 ORDER BY (n.status = 'online') IS NOT TRUE, br.requested_at ASC
		 LIMIT $2`,
		requestedBefore, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.AbandonedBackupRestore
	for rows.Next() {
		var r models.AbandonedBackupRestore
		if err := rows.Scan(&r.ID, &r.ServerUUID, &r.NodeID, &r.NodeStatus, &r.NodeToken, &r.RequestedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CloseAbandonedBackupRestore(id int, message string, completed time.Time) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE backup_restores SET status = 'failed', error_message = $1, completed_at = $2
		 WHERE id = $3 AND status IN ('queued', 'running')`,
		message, completed, id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ───────────── helpers ─────────────

func nullableString(s *string) interface{} {
	if s == nil {
		return nil
	}
	return *s
}
func nullableInt(i *int) interface{} {
	if i == nil {
		return nil
	}
	return *i
}
func nullableTime(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return *t
}

// textArray is pq.Array for a NOT NULL text[] column. A nil slice goes to the
// driver as NULL, and naming the column in the INSERT means its DEFAULT '{}'
// never applies - so the row is rejected with a not-null violation (23502).
//
// includePatterns and excludePatterns are optional in the API and nil whenever
// a request omits them, which made `POST /api/servers/{id}/backup-jobs`
// without a pattern list answer a bare 500.
func textArray(v []string) interface{} {
	if v == nil {
		return pq.Array([]string{})
	}
	return pq.Array(v)
}

// SetBackupRunInstallSnapshot records how the archived sub-servers were
// installed, so a restore can put the records back.
//
// Its own narrow writer rather than a field on UpdateBackupRunStatus: that one
// is called on the failure paths too, and a failed run has nothing to snapshot -
// widening it would mean every caller deciding what to pass for a column it does
// not care about.
func (s *PostgresStore) SetBackupRunInstallSnapshot(runID int, snapshot string) error {
	_, err := s.db.Exec(`UPDATE backup_runs SET install_snapshot = $1 WHERE id = $2`, snapshot, runID)
	return err
}

// SetBackupRunManifest records the archive's own description on the run.
//
// Written at DISPATCH, before the node has archived anything, and that is
// deliberate: these are the exact bytes handed to the node to write into the
// archive, so the two copies describe the same moment. Capturing it after the
// node reports back would describe the moment the report arrived, which is a
// different one - a modpack changed while a large world was still being
// archived would be recorded against an archive that predates it.
func (s *PostgresStore) SetBackupRunManifest(runID int, manifest string) error {
	_, err := s.db.Exec(`UPDATE backup_runs SET manifest = $1 WHERE id = $2`, manifest, runID)
	return err
}

// backupJobZone writes "" as UTC: the column is NOT NULL, and UTC is what an
// empty zone already means to the scheduler.
func backupJobZone(tz string) string {
	if tz == "" {
		return "UTC"
	}
	return tz
}

// nullableCap stores a nil cap as NULL (no cap).
func nullableCap(v *int64) interface{} {
	if v == nil {
		return nil
	}
	return *v
}

// FailAbandonedBackupRun closes a run the reaper found abandoned, but only
// while it is still running and Core has not completed its upload, and reports
// whether it did. The reaper works through a batch with storage calls in
// between, so the node can finish a listed run meanwhile; closing it then
// would mark a good backup failed and let the reaper delete its archive.
func (s *PostgresStore) FailAbandonedBackupRun(id int, errorMsg string, sizeBytes int64, completed time.Time) (bool, error) {
	res, err := s.db.Exec(
		`UPDATE backup_runs SET status = 'failed', error_message = $1, size_bytes = $2, completed_at = $3
		 WHERE id = $4 AND status = 'running' AND uploaded_bytes IS NULL`,
		errorMsg, sizeBytes, completed, id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}
