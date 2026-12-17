package storageapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	nodegrpc "dylaris-core/grpc"
	"dylaris-core/handlers/audit"
	"dylaris-core/store"

	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/corestorage"
	"dylaris-core/services/storagemigrate"
	"dylaris-core/services/storagereach"
	"dylaris-core/storage"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/storage/modpack"

	"github.com/gorilla/mux"
)

// ModpacksCoreStorageDataSetID names the modpacks namespace INSIDE the shared
// Core file storage, as distinct from "modpacks", which is whatever the
// modpack_storage_* settings currently point at. The pair is what makes an
// automated modpacks migration expressible: source "modpacks", target
// "modpacks@core-storage".
const ModpacksCoreStorageDataSetID = "modpacks@core-storage"

// CoreStorageDataSetID names the shared Core file storage AS A WHOLE - every
// key under its root, which is ticket-attachments/ and ticket-backups/
// together (plus templates/, and server-backups/ and modpacks/ for an install
// that has pointed those at Core storage too).
//
// It exists because those namespaces do not have a config each: they all read
// ONE saved Core file storage config, and switching it repoints all of them at
// once. Offering a per-namespace config switch therefore stranded the others -
// migrating one namespace alone and switching left the others pointing at a backend their data had never been copied to,
// and, because their source config then named that new empty backend, the
// operator could not even name the old location to migrate them afterwards.
// One data set covering the whole root is the only config switch that is safe
// to offer for this group; the individual ones keep manifest capture and
// verification for the manual flow.
const CoreStorageDataSetID = "core-storage"

// coreStorageBackendLabel renders a CREDENTIAL-FREE description of where a
// Core-file-storage-scoped data set lives. Safety invariant 6: labels are
// endpoint + bucket + prefix at most, never keys. Every label that reaches a
// manifest, a job record, a log line or a CSV export comes from here or from
// backupStorageLabel. An empty subPrefix means the Core storage root itself.
func coreStorageBackendLabel(cfg corestorage.Config, subPrefix string) string {
	if cfg.Backend == "s3" {
		var parts []string
		if cfg.S3Prefix != "" {
			parts = append(parts, strings.Trim(cfg.S3Prefix, "/"))
		}
		if subPrefix != "" {
			parts = append(parts, subPrefix)
		}
		// Through the sanitizer, NOT a raw concatenation. An s3 endpoint can
		// carry embedded userinfo (https://AKIA...:secret@minio.internal), and
		// this label is persisted into storage_manifests.backend_label, the
		// Redis job record, the panel job log and the manifest CSV export.
		// validateCoreStorageConfig rejects such an endpoint at the boundary;
		// this is the second half, so the guarantee holds for any config that
		// predates or bypasses that check rather than resting on it.
		//
		// TrimSuffix before the call preserves the historic rendering of an
		// endpoint written with a trailing slash; it cannot introduce userinfo.
		// TrimSuffix after it drops the empty trailing prefix segment for a
		// data set that has neither a configured prefix nor a sub-prefix.
		return strings.TrimSuffix(
			storagemigrate.SanitizeBackendLabel(strings.TrimSuffix(cfg.S3Endpoint, "/"), cfg.S3Bucket, strings.Join(parts, "/")),
			"/")
	}
	root := strings.TrimSuffix(cfg.Path, "/")
	if subPrefix == "" {
		return "path:" + root
	}
	return "path:" + root + "/" + subPrefix
}

// backupStorageLabel renders a credential-free description of a
// backup_storages row. The row's Config is NEVER included: it holds bucket
// credentials for the s3 provider.
func backupStorageLabel(bs models.BackupStorage) string {
	return fmt.Sprintf("%s (%s)", bs.Name, bs.Provider)
}

// StorageDataSetResolver turns a data-set id into a live DataSet plus its
// label. It lives in handlers because it needs the Core file storage config,
// the modpack settings and the backup_storages rows - all of which handlers
// already owns.
//
// main.go builds one for the migration service before the router exists, so
// it takes its three dependencies explicitly rather than a Deps.
type StorageDataSetResolver struct {
	st  store.Store
	cs  *corestorage.Manager
	reg *nodegrpc.Registry
}

func NewStorageDataSetResolver(st store.Store, cs *corestorage.Manager, reg *nodegrpc.Registry) *StorageDataSetResolver {
	return &StorageDataSetResolver{st: st, cs: cs, reg: reg}
}

// newResolver is the handlers' (and tests') resolver over their Deps.
func newResolver(d Deps) *StorageDataSetResolver {
	return NewStorageDataSetResolver(d.Store, d.CoreStorage, d.GRPCRegistry)
}

// adHocTargetNote tells the operator how a data set with a backend of its own
// (today: modpacks, and the whole Core file storage) names a migrate target.
// Its SAVED config says where it lives now, so it cannot also be the
// destination; the destination is supplied inline instead.
// The delete wording is deliberately scoped to the manifest rather than to
// "the old copy": the engine deletes exactly the keys the manifest names, so
// post-capture writes survive and, for modpacks, storage objects no database
// row references were never enumerated in the first place.
const adHocTargetNote = "Migrating this data set means naming a new storage config (another S3, or a mounted path) in the wizard. The copy is verified, the active config is switched to the target only after that verification passes, and the objects named in the manifest are deleted from the source only if you opt in. The manual flow (capture a manifest, move the data yourself, reconfigure, verify) is still available."

// combinedCoreStorageNote describes what the whole-Core-file-storage data set
// covers and why it is the one that owns the config switch.
const combinedCoreStorageNote = "Covers the whole Core file storage in one move: ticket attachments and ticket backups (and server backups / modpacks for an install that keeps those on Core storage too). " + adHocTargetNote

// sharedCoreStorageNote is carried by each namespace INSIDE the Core file
// storage. They share one saved config, so none of them can switch it alone
// without stranding the others - see CoreStorageDataSetID.
const sharedCoreStorageNote = "This is one namespace inside the shared Core file storage, and all of them read a single saved config, so it cannot be moved to a new backend on its own. Migrate the \"" + CoreStorageDataSetID + "\" data set to move the whole Core file storage automatically. Capturing a manifest and verifying this namespace on its own still works, for the manual flow."

// nodeLocalNote explains why node-local backup rows are excluded.
const nodeLocalNote = "Node-local archives live on Node disks and are reachable only through the gRPC mesh, so they are not migratable here."

// modpackOrphanNote is surfaced next to every modpacks verdict.
const modpackOrphanNote = "Modpack keys are enumerated from the database, so verification covers database-referenced objects only. An object in storage that no row points at is invisible to this check."

// List describes every data set for the overview.
func (r *StorageDataSetResolver) List(_ context.Context) ([]services.StorageDataSetInfo, error) {
	// The EFFECTIVE config: a selected storage connection is where the data
	// lives, and the inline keys beside it are stale.
	cfg, cfgErr := r.cs.EffectiveConfig()
	label := func(subPrefix string) string {
		if cfgErr != nil {
			return "unavailable: " + cfgErr.Error()
		}
		return coreStorageBackendLabel(cfg, subPrefix)
	}
	out := []services.StorageDataSetInfo{
		// The combined one first: it is the only member of this group that can
		// switch the shared config, so it is the answer to "move my Core file
		// storage somewhere else".
		{ID: CoreStorageDataSetID, Label: "Core file storage (all namespaces)", BackendLabel: label(""), Migratable: true, SupportsTargetConfig: true, Note: combinedCoreStorageNote},
		{ID: storagemigrate.DataSetAttachments, Label: "Ticket attachments", BackendLabel: label(corestorage.PrefixAttachments), Migratable: true, SupportsTargetConfig: false, Note: sharedCoreStorageNote},
		{ID: storagemigrate.DataSetTicketBackups, Label: "Ticket backups", BackendLabel: label(corestorage.PrefixBackups), Migratable: true, SupportsTargetConfig: false, Note: sharedCoreStorageNote},
		{ID: storagemigrate.DataSetTemplates, Label: "Templates", BackendLabel: label(corestorage.PrefixTemplates), Migratable: true, SupportsTargetConfig: false, Note: sharedCoreStorageNote},
		// Modpacks keep an ad-hoc target: modpack_storage_* is their OWN
		// settings namespace, so switching it strands nothing else.
		{ID: storagemigrate.DataSetModpacks, Label: "Modpacks", BackendLabel: r.modpackBackendLabel(), Migratable: true, SupportsTargetConfig: true, Note: modpackOrphanNote},
		// ...but the modpacks namespace INSIDE Core storage is governed by the
		// shared config like the three above, so it is a migrate TARGET only.
		{ID: ModpacksCoreStorageDataSetID, Label: "Modpacks on Core file storage", BackendLabel: label(corestorage.PrefixModpacks), Migratable: true, SupportsTargetConfig: false, Note: modpackOrphanNote + " " + sharedCoreStorageNote},
	}

	storages, err := r.st.ListBackupStorages()
	if err != nil {
		return nil, fmt.Errorf("list backup storages: %w", err)
	}
	for _, bs := range storages {
		info := services.StorageDataSetInfo{
			ID:           storagemigrate.ServerBackupsDataSetID(bs.ID),
			Label:        "Server backups: " + bs.Name,
			BackendLabel: backupStorageLabel(bs),
			Migratable:   bs.Provider != "node-local",
			// Backups are multi-storage by design (backup_storages rows +
			// BackupJob.StorageID), which is strictly richer than one global
			// config, so their target stays another ROW rather than an ad-hoc
			// config. That model is untouched by this workstream.
			SupportsTargetConfig: false,
		}
		if bs.Provider == "node-local" {
			info.Note = nodeLocalNote
		}
		out = append(out, info)
	}
	return out, nil
}

// modpackConfiguredPaths parses the modpack_storage_paths setting. It is a
// JSON array (see storage/modpack.NewProviderFromSettings and
// ModpackSettingsHandler.Set, which writes json.Marshal(cleaned)), NOT a
// comma-separated list, so this must go through json.Unmarshal rather than
// strings.Split - a comma-split would hand back the literal bracketed/quoted
// JSON text as a "path", which would never match a real root and would
// silently defeat sameCoreStorageLocation's same-location refusal for the
// modpacks data set (a garbled source path can never compare equal to any
// real target, so a genuine alias would sail through the check instead of
// being refused).
func (r *StorageDataSetResolver) modpackConfiguredPaths() []string {
	raw, _ := r.st.GetSetting("modpack_storage_paths")
	var paths []string
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &paths)
	}
	return paths
}

// modpackBackendLabel describes the CURRENT modpack backend without touching
// its credentials. coreStorageBackendLabel runs the s3 endpoint through the
// sanitizer: it is operator-supplied, and this label reaches the same manifest
// rows, job records and CSV exports.
func (r *StorageDataSetResolver) modpackBackendLabel() string {
	cfgs, subPrefix, err := r.modpackSource()
	if err != nil {
		return "unavailable: " + err.Error()
	}
	cfg := cfgs[0]
	if cfg.Backend != "s3" && subPrefix == "" {
		// The local backend: name every mirrored root, not just the first.
		return "path:" + strings.Join(r.modpackConfiguredPaths(), ",")
	}
	return coreStorageBackendLabel(cfg, subPrefix)
}

// Resolve builds a live DataSet. Providers resolve PER CALL, never cached.
func (r *StorageDataSetResolver) Resolve(ctx context.Context, id string) (storagemigrate.DataSet, string, error) {
	cfg, err := r.cs.EffectiveConfig()
	if err != nil {
		return nil, "", err
	}

	providerSet := func(subPrefix, label string) (storagemigrate.DataSet, string, error) {
		prov, err := r.cs.BuildProvider(subPrefix)
		if err != nil {
			return nil, "", err
		}
		return storagemigrate.NewProviderDataSet(id, label, prov, coreStorageExcludes(id)...), coreStorageBackendLabel(cfg, subPrefix), nil
	}

	switch id {
	case CoreStorageDataSetID:
		// An EMPTY sub-prefix, so the provider is rooted at the Core storage
		// root and WalkProvider enumerates every namespace under it
		// ("ticket-attachments/...", "ticket-backups/...", ...). Writing those same
		// keys through a target provider that is also rooted at ITS root
		// reproduces the layout exactly, which is what makes one config switch
		// correct for all of them at once.
		return providerSet("", "Core file storage")
	case storagemigrate.DataSetAttachments:
		return providerSet(corestorage.PrefixAttachments, "Ticket attachments")
	case storagemigrate.DataSetTicketBackups:
		return providerSet(corestorage.PrefixBackups, "Ticket backups")
	case storagemigrate.DataSetTemplates:
		return providerSet(corestorage.PrefixTemplates, "Templates")

	case storagemigrate.DataSetModpacks:
		// The live builder, so a selected modpack_storage_connection_id is the
		// source, exactly as every pack read and write sees it.
		prov, err := r.cs.BuildModpackProvider()
		if err != nil {
			return nil, "", fmt.Errorf("modpack storage: %w", err)
		}
		if prov == nil {
			return nil, "", errors.New("modpack storage is not configured")
		}
		return storagemigrate.NewModpackDataSet(id, "Modpacks", prov, r.st), r.modpackBackendLabel(), nil

	case ModpacksCoreStorageDataSetID:
		p, err := r.cs.BuildProvider(corestorage.PrefixModpacks)
		if err != nil {
			return nil, "", err
		}
		return storagemigrate.NewModpackDataSet(id, "Modpacks on Core file storage", modpack.NewCoreStorageProvider(p), r.st),
			coreStorageBackendLabel(cfg, corestorage.PrefixModpacks), nil
	}

	if storageID, ok := storagemigrate.ParseServerBackupsDataSetID(id); ok {
		bs, err := r.st.GetBackupStorage(storageID)
		if err != nil || bs == nil {
			return nil, "", fmt.Errorf("backup storage %d not found", storageID)
		}
		if bs.Provider == "node-local" {
			return nil, "", errors.New(nodeLocalNote)
		}
		st, err := backupstorage.Open(ctx, bs, r.backupDeps())
		if err != nil {
			return nil, "", fmt.Errorf("open backup storage %d: %w", storageID, err)
		}
		ds, err := storagemigrate.NewBackupDataSet(id, "Server backups: "+bs.Name, st)
		if err != nil {
			return nil, "", err
		}
		return ds, backupStorageLabel(*bs), nil
	}
	return nil, "", fmt.Errorf("unknown data set %q", id)
}

// storageSourceLocation is where a data set's objects physically live today,
// plus where an ad-hoc migration target will put them.
//
// The two sub-prefixes exist because they are NOT always equal. The target of
// every config-switchable data set is a Core-storage-shaped provider, so
// tgtSubPrefix is that data set's namespace under the target root. The SOURCE,
// though, is whatever its own backend does, and modpack.LocalProvider writes at
// filepath.Join(base, key) with no sub-directory at all - its root IS
// modpack_storage_paths[0]. Comparing with one shared sub-prefix therefore
// compared "<paths[0]>/modpacks" against "<target>/modpacks" and judged
// paths[0]="/data/modpacks" distinct from a "/data" target that resolves to
// precisely that directory: the copy would rewrite every object onto itself, a
// full verify would pass (comparing each file with itself), the switch would
// succeed and an opted-in deleteSource would then remove the only copy.
type storageSourceLocation struct {
	// cfgs holds one config per root the source is read from and deleted
	// from: several for a mirrored local modpack backend, one otherwise.
	cfgs         []corestorage.Config
	srcSubPrefix string
	tgtSubPrefix string
}

// sourceCoreStorageConfigFor returns the SOURCE data set's effective config and
// sub-prefixes, for the same-location comparison and the labels.
//
// It accepts only data sets that OWN a settings-configured backend, because
// accepting one means offering to repoint that backend after the copy:
//
//   - CoreStorageDataSetID: the whole Core file storage, one config, one root.
//   - modpacks: its own modpack_storage_* namespace.
//
// The namespaces INSIDE the Core file storage (ticket-attachments,
// ticket-backups, modpacks@core-storage) are refused. They have no config of
// their own - they all read the shared one - so switching on behalf of any one
// of them would repoint the others onto a backend their data was never copied
// to, and leave them unrecoverable: their source config would then name that
// new empty backend, so the old location could not even be named as a source
// afterwards.
//
// A server-backups row is refused too: those name a target ROW, not a config.
//
// For modpacks the config is a CoreStorageConfig-SHAPED VIEW of the
// modpack_storage_* settings, built for the comparison and the label only. It
// is never persisted, and SwitchConfig for modpacks writes the modpack
// settings, not the Core file storage ones.
func (r *StorageDataSetResolver) sourceCoreStorageConfigFor(id string) (storageSourceLocation, error) {
	switch id {
	case CoreStorageDataSetID:
		cfg, err := r.cs.EffectiveConfig()
		if err != nil {
			return storageSourceLocation{}, err
		}
		return storageSourceLocation{cfgs: []corestorage.Config{cfg}}, nil
	case storagemigrate.DataSetModpacks:
		// tgtSubPrefix depends on the TARGET's backend; ResolveTarget fills it.
		cfgs, sub, err := r.modpackSource()
		if err != nil {
			return storageSourceLocation{}, err
		}
		return storageSourceLocation{cfgs: cfgs, srcSubPrefix: sub}, nil
	case storagemigrate.DataSetAttachments,
		storagemigrate.DataSetTicketBackups, storagemigrate.DataSetTemplates, ModpacksCoreStorageDataSetID:
		return storageSourceLocation{}, fmt.Errorf(
			"data set %q is one namespace inside the shared Core file storage and cannot switch that config on its own (it would strand the others); migrate %q to move the whole Core file storage automatically, or use the manual flow for this namespace",
			id, CoreStorageDataSetID)
	}
	return storageSourceLocation{}, fmt.Errorf("data set %q does not take a storage config as its target; pick another data set instead", id)
}

// modpackSource is where the modpacks data set lives NOW, in CoreStorageConfig
// shape, plus the sub-prefix its reader adds under that root. It resolves in
// the order Manager.BuildModpackProvider does - a selected storage connection
// first, then the inline modpack_storage_* settings - so the label, the
// same-location guard and the copied data all name the backend the live
// readers use. Never persisted, never validated as a Core file storage config.
//
// The sub-prefix is the reader's real one:
//
//   - connection: ConnectionProvider is rooted at the connection prefix, "".
//   - s3: modpack.S3Provider puts keys at the bucket root, "".
//   - core-storage: BuildProvider(PrefixModpacks).
//   - local: modpack.LocalProvider writes at filepath.Join(base, key), so the
//     configured path IS the root, "". See storageSourceLocation.
//
// The local backend returns one config per mirrored root, never fewer than one:
// modpack.LocalProvider.Delete removes a key from EVERY mirror, so a target that
// is any one of them loses the only copies once deleteSource runs.
func (r *StorageDataSetResolver) modpackSource() ([]corestorage.Config, string, error) {
	conn, ok, err := r.cs.ModpackConnection()
	if err != nil {
		return nil, "", err
	}
	if ok {
		return []corestorage.Config{corestorage.ConfigFromConnection(conn)}, "", nil
	}
	get := func(k string) string {
		v, _ := r.st.GetSetting(k)
		return v
	}
	switch get("modpack_storage_provider") {
	case "s3":
		return []corestorage.Config{{
			Backend:    "s3",
			S3Endpoint: get("modpack_storage_s3_endpoint"),
			S3Bucket:   get("modpack_storage_s3_bucket"),
		}}, "", nil
	case "core-storage":
		cfg, err := r.cs.EffectiveConfig()
		if err != nil {
			return nil, "", err
		}
		return []corestorage.Config{cfg}, corestorage.PrefixModpacks, nil
	default:
		cfgs := []corestorage.Config{}
		for _, p := range r.modpackConfiguredPaths() {
			cfgs = append(cfgs, corestorage.Config{Backend: "path", Path: strings.TrimSpace(p), PathConfirmed: true})
		}
		if len(cfgs) == 0 {
			cfgs = append(cfgs, corestorage.Config{Backend: "path", PathConfirmed: true})
		}
		return cfgs, "", nil
	}
}

// modpackTargetSubPrefix is the sub-prefix a modpacks migration target is
// written under. It must be where the reader switchModpackConfig points
// modpacks at will look:
//
//   - path: modpack_storage_paths becomes [Root(cfg, PrefixModpacks)].
//   - connection: ConnectionProvider, rooted at the connection prefix.
//   - inline s3: modpack.S3Provider, rooted at the bucket. It has no prefix and
//     no path-style option, so a target needing either is refused: the copy
//     would land where the switched reader never looks, and an opted-in
//     deleteSource would then remove the only copy.
func modpackTargetSubPrefix(cfg corestorage.Config) (string, error) {
	if cfg.Backend != "s3" {
		return corestorage.PrefixModpacks, nil
	}
	if cfg.ConnectionID == 0 && (strings.Trim(cfg.S3Prefix, "/") != "" || cfg.S3PathStyle) {
		return "", errors.New("modpack storage's own s3 settings have no prefix or path-style option; save this target as a storage connection and migrate to that connection instead")
	}
	return "", nil
}

// coreStorageDataSetLocation is where ONE data set's objects physically live
// today, expressed in Core-file-storage terms so sameCoreStorageLocation can
// compare two of them.
//
// Unlike storageSourceLocation it carries a single sub-prefix, because both
// sides of a row-to-row comparison are "where this data set lives NOW". The
// source/target prefix split only exists for the ad-hoc-config path, where the
// target is a Core-storage-SHAPED destination that may nest differently from
// the source's own backend.
type coreStorageDataSetLocation struct {
	cfgs      []corestorage.Config
	subPrefix string
}

// dataSetLocation maps ANY data-set id to the physical location its objects
// occupy today, or reports that the id is not location-determinable.
//
// It is a deliberate SIBLING of sourceCoreStorageConfigFor rather than a reuse
// of it, because the two answer different questions. That one answers "may this
// id own a config switch?", so it REFUSES ticket-attachments,
// ticket-backups and modpacks@core-storage - which are exactly the ids this one
// must be able to locate. Conflating them is what left the row-to-row path with
// no same-location refusal at all.
//
// ok == false means "this id's location cannot be determined from here", not
// "this id is distinct from everything". Callers must treat unknown as
// permissive: a server-backups row's location lives in its provider-specific
// Config, and refusing every pair we cannot locate would kill
// server-backups:a -> server-backups:b, a documented legitimate flow.
func (r *StorageDataSetResolver) dataSetLocation(id string) (coreStorageDataSetLocation, bool, error) {
	coreSub := map[string]string{
		CoreStorageDataSetID:                "",
		storagemigrate.DataSetAttachments:   corestorage.PrefixAttachments,
		storagemigrate.DataSetTicketBackups: corestorage.PrefixBackups,
		storagemigrate.DataSetTemplates:     corestorage.PrefixTemplates,
		ModpacksCoreStorageDataSetID:        corestorage.PrefixModpacks,
	}
	if sub, ok := coreSub[id]; ok {
		// The EFFECTIVE config, and an error fails the check closed: the inline
		// keys beside a selected connection are not where the data is.
		cfg, err := r.cs.EffectiveConfig()
		if err != nil {
			return coreStorageDataSetLocation{}, false, err
		}
		return coreStorageDataSetLocation{cfgs: []corestorage.Config{cfg}, subPrefix: sub}, true, nil
	}
	if id == storagemigrate.DataSetModpacks {
		// The modpacks data set follows its OWN backend, which may point at a
		// connection, a local path, an s3 bucket, or back at Core storage - the
		// last of which makes it the very same location as
		// modpacks@core-storage.
		cfgs, sub, err := r.modpackSource()
		if err != nil {
			return coreStorageDataSetLocation{}, false, err
		}
		return coreStorageDataSetLocation{cfgs: cfgs, subPrefix: sub}, true, nil
	}

	// A backup_storages row with provider "core-storage" ALWAYS lands under
	// backup.CoreStorageSubPrefix in the shared Core file storage, whatever its
	// Config says - Open ignores the Config entirely for that provider. Two such
	// rows are therefore one location, and this workstream allowlisted
	// "core-storage" as a backup provider, so creating a second one is trivial.
	// backupStorageLabel is only "Name (provider)", so their labels differ by
	// design and no label-based mitigation can catch this.
	//
	// Every other provider keeps its location in the row's Config, which this
	// function does not parse; those stay not-determinable.
	if storageID, ok := storagemigrate.ParseServerBackupsDataSetID(id); ok {
		bs, err := r.st.GetBackupStorage(storageID)
		if err == nil && bs != nil && bs.Provider == "core-storage" {
			cfg, err := r.cs.EffectiveConfig()
			if err != nil {
				return coreStorageDataSetLocation{}, false, err
			}
			return coreStorageDataSetLocation{cfgs: []corestorage.Config{cfg}, subPrefix: corestorage.PrefixServerBackups}, true, nil
		}
	}
	return coreStorageDataSetLocation{}, false, nil
}

// EnsureDistinctDataSetLocations refuses a source/target data-set pair that
// resolves to one physical location. See the interface doc in
// services.StorageDataSetResolver for why the check has to exist at all.
//
// It compares LOCATIONS through sameCoreStorageLocation - the same comparator
// the ad-hoc-config path uses, which is location-complete (filepath.Clean fast
// path plus os.SameFile, so a symlink, junction or bind-mount alias is caught;
// trimmed endpoint + bucket + effective prefix for s3) - and never labels.
//
// It refuses two shapes of overlap, with separate messages because they fail
// differently:
//
//	EQUALITY - the pair is one location under two names. The copy rewrites every
//	object onto itself and the verification compares that location against its
//	own manifest.
//
//	CONTAINMENT - one side nests inside the other on the same root, e.g.
//	ticket-attachments -> core-storage (ticket-attachments/ lives inside the
//	storage root) or core-storage -> modpacks@core-storage. Data-set keys are
//	relative to their own sub-prefix, so copying across a nesting boundary
//	rebases them into the OTHER data set's live namespace, and copyOne
//	overwrites on a checksum mismatch.
//	This is not over-refusal: a nested pair is never a meaningful migration,
//	because the contained side is already stored inside the containing one.
//
// What it deliberately does NOT refuse: a pair where either side is not
// location-determinable. Inequality is not proof, and refusing on unknown would
// kill server-backups:a -> server-backups:b.
func (r *StorageDataSetResolver) EnsureDistinctDataSetLocations(_ context.Context, sourceID, targetID string) error {
	src, srcOK, err := r.dataSetLocation(sourceID)
	if err != nil {
		return err
	}
	tgt, tgtOK, err := r.dataSetLocation(targetID)
	if err != nil {
		return err
	}
	if !srcOK || !tgtOK {
		return nil
	}
	// Every pair: a mirrored local modpack backend is several roots.
	for _, srcCfg := range src.cfgs {
		for _, tgtCfg := range tgt.cfgs {
			if err := ensureDistinctPair(sourceID, targetID, srcCfg, tgtCfg, src.subPrefix, tgt.subPrefix); err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureDistinctPair(sourceID, targetID string, srcCfg, tgtCfg corestorage.Config, srcSub, tgtSub string) error {
	same, err := corestorage.SameLocation(srcCfg, tgtCfg, srcSub, tgtSub)
	if err != nil {
		return err
	}
	if same {
		return fmt.Errorf("%w: data sets %q and %q are different names for one physical location, so copying between them would rewrite every object onto itself and the verification would compare that location against its own manifest; pick a target that lives somewhere else",
			corestorage.ErrTargetSameLocation, sourceID, targetID)
	}

	// Containment is only possible on a shared ROOT, so the sub-prefixes are
	// compared only once the roots are known to match. Passing "" here asks
	// sameCoreStorageLocation the root-level question with the same
	// symlink/bind-mount-aware comparator used above.
	sameRoot, err := corestorage.SameLocation(srcCfg, tgtCfg, "", "")
	if err != nil {
		return err
	}
	if !sameRoot {
		return nil
	}
	if subPrefixContains(tgtSub, srcSub) {
		return fmt.Errorf("%w: data set %q is stored INSIDE %q, so copying it there would rebase its keys into the other data set's live namespace and overwrite any object whose name collides; there is nothing to move, the objects are already there",
			corestorage.ErrTargetNestedLocation, sourceID, targetID)
	}
	if subPrefixContains(srcSub, tgtSub) {
		return fmt.Errorf("%w: data set %q is stored INSIDE %q, so copying the outer one into it would rebase every key into the inner data set's live namespace and overwrite any object whose name collides",
			corestorage.ErrTargetNestedLocation, targetID, sourceID)
	}
	return nil
}

// subPrefixContains reports whether outer strictly nests inner: every object
// stored under inner also sits inside outer. The empty sub-prefix is the
// storage ROOT and therefore contains every other data set.
//
// Equality returns false on purpose. That is the same-location case, which the
// caller has already refused with a message describing that failure instead.
// The comparison is segment-aware so a future sub-prefix "modpacks-archive" is
// not read as living inside "modpacks".
func subPrefixContains(outer, inner string) bool {
	outer = strings.Trim(outer, "/")
	inner = strings.Trim(inner, "/")
	if outer == inner {
		return false
	}
	if outer == "" {
		return true
	}
	return strings.HasPrefix(inner, outer+"/")
}

// ResolveTarget builds the target DataSet from an AD-HOC storage config, i.e.
// one supplied in the start request and never saved. This is what makes the
// Core-file-storage data sets migratable at all: their saved config says where
// they live now, so the destination has to be named separately.
//
// Order matters. Validate, then refuse a same-location target, and only then
// build a provider. The refusal has to land HERE, at Start, because by the time
// the copy loop noticed it would already have rewritten source objects onto
// themselves.
// targetCoreStorageConfig resolves a migration target into a CoreStorageConfig,
// loading a referenced storage connection when one is set. For a connection
// target the credentials come from the connection (decrypted in the store), the
// backend is s3, and ConnectionID is preserved so a switch persists the
// reference. For an inline target it is the plain field mapping.
func (r *StorageDataSetResolver) targetCoreStorageConfig(tc services.StorageTargetConfig) (corestorage.Config, error) {
	if tc.ConnectionID != 0 {
		conn, err := r.st.GetStorageConnection(tc.ConnectionID)
		if err != nil {
			return corestorage.Config{}, fmt.Errorf("target storage connection %d: %w", tc.ConnectionID, err)
		}
		cfg := corestorage.ConfigFromConnection(conn)
		cfg.ConnectionID = tc.ConnectionID
		return cfg, nil
	}
	return corestorage.ConfigFromTarget(tc), nil
}

func (r *StorageDataSetResolver) ResolveTarget(_ context.Context, sourceID string, tc services.StorageTargetConfig) (storagemigrate.DataSet, string, error) {
	loc, err := r.sourceCoreStorageConfigFor(sourceID)
	if err != nil {
		return nil, "", err
	}
	tgtCfg, err := r.targetCoreStorageConfig(tc)
	if err != nil {
		return nil, "", err
	}
	if err := corestorage.Validate(tgtCfg); err != nil {
		return nil, "", fmt.Errorf("target storage config: %w", err)
	}
	if sourceID == storagemigrate.DataSetModpacks {
		if loc.tgtSubPrefix, err = modpackTargetSubPrefix(tgtCfg); err != nil {
			return nil, "", err
		}
	}
	if sourceID == CoreStorageDataSetID {
		// Both sides are walked or written through a provider at the storage
		// ROOT, which a trailing-slash prefix makes address other keys than
		// the namespace readers.
		for _, c := range append([]corestorage.Config{tgtCfg}, loc.cfgs...) {
			if err := corestorage.EnsureRootAddressable(c); err != nil {
				return nil, "", err
			}
		}
	}
	for _, srcCfg := range loc.cfgs {
		if err := corestorage.EnsureDistinctLocation(srcCfg, tgtCfg, loc.srcSubPrefix, loc.tgtSubPrefix); err != nil {
			return nil, "", err
		}
		// A target nested in the source (or around it) is refused like an
		// equal one wherever the source side covers a whole directory: the
		// core-storage data set walks its root, so a re-run lists the target's
		// objects as source keys and deleteSource removes them; a modpack
		// mirror delete walks every mirror. The modpacks s3 source lists only
		// database keys, so containment there is harmless.
		walksRoot := sourceID == CoreStorageDataSetID ||
			(sourceID == storagemigrate.DataSetModpacks && srcCfg.Backend != "s3" && tgtCfg.Backend != "s3")
		if !walksRoot {
			continue
		}
		overlap, err := locationsOverlap(srcCfg, loc.srcSubPrefix, tgtCfg, loc.tgtSubPrefix)
		if err != nil {
			return nil, "", err
		}
		if overlap {
			return nil, "", fmt.Errorf("%w: the target and the source location contain one another; pick a bucket, prefix or path outside the source", corestorage.ErrTargetNestedLocation)
		}
	}
	prov, err := corestorage.BuildTargetProvider(tgtCfg, loc.tgtSubPrefix)
	if err != nil {
		return nil, "", err
	}
	// The label is credential-free by construction; it is the ONLY thing about
	// this config that reaches the job record, the logs or the audit.
	label := coreStorageBackendLabel(tgtCfg, loc.tgtSubPrefix)

	if sourceID == storagemigrate.DataSetModpacks {
		return storagemigrate.NewModpackDataSet(sourceID, "Migration target", modpack.NewCoreStorageProvider(prov), r.st), label, nil
	}
	return storagemigrate.NewProviderDataSet(sourceID, "Migration target", prov, coreStorageExcludes(sourceID)...), label, nil
}

// SourceDeleteCheck pins where the Core file storage is now and returns the
// check for it. The job runs it again after the switch, when the effective
// config already names the target.
func (r *StorageDataSetResolver) SourceDeleteCheck(_ context.Context, sourceID string) (func(context.Context) error, error) {
	if sourceID != CoreStorageDataSetID {
		return func(context.Context) error { return nil }, nil
	}
	core, err := r.cs.EffectiveConfig()
	if err != nil {
		return nil, err
	}
	return func(context.Context) error { return r.ensureSourceDeletable(core) }, nil
}

// ensureSourceDeletable refuses deleting the Core file storage source while
// something the switch does not repoint keeps data at, inside or around its
// root: modpacks, templates or server backups on the same connection, bucket
// or directory. The data set covers the whole root, so the delete would take
// their objects too while their own settings still name the source.
// Only CoreStorageDataSetID needs it: the modpacks data set is its own
// namespace, and the per-namespace data sets cannot delete.
func (r *StorageDataSetResolver) ensureSourceDeletable(core corestorage.Config) error {
	type consumer struct {
		what string
		cfgs []corestorage.Config
		sub  string
	}
	var consumers []consumer

	packs, sub, err := r.modpackSource()
	if err != nil {
		return fmt.Errorf("modpack storage: %w", err)
	}
	// The "core-storage" modpack backend is a namespace of the source itself
	// and is repointed by the switch with everything else.
	if sub != corestorage.PrefixModpacks {
		consumers = append(consumers, consumer{"Modpack storage", packs, sub})
	}

	// Users' own storages too: one of them may sit in the same bucket.
	storages, err := r.st.ListAllBackupStorages()
	if err != nil {
		return fmt.Errorf("list backup storages: %w", err)
	}
	for _, bs := range storages {
		c := consumer{what: fmt.Sprintf("Backup storage %q", bs.Name)}
		if bs.OwnerID != nil {
			c.what = fmt.Sprintf("Backup storage %q of user %s", bs.Name, *bs.OwnerID)
		}
		var bad error
		switch bs.Provider {
		case "core-storage", "node-local":
			continue
		case "local", "shared":
			var lc backupstorage.LocalConfig
			bad = json.Unmarshal(bs.Config, &lc)
			c.cfgs = []corestorage.Config{{Backend: "path", Path: lc.BasePath}}
		case "s3":
			var sc backupstorage.S3Config
			bad = json.Unmarshal(bs.Config, &sc)
			c.cfgs = []corestorage.Config{{Backend: "s3", S3Endpoint: sc.Endpoint, S3Bucket: sc.Bucket, S3Prefix: sc.Prefix}}
		case "connection":
			var cc backupstorage.ConnectionConfig
			if bad = json.Unmarshal(bs.Config, &cc); bad == nil {
				conn, err := r.st.GetStorageConnection(cc.ConnectionID)
				if err != nil {
					bad = err
				} else {
					c.cfgs = []corestorage.Config{corestorage.ConfigFromConnection(conn)}
					c.sub = cc.Prefix
					if strings.TrimSpace(c.sub) == "" {
						c.sub = backupstorage.CoreStorageSubPrefix
					}
				}
			}
		default:
			bad = fmt.Errorf("unknown provider %q", bs.Provider)
		}
		if bad != nil {
			// Unreadable cannot be shown to be elsewhere.
			return fmt.Errorf("%s cannot be located (%v), so deleting the source could take its backups; migrate without deleting the source", c.what, bad)
		}
		consumers = append(consumers, c)
	}

	conns, err := r.st.ListStorageConnections()
	if err != nil {
		return fmt.Errorf("list storage connections: %w", err)
	}
	defaultTemplates, _ := r.st.GetSetting(services.TemplatesStorageConnectionKey)
	for i := range conns {
		n, err := r.st.CountTemplatesOnStorageConnection(conns[i].ID)
		if err != nil {
			return fmt.Errorf("count templates on storage connection %d: %w", conns[i].ID, err)
		}
		if n > 0 || strings.TrimSpace(defaultTemplates) == strconv.Itoa(conns[i].ID) {
			consumers = append(consumers, consumer{fmt.Sprintf("Templates on storage connection %q", conns[i].Name), []corestorage.Config{corestorage.ConfigFromConnection(&conns[i])}, corestorage.PrefixTemplates})
		}
	}

	for _, c := range consumers {
		for _, cfg := range c.cfgs {
			if cfg.Backend != "s3" && strings.TrimSpace(cfg.Path) == "" {
				continue // nothing configured, nothing stored
			}
			overlap, err := locationsOverlap(core, "", cfg, c.sub)
			if err != nil {
				return err
			}
			if overlap {
				return fmt.Errorf("%s keeps its data inside the Core file storage being moved, and its own settings are not repointed by this migration, so deleting the source would delete that data; migrate without deleting the source, or move it first", c.what)
			}
		}
	}
	return nil
}

// locationsOverlap reports whether two locations are one place or one lies
// inside the other.
func locationsOverlap(a corestorage.Config, aSub string, b corestorage.Config, bSub string) (bool, error) {
	if a.Backend == "s3" && b.Backend == "s3" {
		ab, bb := a, b
		ab.S3Prefix, bb.S3Prefix = "", ""
		sameBucket, err := corestorage.SameLocation(ab, bb, "", "")
		if err != nil || !sameBucket {
			return false, err
		}
		pa := strings.Trim(path.Join(strings.Trim(a.S3Prefix, "/"), aSub), "/")
		pb := strings.Trim(path.Join(strings.Trim(b.S3Prefix, "/"), bSub), "/")
		return pa == pb || pa == "" || pb == "" || strings.HasPrefix(pa, pb+"/") || strings.HasPrefix(pb, pa+"/"), nil
	}
	if a.Backend == "s3" || b.Backend == "s3" {
		return false, nil
	}
	same, err := corestorage.SameLocation(a, b, aSub, bSub)
	if err != nil || same {
		return same, err
	}
	return pathNests(corestorage.Root(a, aSub), corestorage.Root(b, bSub)), nil
}

// pathNests reports whether one directory lies strictly inside the other.
func pathNests(a, b string) bool {
	inside := func(outer, inner string) bool {
		rel, err := filepath.Rel(filepath.Clean(outer), filepath.Clean(inner))
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
	}
	return inside(a, b) || inside(b, a)
}

// coreStorageExcludes is what a data set rooted at the Core storage root
// leaves out: the reachability verifier's own files, which every Core
// rewrites on its own schedule (see storagereach.MachineOwnedDirs). Excluded on
// the target too, so the verify's extra-object check does not count the
// beacons the live fleet writes there after a switch.
func coreStorageExcludes(id string) []string {
	if id == CoreStorageDataSetID {
		return storagereach.MachineOwnedDirs()
	}
	return nil
}

// SwitchConfig makes the target config the ACTIVE one for sourceID. Called only
// from the job's switching_config phase, only after a passing verification, and
// it is the one and only place the target's S3 secret is persisted.
//
// It writes through persistCoreStorageConfig, the same writer SaveConfig uses,
// so the settings form and the migration cannot drift apart.
func (r *StorageDataSetResolver) SwitchConfig(ctx context.Context, sourceID string, tc services.StorageTargetConfig, pin services.StorageLocationPin) error {
	if _, err := r.sourceCoreStorageConfigFor(sourceID); err != nil {
		return err
	}
	cfg, err := r.targetCoreStorageConfig(tc)
	if err != nil {
		return err
	}
	if err := corestorage.Validate(cfg); err != nil {
		return fmt.Errorf("target storage config: %w", err)
	}
	tgtSub := ""
	if sourceID == storagemigrate.DataSetModpacks {
		if tgtSub, err = modpackTargetSubPrefix(cfg); err != nil {
			return err
		}
	}
	// The labels name endpoint, bucket and prefix, or the path: exactly what
	// decides where the copied objects are. An empty pin is not checked; the
	// job always passes both.
	if now := coreStorageBackendLabel(cfg, tgtSub); pin.Target != "" && now != pin.Target {
		return fmt.Errorf("the target now resolves to %s, but the copy was made to and verified at %s (was its storage connection edited during the migration?); nothing was switched", now, pin.Target)
	}
	if pin.Source != "" {
		var now string
		if sourceID == storagemigrate.DataSetModpacks {
			now = r.modpackBackendLabel()
		} else {
			eff, err := r.cs.EffectiveConfig()
			if err != nil {
				return err
			}
			now = coreStorageBackendLabel(eff, "")
		}
		if now != pin.Source {
			return fmt.Errorf("the source config now resolves to %s, but the migration copied from %s (was the storage config changed during the migration?); nothing was switched", now, pin.Source)
		}
	}
	if sourceID == storagemigrate.DataSetModpacks {
		// Modpacks have their own settings namespace; point THOSE at the
		// target rather than repointing the shared Core file storage, which
		// three other data sets also read. The host-path guard below is NOT
		// applied here on purpose: the modpack settings form has no such guard
		// either, so guarding only the migration path would be an asymmetry in
		// the other direction. Modpacks on a multi-Core host path stay the
		// modpack settings form's concern, not this one's.
		return r.switchModpackConfig(cfg)
	}
	// The same shared-storage proof the settings form requires through
	// checkSharedStorageReachable. Without it a migration to a target no other
	// Core can actually reach persists with no check at all, landing the
	// deployment in exactly the split-storage state the guard on SaveConfig
	// exists to prevent - and, unlike the count-only guard this replaced, it
	// also catches an s3 target with credentials that do not work. The job
	// surfaces this error with the source left intact and nothing deleted.
	if err := r.cs.CheckSharedReachable(ctx, cfg); err != nil {
		return err
	}
	// cfg.S3SecretKey, not a "was a secret submitted" flag: persistCoreStorageConfig
	// takes the secret VALUE so the only thing it can ever write is the one
	// handed to it (see its doc comment - a boolean form let a secret-only
	// rotation silently no-op in an earlier review).
	return r.cs.PersistConfig(cfg, cfg.S3SecretKey)
}

// switchModpackConfig repoints the modpack_storage_* settings at cfg, as one
// group: corestorage.WriteSettings restores the earlier keys on a failure.
func (r *StorageDataSetResolver) switchModpackConfig(cfg corestorage.Config) error {
	// Point (or un-point) modpack storage at a saved connection. Written
	// unconditionally so an inline switch clears a previously-selected connection
	// too; buildModpackStorageProvider checks this id before the inline settings.
	kv := [][2]string{{corestorage.KeyModpackConnectionID, corestorage.ConnIDSetting(cfg.ConnectionID)}}
	if cfg.Backend == "s3" {
		kv = append(kv,
			[2]string{"modpack_storage_provider", "s3"},
			[2]string{"modpack_storage_s3_endpoint", cfg.S3Endpoint},
			[2]string{"modpack_storage_s3_bucket", cfg.S3Bucket},
			[2]string{"modpack_storage_s3_region", cfg.S3Region},
			[2]string{"modpack_storage_s3_access_key", cfg.S3AccessKey},
			[2]string{"modpack_storage_s3_secret_key", cfg.S3SecretKey},
		)
		return corestorage.WriteSettings(r.st, kv)
	}
	// Clear the stored s3 secret when the backend leaves s3, mirroring
	// persistCoreStorageConfig: an orphaned credential for a backend nothing
	// reads any more is a liability, and it leaves the settings form reporting
	// a secret is set for a provider that has none.
	pathsJSON, _ := json.Marshal([]string{corestorage.Root(cfg, corestorage.PrefixModpacks)})
	kv = append(kv,
		[2]string{"modpack_storage_provider", "local"},
		[2]string{"modpack_storage_s3_secret_key", ""},
		[2]string{"modpack_storage_paths", string(pathsJSON)},
	)
	return corestorage.WriteSettings(r.st, kv)
}

// storageMigrationAuditPayload builds the audit detail for a start request.
// The target config is reduced to its credential-free label: an audit row is
// long-lived and widely readable, so a secret landing there would outlive and
// out-share the request that carried it.
func storageMigrationAuditPayload(req services.StorageMigrationRequest, jobID string) map[string]interface{} {
	target := req.TargetDataSet
	if req.TargetConfig != nil {
		if req.TargetConfig.ConnectionID != 0 {
			// A connection target has no inline credentials to label; name the
			// reference instead. Still credential-free.
			target = fmt.Sprintf("storage-connection:%d", req.TargetConfig.ConnectionID)
		} else {
			target = coreStorageBackendLabel(corestorage.ConfigFromTarget(*req.TargetConfig), req.DataSet)
		}
	}
	return map[string]interface{}{
		"action":       "storage_migration_start",
		"kind":         string(req.Kind),
		"dataSet":      req.DataSet,
		"target":       target,
		"verifyMode":   req.VerifyMode,
		"deleteSource": req.DeleteSource,
		"jobId":        jobID,
	}
}

// backupDeps mirrors BackupHandler.backupDeps so the resolver can open a
// core-storage backup row too.
func (r *StorageDataSetResolver) backupDeps() backupstorage.Deps {
	return backupstorage.Deps{
		Registry:  r.reg,
		NodeStore: r.st,
		CoreStorage: func(subPrefix string) (backupstorage.Storage, error) {
			prov, err := r.cs.BuildProvider(subPrefix)
			if err != nil {
				return nil, err
			}
			return storage.NewCoreStorageBackupAdapter(prov), nil
		},
		Connection: r.cs.ConnectionBackupBuilder(),
	}
}

// --- HTTP surface ---

// StorageMigrationHandler exposes the in-panel blob storage migration. All
// endpoints are gated at the route by AuthMiddleware + RequireCap
// (settings.read for reads, settings.write for mutations), matching the
// db-migration and core-storage precedent exactly.
type StorageMigrationHandler struct {
	d Deps
}

func NewStorageMigrationHandler(d Deps) *StorageMigrationHandler {
	return &StorageMigrationHandler{d: d}
}

// Overview GET /api/admin/storage/overview - PANEL settings.read.
func (h *StorageMigrationHandler) Overview(w http.ResponseWriter, r *http.Request) {
	sets, err := newResolver(h.d).List(r.Context())
	if err != nil {
		httpx.SendJSONError(w, "Failed to describe storage: "+err.Error(), http.StatusInternalServerError)
		return
	}
	type overviewEntry struct {
		services.StorageDataSetInfo
		LatestManifest *models.StorageManifest `json:"latestManifest"`
	}
	out := make([]overviewEntry, 0, len(sets))
	for _, s := range sets {
		e := overviewEntry{StorageDataSetInfo: s}
		// Surfaced, not swallowed: rendering a storage-layer failure as "no
		// manifest yet" would tell an operator their last capture is gone.
		ms, err := h.d.Store.ListStorageManifests(s.ID, 1)
		if err != nil {
			httpx.SendJSONError(w, "Failed to load manifests for "+s.ID+": "+err.Error(), http.StatusInternalServerError)
			return
		}
		if len(ms) > 0 {
			e.LatestManifest = &ms[0]
		}
		out = append(out, e)
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "dataSets": out})
}

// GetJob GET /api/admin/storage/migration - PANEL settings.read.
func (h *StorageMigrationHandler) GetJob(w http.ResponseWriter, r *http.Request) {
	if h.d.StorageMigration == nil {
		httpx.SendJSONError(w, "Storage migration not available", http.StatusServiceUnavailable)
		return
	}
	job, ok, err := h.d.StorageMigration.GetJob(r.Context())
	if err != nil {
		httpx.SendJSONError(w, "Failed to read job: "+err.Error(), http.StatusInternalServerError)
		return
	}
	resp := map[string]interface{}{"success": true, "hasJob": ok}
	if ok {
		resp["job"] = job
	}
	json.NewEncoder(w).Encode(resp)
}

// Start POST /api/admin/storage/migration - PANEL settings.write. Returns 202
// with the initial job; 409 when one is already running; 400 on a bad request.
func (h *StorageMigrationHandler) Start(w http.ResponseWriter, r *http.Request) {
	var req services.StorageMigrationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	// Validate BEFORE the service-availability check, so a request that
	// violates safety invariant 2 is rejected as 400 regardless of whether
	// Redis happens to be up.
	if err := req.Validate(); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if h.d.StorageMigration == nil {
		httpx.SendJSONError(w, "Storage migration not available", http.StatusServiceUnavailable)
		return
	}

	actorID, _ := r.Context().Value("userID").(string)
	actorName := h.resolveUsername(actorID)

	job, err := h.d.StorageMigration.Start(r.Context(), req, actorID, actorName)
	if err != nil {
		if errors.Is(err, services.ErrStorageMigrationRunning) {
			httpx.SendJSONError(w, err.Error(), http.StatusConflict)
			return
		}
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	audit.LogIdentity(h.d.Store, r, audit.AuditEventStorageMigrationStart, actorID, "", storageMigrationAuditPayload(req, job.ID))
	if h.d.Events != nil {
		h.d.Events.Publish(r.Context(), "storagemigration.changed", nil)
	}

	// The response carries the JOB, never the request: StorageMigrationJob has
	// no target-config field at all (Task 13), so the target's S3 secret cannot
	// be echoed back to the caller.
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "job": job})
}

// Cancel POST /api/admin/storage/migration/cancel - PANEL settings.write.
func (h *StorageMigrationHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	if h.d.StorageMigration == nil {
		httpx.SendJSONError(w, "Storage migration not available", http.StatusServiceUnavailable)
		return
	}
	if err := h.d.StorageMigration.Cancel(r.Context()); err != nil {
		if errors.Is(err, services.ErrNoStorageMigrationJob) {
			httpx.SendJSONError(w, err.Error(), http.StatusNotFound)
			return
		}
		httpx.SendJSONError(w, err.Error(), http.StatusConflict)
		return
	}
	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventStorageMigrationCancel, actorID, "", map[string]interface{}{
		"action": "storage_migration_cancel",
	})
	if h.d.Events != nil {
		h.d.Events.Publish(r.Context(), "storagemigration.changed", nil)
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// ListManifests GET /api/admin/storage/manifests - PANEL settings.read.
// Optional ?dataSet= filter and ?limit=.
func (h *StorageMigrationHandler) ListManifests(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ms, err := h.d.Store.ListStorageManifests(r.URL.Query().Get("dataSet"), limit)
	if err != nil {
		httpx.SendJSONError(w, "Failed to list manifests: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if ms == nil {
		ms = []models.StorageManifest{}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "manifests": ms})
}

// ExportManifest GET /api/admin/storage/manifests/{id}/export - PANEL
// settings.read. Streams CSV (key,size,sha256), not JSON: a 100k-entry
// manifest as one JSON blob is hostile to both the browser and whatever
// out-of-band tooling the admin uses to move the data. encoding/csv handles
// quoting, so a key containing a comma or a quote survives the round trip.
func (h *StorageMigrationHandler) ExportManifest(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	m, err := h.d.Store.GetStorageManifest(id)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load manifest: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if m == nil {
		httpx.SendJSONError(w, "Manifest not found", http.StatusNotFound)
		return
	}
	entries, err := h.d.Store.ListStorageManifestEntries(id)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load manifest entries: "+err.Error(), http.StatusInternalServerError)
		return
	}

	filename := fmt.Sprintf("dylaris-manifest-%d-%s.csv", m.ID, safeFilenamePart(m.DataSet))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")

	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{"key", "size", ChecksumColumnName(m.Algo)})
	for _, e := range entries {
		_ = cw.Write([]string{e.Key, strconv.FormatInt(e.Size, 10), e.Checksum})
	}
}

// ChecksumColumnName names the CSV checksum column after the manifest's algo,
// so an export is self-describing.
func ChecksumColumnName(algo string) string {
	if algo == "" {
		return storagemigrate.ChecksumAlgo
	}
	return algo
}

// safeFilenamePart strips anything that would need quoting in a
// Content-Disposition filename.
func safeFilenamePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return b.String()
}

// DeleteManifest DELETE /api/admin/storage/manifests/{id} - PANEL
// settings.write. Entries cascade.
//
// An unknown id is a 404 and writes no audit row, matching ExportManifest on
// the same id. Reporting success for a manifest that was never there tells the
// operator a deletion happened, and an audit trail that records deletions which
// did not occur is worse than no entry at all.
func (h *StorageMigrationHandler) DeleteManifest(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid ID", http.StatusBadRequest)
		return
	}
	m, err := h.d.Store.GetStorageManifest(id)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load manifest: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if m == nil {
		httpx.SendJSONError(w, "Manifest not found", http.StatusNotFound)
		return
	}
	if err := h.d.Store.DeleteStorageManifest(id); err != nil {
		httpx.SendJSONError(w, "Failed to delete manifest: "+err.Error(), http.StatusInternalServerError)
		return
	}
	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventStorageManifestDeleted, actorID, "", map[string]interface{}{
		"action":     "storage_manifest_delete",
		"manifestId": id,
	})
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// resolveUsername best-effort maps a user UUID to a display name.
func (h *StorageMigrationHandler) resolveUsername(id string) string {
	if id == "" {
		return ""
	}
	if u, err := h.d.Store.GetUserByID(id); err == nil && u != nil {
		return u.Username
	}
	return ""
}
