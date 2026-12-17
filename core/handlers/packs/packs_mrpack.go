package packs

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/corestorage"
	"dylaris-core/storage/modpack"

	"github.com/gorilla/mux"
)

type mrpackIndexOut struct {
	FormatVersion int               `json:"formatVersion"`
	Game          string            `json:"game"`
	VersionID     string            `json:"versionId"`
	Name          string            `json:"name"`
	Summary       string            `json:"summary,omitempty"`
	Files         []mrpackFileOut   `json:"files"`
	Dependencies  map[string]string `json:"dependencies"`
}

type mrpackFileOut struct {
	Path      string            `json:"path"`
	Hashes    map[string]string `json:"hashes"`
	Env       map[string]string `json:"env,omitempty"`
	Downloads []string          `json:"downloads"`
	FileSize  int64             `json:"fileSize"`
}

// envForSide maps a build-content side to the mrpack per-file env block.
func envForSide(side string) map[string]string {
	switch side {
	case models.SideClient:
		return map[string]string{"client": "required", "server": "unsupported"}
	case models.SideServer:
		return map[string]string{"client": "unsupported", "server": "required"}
	default:
		return map[string]string{"client": "required", "server": "required"}
	}
}

// isMrpackFilesEntry reports whether an entry can be a clean files[] reference:
// Modrinth-linked, carrying both hashes, with a Modrinth CDN download URL.
// Everything else is embedded under overrides/ instead.
//
// One predicate rather than the same four-term condition written out in both
// buildMrpackIndex and writeMrpackZip: the two decide the SAME question about
// the same entry, and an entry that both skip is an entry that silently leaves
// the pack.
func isMrpackFilesEntry(e models.BuildContentEntry) bool {
	return e.Linked && e.SHA1 != "" && e.SHA512 != "" && modrinthCDNURL(e) != ""
}

// buildMrpackIndex builds modrinth.index.json. Modrinth-linked content goes in
// files[]; everything else is embedded under overrides/ (written separately by
// writeMrpackZip).
//
// files[].path is a path the LAUNCHER writes to, so a traversal-bearing
// TargetPath here is the manifest's version of a zip slip - the same defect
// renderServerPack's streamModrinthContent already refuses on this exact field.
// This was a reader of it without the check. It reaches the DB unsanitized from exactly one place:
// addModrinthVersion builds it from the filename the MODRINTH API reports,
// which is third-party text. Our own node resolves every mrpack entry through
// resolveExtractPath and would refuse it; a third-party launcher is not ours to
// assume anything about, and an exported .mrpack is a file that leaves here.
func buildMrpackIndex(pack *models.Pack, build *models.PackBuild, content []models.BuildContentEntry) (mrpackIndexOut, error) {
	files := make([]mrpackFileOut, 0, len(content))
	seen := packOutputPaths{}
	for _, e := range content {
		if !isMrpackFilesEntry(e) {
			// Non-linked content is embedded via overrides/ in writeMrpackZip.
			continue
		}
		if e.TargetPath == "" || modpack.IsUnsafeEntryPath(e.TargetPath) {
			return mrpackIndexOut{}, fmt.Errorf("modrinth content %q has an invalid target path", e.ModSlug)
		}
		if err := seen.addForSide(e.TargetPath, e.Side); err != nil {
			return mrpackIndexOut{}, err
		}
		files = append(files, mrpackFileOut{
			Path:      e.TargetPath,
			Hashes:    map[string]string{"sha1": e.SHA1, "sha512": e.SHA512},
			Env:       envForSide(e.Side),
			Downloads: []string{modrinthCDNURL(e)},
			FileSize:  e.Filesize,
		})
	}

	deps := map[string]string{"minecraft": build.Minecraft}
	switch strings.ToLower(build.Loader) {
	case "fabric":
		deps["fabric-loader"] = build.LoaderVersion
	case "quilt":
		deps["quilt-loader"] = build.LoaderVersion
	case "forge":
		deps["forge"] = build.LoaderVersion
	case "neoforge":
		deps["neoforge"] = build.LoaderVersion
	}

	summary := pack.Summary
	if build.Changelog != "" {
		summary = strings.TrimSpace(pack.Summary + "\n\n" + build.Changelog)
	}
	name := pack.InternalName
	return mrpackIndexOut{
		FormatVersion: 1,
		Game:          "minecraft",
		VersionID:     build.VersionString,
		Name:          name,
		Summary:       summary,
		Files:         files,
		Dependencies:  deps,
	}, nil
}

// modrinthCDNURL returns the cdn.modrinth.com download URL for a linked entry,
// or "". It reads modrinth_download_url (set at add/replace time). An entry with
// no cdn URL falls to overrides/ (still installs, just embedded not referenced).
func modrinthCDNURL(e models.BuildContentEntry) string {
	if strings.HasPrefix(e.ModrinthDownloadURL, "https://cdn.modrinth.com/") {
		return e.ModrinthDownloadURL
	}
	return ""
}

// overrideEntriesFromStoredZip reads a content entry's stored content zip and
// writes its inner files directly into zw under overrides/. A content zip
// already holds the file at its .minecraft-relative path (e.g. mods/x.jar),
// so we prefix "overrides/". Skips content that has no storage_key (pure
// Modrinth reference).
//
// It used to be reachable from the public share route (BC2), since removed.
// total is a running total shared across every stored zip of the render;
// it is incremented and checked INSIDE this per-file loop, immediately after
// each file's io.LimitReader read, mirroring renderServerPack's accumulator
// placement. Writing straight into zw instead of returning a
// map[string][]byte means a bomb split across many small files within one
// stored zip fails the moment the aggregate crosses the cap, instead of
// only being caught after the whole entry was already buffered in RAM.
func (h *PacksHandler) overrideEntriesFromStoredZip(ctx context.Context, zw *zip.Writer, prov modpack.ModpackStorageProvider, e models.BuildContentEntry, total *int64, seen packOutputPaths) error {
	if e.StorageKey == "" {
		return nil
	}
	raw, err := prov.Get(ctx, e.StorageKey)
	if err != nil {
		return fmt.Errorf("override read %s: %w", e.StorageKey, err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fmt.Errorf("override unzip %s: %w", e.StorageKey, err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > maxServerPackEntryBytes {
			return fmt.Errorf("override %q entry %q exceeds the size cap", e.StorageKey, f.Name)
		}
		if err := seen.addForSide(f.Name, e.Side); err != nil {
			return err
		}
		prefix := "overrides/"
		if e.Side == models.SideClient {
			prefix = "client-overrides/"
		}
		if e.Side == models.SideServer {
			prefix = "server-overrides/"
		}
		ew, err := zw.CreateHeader(&zip.FileHeader{Name: prefix + f.Name, Method: zip.Deflate, Modified: time.Now()})
		if err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		// Streamed into the output, not read into its own buffer first: an
		// entry may be up to maxServerPackEntryBytes, and holding it beside the
		// stored zip and the pack being built tripled what one render held.
		// The caps are counted as the bytes go by.
		budget := int64(maxServerPackEntryBytes)
		if left := int64(maxServerPackTotalBytes) - *total; left < budget {
			budget = left
		}
		n, err := io.Copy(ew, io.LimitReader(rc, budget+1))
		rc.Close()
		if err != nil {
			return err
		}
		*total += n
		if n > maxServerPackEntryBytes {
			return fmt.Errorf("override %q entry %q exceeds the size cap", e.StorageKey, f.Name)
		}
		if *total > maxServerPackTotalBytes {
			return fmt.Errorf("mrpack overrides exceed the total size cap")
		}
	}
	return nil
}

// writeMrpackZip writes modrinth.index.json + all overrides into zw.
func (h *PacksHandler) writeMrpackZip(ctx context.Context, zw *zip.Writer, pack *models.Pack, build *models.PackBuild, content []models.BuildContentEntry, prov modpack.ModpackStorageProvider) error {
	idx, err := buildMrpackIndex(pack, build, content)
	if err != nil {
		return err
	}
	indexBytes, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	iw, err := zw.CreateHeader(&zip.FileHeader{Name: "modrinth.index.json", Method: zip.Deflate, Modified: time.Now()})
	if err != nil {
		return err
	}
	if _, err := iw.Write(indexBytes); err != nil {
		return err
	}

	// Embed non-linked content under overrides/. total bounds the assembled
	// pack across all entries and all stored zips (BC2), mirroring
	// renderServerPack's running cap; overrideEntriesFromStoredZip checks it
	// incrementally per file instead of after fully materializing an entry.
	var total int64
	seen := packOutputPaths{}
	for _, file := range idx.Files {
		side := models.SideBoth
		if file.Env["client"] == "unsupported" {
			side = models.SideServer
		}
		if file.Env["server"] == "unsupported" {
			side = models.SideClient
		}
		if err := seen.addForSide(file.Path, side); err != nil {
			return err
		}
	}
	for _, e := range content {
		if isMrpackFilesEntry(e) {
			continue // already a files[] reference
		}
		if prov == nil {
			return fmt.Errorf("the modpack storage holding %s is not available (Settings -> Modpacks)", e.TargetPath)
		}
		if err := h.overrideEntriesFromStoredZip(ctx, zw, prov, e, &total, seen); err != nil {
			return err
		}
	}
	return nil
}

// mrpackRenders bounds how many .mrpack renders run at once in this Core. One
// render holds a stored override zip and the pack it builds in memory - up to
// gigabytes under the size caps - and nothing bounded how many ran together:
// an author's export or an install could be fired in parallel
// until Core ran out of memory, for every tenant at once.
//
// ponytail: a fixed in-process limit; stream the pack to storage instead of
// buffering it if renders ever have to run wider.
var mrpackRenders = make(chan struct{}, 2)

// renderMrpack returns the full .mrpack bytes for a build.
func (h *PacksHandler) renderMrpack(ctx context.Context, pack *models.Pack, build *models.PackBuild, content []models.BuildContentEntry) ([]byte, error) {
	select {
	case mrpackRenders <- struct{}{}:
		defer func() { <-mrpackRenders }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// A pack of Modrinth references only needs no storage; any other fails on
	// the first entry it would have to leave out.
	prov, err := h.d.CoreStorage.BuildModpackProvider()
	if err != nil {
		log.Printf("packs: modpack storage for the .mrpack of build %d: %v", build.ID, err)
		prov = nil
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := h.writeMrpackZip(ctx, zw, pack, build, content, prov); err != nil {
		zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mrpackStorageKey is the storage key for a build's rendered .mrpack.
//
// The directory segment is opaque on purpose: the Node fetches this object over
// /mirror/, which is anonymous by necessity (see ModpackMirror). The mirror now
// also demands an expiring signature, and the opaque path stays as a second
// fence: it must not be derivable from something the platform publishes.
//
// It used to be modpacks/<ownerID>/<internalSlug>/<version>/, and the owner id
// was printed in plain sight by the Solder API that existed then. One public
// pack therefore handed out a segment the layout treated as secret, leaving only
// the internal slug between an anonymous caller and every OTHER pack of that
// account. Solder is gone; the HMAC stays, because an owner id is not a secret
// anywhere else either (services.SystemEvents refuses to broadcast one for the
// same reason).
//
// Derived rather than random so the key stays stable per (owner, pack, build):
// re-rendering a draft install overwrites its object instead of leaving a new
// one behind on every install. CLUSTER_SECRET cannot be empty (LoadConfig
// refuses to boot on the default or an unset value), so the segment always has a
// real key behind it. Rotating that secret moves the derived path: a PUBLISHED
// build is unaffected because its key is stored on the build row, and an
// unpublished one is re-rendered under the new path, orphaning the old object.
func (h *PacksHandler) mrpackStorageKey(pack *models.Pack, build *models.PackBuild) string {
	return h.d.CoreStorage.MrpackStorageKey(pack, build)
}

// persistMrpackForBuild renders + (for beta/release) persists the mrpack to
// storage and freezes the build. Drafts are rendered fresh, never persisted.
func (h *PacksHandler) persistMrpackForBuild(ctx context.Context, pack *models.Pack, build *models.PackBuild, content []models.BuildContentEntry) ([]byte, error) {
	data, err := h.renderMrpack(ctx, pack, build, content)
	if err != nil {
		return nil, err
	}
	if build.Channel == models.ChannelDraft {
		return data, nil
	}
	prov, err := h.d.CoreStorage.BuildModpackProvider()
	if err != nil {
		return nil, fmt.Errorf("modpack storage misconfigured: %w", err)
	}
	if prov == nil {
		return nil, fmt.Errorf("no modpack storage configured (Settings -> Modpacks)")
	}
	key := h.mrpackStorageKey(pack, build)
	if err := prov.Put(ctx, key, data); err != nil {
		return nil, fmt.Errorf("mrpack storage put: %w", err)
	}
	sum := sha256.Sum256(data)
	build.MrpackStorageKey = key
	build.MrpackSHA256 = hex.EncodeToString(sum[:])
	build.Frozen = true
	if err := h.d.Store.UpdatePackBuild(build); err != nil {
		return nil, fmt.Errorf("mrpack persisted but stamp failed: %w", err)
	}
	return data, nil
}

// EnsureInstallMrpack returns the storage key of a mrpack the Node can download
// for a server install. If the build is already published (MrpackStorageKey set)
// it reuses that. Otherwise it renders the build's mrpack on the fly and stores it
// under the deterministic key WITHOUT mutating the build record or freezing it —
// so draft builds stay installable and editable (owner decision, Phase 5).
func (h *PacksHandler) EnsureInstallMrpack(ctx context.Context, pack *models.Pack, build *models.PackBuild) (string, error) {
	if build.MrpackStorageKey != "" {
		return build.MrpackStorageKey, nil
	}
	content, err := h.d.Store.ListBuildContent(build.ID)
	if err != nil {
		return "", err
	}
	return h.storeDraftMrpack(ctx, pack, build, content)
}

// InstallMrpackURL is the URL a node downloads a build's .mrpack from for a
// server install.
//
// A build published on Modrinth is handed out as Modrinth's own file on
// cdn.modrinth.com, a host every node already allows: the archive then comes
// from where its author published it, not from a copy here. When Modrinth does
// not answer for it (a private project is invisible without a token, or
// Modrinth is down), the install falls back to Core's own render behind a
// signed, expiring mirror URL on Core's public host - the only form an older
// node accepts besides the allowlist, which checks the host and nothing else.
func (h *PacksHandler) InstallMrpackURL(ctx context.Context, pack *models.Pack, build *models.PackBuild) (string, error) {
	if u := publishedMrpackURL(ctx, pack, build); u != "" {
		return u, nil
	}
	key, err := h.EnsureInstallMrpack(ctx, pack, build)
	if err != nil {
		return "", err
	}
	base, err := corestorage.ModpackMirrorBase(h.d.Store.GetSetting)
	if err != nil {
		return "", err
	}
	return corestorage.SignedModpackMirrorURL(base, h.d.ClusterSecret, key, time.Now()), nil
}

// fetchPublishedVersion is a var so a test can stand in for Modrinth.
var fetchPublishedVersion = services.FetchModrinthVersionPaced

// publishedMrpackURL is the cdn.modrinth.com URL of a published build's .mrpack,
// or "" when there is none to use.
func publishedMrpackURL(ctx context.Context, pack *models.Pack, build *models.PackBuild) string {
	if !build.ModrinthPublished || build.ModrinthVersionID == "" {
		return ""
	}
	// Bounded: this sits in the install request, and the fallback is fine.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := fetchPublishedVersion(ctx, build.ModrinthVersionID)
	if err != nil || v == nil || pack.ModrinthProjectID != "" && v.ProjectID != pack.ModrinthProjectID {
		return ""
	}
	pv := services.ModrinthProjectVersion{Files: v.Files}
	if f := pv.PrimaryMrpack(); f != nil && strings.HasPrefix(f.URL, "https://cdn.modrinth.com/") {
		return f.URL
	}
	return ""
}

// storeDraftMrpack renders an unpublished build's mrpack from content and stores
// it under the build's deterministic key.
func (h *PacksHandler) storeDraftMrpack(ctx context.Context, pack *models.Pack, build *models.PackBuild, content []models.BuildContentEntry) (string, error) {
	data, err := h.renderMrpack(ctx, pack, build, content)
	if err != nil {
		return "", err
	}
	prov, err := h.d.CoreStorage.BuildModpackProvider()
	if err != nil {
		return "", err
	}
	if prov == nil {
		return "", fmt.Errorf("modpack storage not configured")
	}
	key := h.mrpackStorageKey(pack, build)
	if err := prov.Put(ctx, key, data); err != nil {
		return "", err
	}
	return key, nil
}

// ExportMrpack downloads a build: .mrpack by default, or server content ZIP with ?kind=server.
//
// The server ZIP embeds every server-side Modrinth jar, so it is a copy of
// third-party files: only the pack's owner and team members who may edit it
// get one (packEdit has no admin shortcut and no lapsed-token read). The
// .mrpack only references Modrinth files and keeps read access.
func (h *PacksHandler) ExportMrpack(w http.ResponseWriter, r *http.Request) {
	packID, _ := strconv.Atoi(mux.Vars(r)["id"])
	kind := r.URL.Query().Get("kind")
	need := packRead
	if kind == "server" {
		need = packEdit
	}
	p, ok := h.packAccess(r, packID, need)
	if !ok {
		httpx.SendJSONError(w, "Forbidden", http.StatusForbidden)
		return
	}
	buildID, _ := strconv.Atoi(mux.Vars(r)["buildId"])
	build, err := h.d.Store.GetPackBuild(buildID)
	if err != nil || build == nil || build.PackID != packID {
		httpx.SendJSONError(w, "Build not found", http.StatusNotFound)
		return
	}
	content, err := h.d.Store.ListBuildContent(buildID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load content", http.StatusInternalServerError)
		return
	}
	switch kind {
	case "server":
		h.exportServerPack(w, r, p, build, content)
		return
	case "", "client":
	default:
		httpx.SendJSONError(w, "Unknown download kind", http.StatusBadRequest)
		return
	}
	data, err := h.renderMrpack(r.Context(), p, build, content)
	if err != nil {
		httpx.SendJSONError(w, "Failed to build .mrpack: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-modrinth-modpack+zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", p.InternalSlug+"-"+build.VersionString+".mrpack"))
	_, _ = w.Write(data)
}
