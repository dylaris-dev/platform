package packs

// Importing existing Modrinth modpacks. The import list shows every modpack
// project the caller is a member of on Modrinth (their own token decides
// that); importing one creates a pack bound to the project, and each Modrinth
// version becomes a frozen build marked "imported from Modrinth" with its full
// content: Modrinth-hosted files as references, other allowed downloads and
// every override file as uploads. The version's own .mrpack is not stored;
// server installs download it from Modrinth (InstallMrpackURL).

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/validate"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/storage/modpack"

	"github.com/gorilla/mux"
)

const (
	maxImportMrpackBytes = 200 << 20 // as for installs (node/installer_modpack.go)
	maxImportFileBytes   = 256 << 20 // one non-Modrinth file a manifest downloads
	importTimeout        = 45 * time.Minute
	// A build still importing after this belongs to a Core that died. Longer
	// than importTimeout, so a running import is never taken for one.
	importStaleAfter = time.Hour
)

// importSlots bounds how many imports run at once in this Core: each holds the
// archive and its unpacked files in memory, up to several hundred MiB, and
// every pack owner can start as many as they like.
var importSlots = make(chan struct{}, 2)

type importProjectRow struct {
	services.ModrinthProjectSummary
	Hidden bool `json:"hidden"`
	PackID int  `json:"packId,omitempty"`
}

// callerModrinth loads the CALLER's own token: the import list is "my Modrinth".
func (h *PacksHandler) callerModrinth(w http.ResponseWriter, r *http.Request) (string, *services.ModrinthClient, bool) {
	userID, _ := r.Context().Value("userID").(string)
	if h.pat == nil {
		httpx.SendJSONError(w, "Modrinth is not available", http.StatusServiceUnavailable)
		return "", nil, false
	}
	pat, _, err := h.pat.LoadPAT(userID)
	if err != nil {
		httpx.SendJSONError(w, "Connect your Modrinth token first (Account, Modrinth).", http.StatusPreconditionRequired)
		return "", nil, false
	}
	return userID, services.NewModrinthClient(pat), true
}

// memberModpacks are the modpack projects the token's user is a member of.
func memberModpacks(ctx context.Context, mc *services.ModrinthClient) ([]services.ModrinthProjectSummary, error) {
	modrinthUser, _, err := mc.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	all, err := mc.UserProjects(ctx, modrinthUser)
	if err != nil {
		return nil, err
	}
	out := []services.ModrinthProjectSummary{}
	seen := map[string]bool{}
	for _, p := range all {
		if p.ProjectType == "modpack" {
			out = append(out, p)
			seen[p.ID] = true
		}
	}
	// Organization projects are not in /user/{id}/projects; their members
	// reach them through the organization's default permissions.
	if orgProjects, err := mc.UserOrganizationProjects(ctx, modrinthUser); err == nil {
		for _, p := range orgProjects {
			if !seen[p.ID] {
				out = append(out, p)
				seen[p.ID] = true
			}
		}
	}
	return out, nil
}

// ListModrinthProjects GET /api/me/modrinth/projects
func (h *PacksHandler) ListModrinthProjects(w http.ResponseWriter, r *http.Request) {
	userID, mc, ok := h.callerModrinth(w, r)
	if !ok {
		return
	}
	projects, err := memberModpacks(r.Context(), mc)
	if err != nil {
		httpx.SendJSONError(w, "Could not read your Modrinth projects: "+err.Error(), http.StatusBadGateway)
		return
	}
	hidden, err := h.d.Store.HiddenModrinthProjects(userID)
	if err != nil {
		httpx.SendJSONError(w, "Could not read hidden projects", http.StatusInternalServerError)
		return
	}
	hiddenSet := map[string]bool{}
	for _, id := range hidden {
		hiddenSet[id] = true
	}
	rows := make([]importProjectRow, 0, len(projects))
	for _, p := range projects {
		row := importProjectRow{ModrinthProjectSummary: p, Hidden: hiddenSet[p.ID]}
		if pack, err := h.d.Store.GetPackByModrinthProject(p.ID); err == nil && pack != nil {
			row.PackID = pack.ID
		}
		rows = append(rows, row)
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "projects": rows})
}

// SetModrinthProjectHidden PUT /api/me/modrinth/projects/{projectId}/hidden
func (h *PacksHandler) SetModrinthProjectHidden(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value("userID").(string)
	projectID := mux.Vars(r)["projectId"]
	var req struct {
		Hidden bool `json:"hidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || projectID == "" || len(projectID) > 64 {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if err := h.d.Store.SetModrinthProjectHidden(userID, projectID, req.Hidden); err != nil {
		httpx.SendJSONError(w, "Could not save", http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// ImportModrinthProject POST /api/me/modrinth/projects/{projectId}/import
// creates (or finds) the caller's pack for a project they are a member of.
// The versions are imported one by one afterwards, so the panel can show
// progress and one bad version does not sink the rest.
func (h *PacksHandler) ImportModrinthProject(w http.ResponseWriter, r *http.Request) {
	userID, mc, ok := h.callerModrinth(w, r)
	if !ok {
		return
	}
	projectID := mux.Vars(r)["projectId"]
	projects, err := memberModpacks(r.Context(), mc)
	if err != nil {
		httpx.SendJSONError(w, "Could not read your Modrinth projects: "+err.Error(), http.StatusBadGateway)
		return
	}
	var project *services.ModrinthProjectSummary
	for i := range projects {
		if projects[i].ID == projectID {
			project = &projects[i]
		}
	}
	if project == nil {
		httpx.SendJSONError(w, "That Modrinth modpack is not one of yours.", http.StatusForbidden)
		return
	}
	// One Modrinth project is one pack: a teammate who imported it first
	// already made it, and the team decides who reaches it.
	if existing, err := h.d.Store.GetPackByModrinthProject(projectID); err == nil && existing != nil {
		h.membershipFor(r.Context(), userID, projectID)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "pack": existing, "existing": true})
		return
	}
	packs, _ := h.d.Store.ListPacksByOwner(userID)
	slug := project.Slug
	taken := map[string]bool{}
	for _, p := range packs {
		taken[p.InternalSlug] = true
	}
	for n := 2; taken[slug] || !packSlugRe.MatchString(slug); n++ {
		slug = validate.Slugify(project.Slug) + "-" + strconv.Itoa(n)
		if n > 50 {
			httpx.SendJSONError(w, "Could not find a free slug for this pack", http.StatusConflict)
			return
		}
	}
	p := &models.Pack{
		OwnerID:             userID,
		InternalName:        strings.TrimSpace(project.Title),
		InternalSlug:        slug,
		Summary:             strings.TrimSpace(project.Description),
		ModrinthProjectID:   project.ID,
		ModrinthProjectName: project.Slug,
		ModrinthVisibility:  "unlisted",
	}
	id, err := h.d.Store.CreatePack(p)
	if err != nil {
		httpx.SendJSONError(w, "Failed to create pack", http.StatusInternalServerError)
		return
	}
	p.ID = id
	h.membershipFor(r.Context(), userID, project.ID)
	h.audit(r, userID, id, "pack.imported", map[string]any{"modrinthProject": project.ID})
	h.d.Events.Publish(r.Context(), "packs.changed", map[string]interface{}{"ownerId": userID})
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "pack": p})
}

type importVersionRow struct {
	ID            string   `json:"id"`
	VersionNumber string   `json:"versionNumber"`
	VersionType   string   `json:"versionType"`
	GameVersions  []string `json:"gameVersions"`
	Loaders       []string `json:"loaders"`
	DatePublished string   `json:"datePublished"`
	BuildID       int      `json:"buildId,omitempty"`
	// New: published after the newest version the pack has, so it is synced
	// automatically (an older missing version is only imported by hand).
	New bool `json:"new,omitempty"`
}

// ListModrinthVersions GET /api/packs/{id}/modrinth/versions - the project's
// versions and which of them this pack already has (for import and sync).
func (h *PacksHandler) ListModrinthVersions(w http.ResponseWriter, r *http.Request) {
	pack, mc, ok := h.modrinthPageClient(w, r, packRead)
	if !ok {
		return
	}
	versions, err := mc.ProjectVersions(r.Context(), pack.ModrinthProjectID)
	if err != nil {
		httpx.SendJSONError(w, "Could not read the Modrinth versions: "+err.Error(), http.StatusBadGateway)
		return
	}
	builds, _ := h.d.Store.ListPackBuilds(pack.ID)
	have := map[string]int{}
	for _, b := range builds {
		if b.ModrinthVersionID != "" {
			have[b.ModrinthVersionID] = b.ID
		}
	}
	fresh := map[string]bool{}
	for _, v := range newModrinthVersions(versions, builds) {
		fresh[v.ID] = true
	}
	rows := make([]importVersionRow, 0, len(versions))
	for _, v := range versions {
		rows = append(rows, importVersionRow{ID: v.ID, VersionNumber: v.VersionNumber, VersionType: v.VersionType, GameVersions: v.GameVersions, Loaders: v.Loaders, DatePublished: v.DatePublished.UTC().Format("2006-01-02T15:04:05Z"), BuildID: have[v.ID], New: fresh[v.ID]})
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "versions": rows})
}

// ImportModrinthVersion POST /api/packs/{id}/modrinth/versions/{versionId}/import
func (h *PacksHandler) ImportModrinthVersion(w http.ResponseWriter, r *http.Request) {
	pack, mc, ok := h.modrinthPageClient(w, r, packEdit)
	if !ok {
		return
	}
	versionID := mux.Vars(r)["versionId"]
	versions, err := mc.ProjectVersions(r.Context(), pack.ModrinthProjectID)
	if err != nil {
		httpx.SendJSONError(w, "Could not read the Modrinth versions: "+err.Error(), http.StatusBadGateway)
		return
	}
	var version *services.ModrinthProjectVersion
	for i := range versions {
		if versions[i].ID == versionID {
			version = &versions[i]
		}
	}
	if version == nil {
		httpx.SendJSONError(w, "That version does not belong to this pack's Modrinth project.", http.StatusNotFound)
		return
	}
	prov, err := h.d.CoreStorage.BuildModpackProvider()
	if err != nil || prov == nil {
		httpx.SendJSONError(w, "No pack storage configured (Settings -> Modpacks)", http.StatusFailedDependency)
		return
	}
	result, ierr := h.importVersion(r.Context(), prov, pack, version)
	if ierr != nil {
		log.Printf("packs: import of modrinth version %s into pack %d failed: %s", versionID, pack.ID, ierr.msg)
		httpx.SendJSONError(w, ierr.msg, ierr.status)
		return
	}
	if !result.Existing {
		h.audit(r, pack.OwnerID, pack.ID, "build.imported", map[string]any{"modrinthVersion": versionID, "buildId": result.BuildID})
		publishPackEvent(r, h.d, "pack_builds.changed", pack.ID, map[string]interface{}{"packId": pack.ID})
	}
	_ = json.NewEncoder(w).Encode(result)
}

type importVersionResult struct {
	Success  bool     `json:"success"`
	BuildID  int      `json:"buildId"`
	Linked   int      `json:"linked"`
	Uploaded int      `json:"uploaded"`
	Existing bool     `json:"existing,omitempty"` // the pack had this version already
	Warnings []string `json:"warnings,omitempty"`
}

func importStale(b *models.PackBuild) bool {
	return b.Importing() && time.Since(b.CreatedAt) > importStaleAfter
}

// dropStaleImport removes what an import on a Core that died left behind.
func (h *PacksHandler) dropStaleImport(pack *models.Pack, b *models.PackBuild) error {
	objs := h.d.CoreStorage.PackBuildObjects(pack, b)
	if err := h.d.Store.DeletePackBuild(b.ID, pack.ID); err != nil {
		return err
	}
	h.d.CoreStorage.DropPackDirs(objs)
	return nil
}

// importTarget looks at the pack's builds before v is imported: it returns the
// build v already is (0 if none) and the build names that are taken.
func (h *PacksHandler) importTarget(pack *models.Pack, v *services.ModrinthProjectVersion) (int, map[string]bool, *uploadError) {
	builds, err := h.d.Store.ListPackBuilds(pack.ID)
	if err != nil {
		return 0, nil, upErr(http.StatusInternalServerError, "Could not read the pack's builds")
	}
	names := map[string]bool{}
	for i := range builds {
		b := &builds[i]
		switch {
		case b.ModrinthVersionID == v.ID:
			return b.ID, nil, nil
		case importStale(b) && b.ImportVersionID == v.ID:
			if err := h.dropStaleImport(pack, b); err != nil {
				return 0, nil, upErr(http.StatusInternalServerError, "Could not remove an unfinished import of this version")
			}
			continue
		case b.Importing() && b.ImportVersionID == v.ID:
			return 0, nil, upErr(http.StatusConflict, "Version "+v.VersionNumber+" is already being imported.")
		case b.Publishing && b.VersionString == strings.TrimSpace(v.VersionNumber):
			// On Modrinth already, its id not recorded here yet.
			return 0, nil, upErr(http.StatusConflict, "Version "+v.VersionNumber+" is being published from here.")
		}
		names[b.VersionString] = true
	}
	return 0, names, nil
}

// importVersion builds one frozen, imported build. Anything that fails after
// the build row exists removes the build again: half an import is worse than
// none, because it looks like the real version.
func (h *PacksHandler) importVersion(ctx context.Context, prov modpack.ModpackStorageProvider, pack *models.Pack, v *services.ModrinthProjectVersion) (*importVersionResult, *uploadError) {
	select {
	case importSlots <- struct{}{}:
		defer func() { <-importSlots }()
	case <-ctx.Done():
		return nil, upErr(http.StatusServiceUnavailable, "The import was cancelled while waiting for others to finish.")
	}
	ctx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	existing, names, uerr := h.importTarget(pack, v)
	if uerr != nil {
		return nil, uerr
	}
	if existing != 0 {
		return &importVersionResult{Success: true, BuildID: existing, Existing: true}, nil
	}
	file := v.PrimaryMrpack()
	if file == nil {
		return nil, upErr(http.StatusUnprocessableEntity, "Version "+v.VersionNumber+" has no .mrpack file.")
	}
	// 422 means the version itself: the sync goes on to the next one, where any
	// other status stops it until the next pass.
	if file.Size > maxImportMrpackBytes {
		return nil, upErr(http.StatusUnprocessableEntity, fmt.Sprintf("The pack file is larger than the import limit of %d MiB.", maxImportMrpackBytes>>20))
	}
	data, err := services.DownloadAllowed(ctx, file.URL, maxImportMrpackBytes)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, services.ErrDownloadRefused) {
			status = http.StatusUnprocessableEntity
		}
		return nil, upErr(status, "Could not download the pack file: "+err.Error())
	}
	if want := file.Hashes["sha1"]; want != "" && !strings.EqualFold(want, sha1hex(data)) {
		return nil, upErr(http.StatusUnprocessableEntity, "The downloaded pack file does not match Modrinth's checksum.")
	}
	mrpack, err := services.ParseMrpackFull(data)
	if err != nil {
		return nil, upErr(http.StatusUnprocessableEntity, "The pack file could not be read: "+err.Error())
	}

	loader, loaderVersion := services.MrpackLoader(mrpack.Dependencies)
	if loader == "" {
		loader = "vanilla"
	}
	minecraft := mrpack.Dependencies["minecraft"]
	if minecraft == "" && len(v.GameVersions) > 0 {
		minecraft = v.GameVersions[0]
	}
	channel := models.ChannelBeta
	if v.VersionType == "release" {
		channel = models.ChannelRelease
	}
	name := strings.TrimSpace(v.VersionNumber)
	if name == "" || names[name] {
		name = strings.TrimSpace(name + " (" + v.ID + ")")
	}
	build := &models.PackBuild{PackID: pack.ID, VersionString: name, Minecraft: minecraft, Loader: loader, LoaderVersion: loaderVersion, Changelog: v.Changelog, Channel: models.ChannelDraft, ImportedFrom: "modrinth", ImportVersionID: v.ID}
	buildID, err := h.d.Store.CreatePackBuild(build)
	if err != nil {
		// Most likely another import of this version that got here first: the
		// row's import_version_id is unique in the pack.
		log.Printf("packs: build for modrinth version %s in pack %d not created: %v", v.ID, pack.ID, err)
		return nil, upErr(http.StatusConflict, "Could not create the build. Version "+v.VersionNumber+" may be importing already; reload and try again.")
	}
	build.ID = buildID
	var stored []string // the objects this import wrote
	fail := func(status int, msg string) (*importVersionResult, *uploadError) {
		if err := h.d.Store.DeletePackBuild(buildID, pack.ID); err != nil {
			log.Printf("packs: half-imported build %d not removed: %v", buildID, err)
		}
		// The rows naming them went with the build, and the storage cannot list.
		h.d.CoreStorage.DropPackDirs(stored)
		return nil, upErr(status, msg)
	}
	res := &importVersionResult{Success: true, BuildID: buildID}

	// Modrinth files, resolved in bulk.
	ids := []string{}
	for _, f := range mrpack.Files {
		if f.ModrinthVersionID != "" {
			ids = append(ids, f.ModrinthVersionID)
		}
	}
	resolved, err := services.FetchModrinthVersionsBulk(ctx, ids)
	if err != nil {
		return fail(http.StatusBadGateway, "Could not resolve the pack's Modrinth files: "+err.Error())
	}
	for _, f := range mrpack.Files {
		kind := contentTypeForPath(f.Path)
		// The add-time fit check (exact Minecraft version, loader, kind) is for
		// content an author picks by hand. The published manifest already names
		// this file, and launchers install it regardless, so a file that fails
		// the check falls through to a reference to exactly that file rather
		// than refusing the whole version.
		if mv := resolved[f.ModrinthVersionID]; mv != nil && (f.SHA1 == "" || strings.EqualFold(mv.PrimaryFile().Hashes["sha1"], f.SHA1)) && validateModrinthContent(build, mv, kind) == nil {
			if err := h.addModrinthVersion(pack.OwnerID, build, mv, f.Side, kind); err != nil {
				return fail(http.StatusInternalServerError, "Could not add "+path.Base(f.Path)+": "+err.Error())
			}
			res.Linked++
			continue
		}
		// Hosted on Modrinth but not that version's primary file: a reference
		// to the exact file the manifest names, never a stored copy.
		if f.ModrinthProjectID != "" && f.SHA1 != "" && f.SHA512 != "" && validContentTarget(f.Path) {
			if err := h.addModrinthFileReference(pack.OwnerID, build, f, kind); err != nil {
				return fail(http.StatusInternalServerError, "Could not add "+path.Base(f.Path)+": "+err.Error())
			}
			res.Linked++
			continue
		}
		// Not on Modrinth: import the bytes like an upload, from an allowed
		// host only.
		if len(f.Downloads) == 0 {
			res.Warnings = append(res.Warnings, path.Base(f.Path)+" has no download and was skipped.")
			continue
		}
		body, err := services.DownloadAllowed(ctx, f.Downloads[0], maxImportFileBytes)
		if err != nil && !errors.Is(err, services.ErrDownloadRefused) {
			// The build is frozen and never imported again, so a file that is
			// only unreachable right now must not be left out of it for good.
			return fail(http.StatusBadGateway, "Could not download "+path.Base(f.Path)+": "+err.Error())
		}
		if err != nil {
			res.Warnings = append(res.Warnings, path.Base(f.Path)+" could not be downloaded and was skipped: "+err.Error())
			continue
		}
		if f.SHA1 != "" && !strings.EqualFold(f.SHA1, sha1hex(body)) {
			res.Warnings = append(res.Warnings, path.Base(f.Path)+" did not match its checksum and was skipped.")
			continue
		}
		key, herr := h.storeImportedFile(ctx, prov, pack, build, f.Path, kind, f.Side, body)
		stored = append(stored, key)
		if herr != nil {
			return fail(herr.status, herr.msg)
		}
		res.Uploaded++
	}
	for _, o := range mrpack.Overrides {
		if !validContentTarget(o.Path) {
			res.Warnings = append(res.Warnings, o.Path+" has an unusable path and was skipped.")
			continue
		}
		key, herr := h.storeImportedFile(ctx, prov, pack, build, o.Path, contentTypeForPath(o.Path), o.Side, o.Data)
		stored = append(stored, key)
		if herr != nil {
			return fail(herr.status, herr.msg)
		}
		res.Uploaded++
	}

	if ctx.Err() != nil {
		return fail(http.StatusServiceUnavailable, "The import was cancelled.")
	}

	// The version's own .mrpack is not stored: installs take it from Modrinth
	// (InstallMrpackURL), and anything else renders the build from its rows.
	published := v.DatePublished.UTC()
	build.Channel = channel
	build.Frozen = true
	build.ModrinthPublished = true
	build.ModrinthVersionID = v.ID
	build.PublishedAt = &published
	if err := h.d.Store.UpdatePackBuild(build); err != nil {
		return fail(http.StatusInternalServerError, "Could not finish the build: "+err.Error())
	}
	return res, nil
}

// addModrinthFileReference attaches a manifest file hosted on the Modrinth CDN
// as a reference: its own URL and hashes, nothing downloaded or stored.
func (h *PacksHandler) addModrinthFileReference(ownerID string, b *models.PackBuild, f services.MrpackFile, kind string) error {
	if !validContentSide(f.Side) {
		return fmt.Errorf("invalid content side")
	}
	fileName := path.Base(f.Path)
	slug := validate.Slugify(f.ModrinthProjectID)
	modID, err := h.d.Store.UpsertMod(&models.Mod{OwnerID: ownerID, Slug: slug, PrettyName: fileName, ContentType: kind})
	if err != nil {
		return err
	}
	// The column holds 64 characters and the name is only a label here.
	version := []rune(fileName)
	if len(version) > 64 {
		version = version[:64]
	}
	mvID, err := h.d.Store.CreateModversion(&models.Modversion{
		ModID:               modID,
		Version:             string(version),
		Filesize:            f.Size,
		SHA1:                f.SHA1,
		SHA512:              f.SHA512,
		ModrinthDownloadURL: f.Downloads[0],
		Source:              models.SourceModrinth,
		TargetPath:          f.Path,
		ModrinthProjectID:   f.ModrinthProjectID,
		ModrinthVersionID:   f.ModrinthVersionID,
	})
	if err != nil {
		return err
	}
	return h.attachNew(b, mvID, f.Side)
}

// storeImportedFile stores one file of an imported pack the way an upload is
// stored, and attaches it to the build. It returns the key it wrote, also when
// it fails after that.
func (h *PacksHandler) storeImportedFile(ctx context.Context, prov modpack.ModpackStorageProvider, pack *models.Pack, b *models.PackBuild, targetPath, kind, side string, data []byte) (string, *uploadError) {
	if !validContentTarget(targetPath) || !validContentSide(side) {
		return "", upErr(http.StatusUnprocessableEntity, "Unusable path in pack: "+targetPath)
	}
	fileName := path.Base(targetPath)
	slug := validate.Slugify(strings.TrimSuffix(fileName, ".jar"))
	if len(slug) > 100 {
		slug = slug[:100]
	}
	// Equal basenames in different folders must not share catalog metadata.
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%s", b.PackID, b.ID, kind, targetPath)))
	slug = fmt.Sprintf("%s-%x", slug, sum[:8])
	meta, herr := h.streamWrappedUpload(ctx, prov, &memFile{Reader: bytes.NewReader(data)}, targetPath, pack.OwnerID, slug)
	if herr != nil {
		return "", herr
	}
	modID, err := h.d.Store.UpsertMod(&models.Mod{OwnerID: pack.OwnerID, Slug: slug, PrettyName: fileName, ContentType: kind})
	if err != nil {
		return meta.key, upErr(http.StatusInternalServerError, "Failed to save "+fileName)
	}
	mvID, err := h.d.Store.CreateModversion(&models.Modversion{
		ModID: modID, Version: meta.version, Filesize: meta.size, StorageKey: meta.key,
		MD5: meta.md5, SHA1: meta.innerSha1, SHA512: meta.innerSha512,
		Source: models.SourceUpload, TargetPath: targetPath,
	})
	if err != nil {
		return meta.key, upErr(http.StatusInternalServerError, "Failed to save "+fileName)
	}
	if err := h.attachNew(b, mvID, side); err != nil {
		return meta.key, upErr(http.StatusInternalServerError, "Failed to attach "+fileName)
	}
	return meta.key, nil
}

// contentTypeForPath reads the content type off a Minecraft-relative path.
func contentTypeForPath(p string) string {
	lower := strings.ToLower(p)
	switch {
	case strings.HasPrefix(lower, "mods/") && strings.HasSuffix(lower, ".jar"):
		return models.ContentTypeMod
	case strings.HasPrefix(lower, "resourcepacks/"):
		return models.ContentTypeResourcepack
	case strings.HasPrefix(lower, "shaderpacks/"):
		return models.ContentTypeShaderpack
	default:
		return models.ContentTypeConfig
	}
}

func sha1hex(b []byte) string {
	s := sha1.Sum(b)
	return hex.EncodeToString(s[:])
}

// memFile lets in-memory bytes take the upload path, which reads a
// multipart.File (Read, ReadAt, Seek, Close).
type memFile struct{ *bytes.Reader }

func (memFile) Close() error { return nil }
