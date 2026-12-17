package store

import (
	"context"
	"dylaris-core/models"
	"time"
)

// SFTPAccess is one CANDIDATE (user, server) pair returned by
// GetSFTPAccessByNode: someone the grant tables connect to a server on that
// node. It is not an authorization decision - the caller resolves it.
//
// IsOwner marks the rows that cannot fail that resolution, because the
// resolver's own short-circuit is keyed on exactly this. Every other row has to
// be resolved before its credentials are published: an invite carries a server
// role and capability overrides, and without checking them an invite with no
// capabilities at all opened a full read/write SFTP session.
type SFTPAccess struct {
	ServerUUID string
	ServerName string
	ServerID   int
	UserID     string
	Username   string
	IsOwner    bool
}

// Store defines all database operations of the Core
type Store interface {
	// --- Users ---
	GetUserByUsername(username string) (*models.User, error)
	GetUserByID(id string) (*models.User, error)
	CreateUser(user *models.User) error
	UsernameTaken(username, excludeUserID string) (bool, error)
	ListUsernameCaseCollisions() ([][]string, error)
	SetUserMinecraftUsername(userID, mc string) error
	UpdateUserPassword(id string, hashedPassword string) error
	// ResetPasswordWithToken sets the password only if the reset token is still
	// on the row and unexpired, spending it in the same write.
	ResetPasswordWithToken(userID, token, hashedPassword string) (bool, error)
	DeleteUser(id string) error
	ListUsers() ([]models.User, error)
	CountUsers() (int, error)

	// --- 2FA (TOTP + Backup Codes) ---
	SetUserTOTP(id string, secret string, backupCodesJSON string, enabled bool) error
	// SetUserTOTPBackupCodes replaces the hashed backup codes of a user with
	// 2FA on, without touching the secret.
	SetUserTOTPBackupCodes(id, backupCodesJSON string) error
	DisableUserTOTP(id string) error
	ConsumeTOTPBackupCode(id, readJSON, remainingJSON string) (bool, error)
	BumpSessionEpoch(id string) (int, error)

	// --- Nodes ---
	GetNodeByID(id int) (*models.Node, error)
	GetNodeByToken(token string) (*models.Node, error)
	GetNodeByName(name string) (*models.Node, error)
	ListNodes() ([]models.Node, error)
	ListNodesByOwner(ownerID string) ([]models.Node, error)
	CreateNode(node *models.Node) error
	DeleteNode(id int) error
	SetNodeStatus(id int, status string) error
	SetNodeTags(id int, tags string) error
	SetNodeName(id int, name string) error
	SetNodeAddress(id int, address string) error
	SetNodeIPs(id int, publicIP string, privateIPs []string, kinds map[string]string) error
	UpdateNodeCpusetCpus(id int, cpusetCpus string) error
	SetNodeOwner(id int, ownerID *string) error
	GetNodeSecretEnc(id int) (string, error)
	SetNodeSecretEnc(id int, enc string) error
	SetNodeSecretEncIfUnchanged(id int, prev, next string) (bool, error)
	// RejectNodePublicKey moves the node's login key aside and reports whether
	// the row is a key node (holds or has held a key). See PostgresStore.
	RejectNodePublicKey(id int) (keyNode bool, err error)
	// ResetNodeLogin moves the key aside and clears the secret in one statement:
	// Reset pairing's write. See PostgresStore.
	ResetNodeLogin(id int) error

	// Outgoing mail templates. A missing row means the built-in wording.
	ListMailTemplates() ([]models.MailTemplate, error)
	GetMailTemplate(key string) (*models.MailTemplate, error)
	UpsertMailTemplate(t *models.MailTemplate) error
	DeleteMailTemplate(key string) error
	SetNodeDisplayName(id int, name string) error
	// --- BYON node enrollment ---
	CreateNodeEnrollToken(userID, plaintext, label string, expiresAt *time.Time, warpKeyNodeID string) error
	// CreatePlatformNodeEnrollToken: an External node's token, whose machine is
	// born unowned. Only the admin External node mint calls it.
	CreatePlatformNodeEnrollToken(minterID, plaintext, label string, expiresAt *time.Time, warpKeyNodeID string) error
	ResolveNodeEnrollToken(plaintext string) (userID string, platform bool, ok bool, err error)
	// NodeEnrollTokenLabel is the label a token was minted under, "" if unknown.
	NodeEnrollTokenLabel(plaintext string) (string, error)
	ConsumeNodeEnrollToken(plaintext string) (userID string, recoversNodeToken string, ok bool, err error)
	ListNodeEnrollTokens(userID string) ([]NodeEnrollToken, error)
	CountPendingNodeEnrollTokens(userID string) (int, error)
	DeleteNodeEnrollToken(id, userID string) (bool, error)
	// NO recovery-token methods here on purpose. Minting one and redeeming it
	// were the two halves of NODE_RECOVERY_TOKEN, and re-admission is decided in
	// the panel now - see ApproveNodeJoinAttempt. The methods still exist on
	// PostgresStore because real databases still hold rows with
	// recovers_node_token set, and ResolveNodeEnrollToken must keep refusing to
	// redeem those as ordinary enroll tokens. Off the interface so no handler
	// can reach them and re-grow the old flow.
	// --- P0b-5 node admission ---
	ConsumeOneShotJoin() (won bool, err error)
	AddAdmissionCIDR(cidr, label string) error
	ListAdmissionCIDRs() ([]AdmissionCIDR, error)
	DeleteAdmissionCIDR(id string) error
	// --- BYON traffic metering ---
	TenantServerOwners() (map[string]string, error)
	TenantBackupBytes() (map[string]int64, error)
	AddTrafficUsage(userID string, period time.Time, edgeBytes, relayBytes int64) error
	// Per-region breakdown of the same edge bytes. A breakdown, never a second
	// source of truth - see AddTrafficUsageRegion.
	AddTrafficUsageRegion(userID string, period time.Time, region, kind, product string, bytes int64) error
	GetTrafficUsageRegions(userID string, period time.Time) ([]RegionUsage, error)
	// The voice SUBSET of the same row; the bytes also go through
	// AddTrafficUsageRegion.
	AddTrafficUsageRegionVoice(userID string, period time.Time, region, kind, product string, bytes int64) error
	// AddTrafficTick is the three above for one tenant's tick, in one
	// transaction: what overage bills (the region cells) and the total cannot
	// drift apart by a write that failed half way.
	// RotateVoiceUplinkKey: nil, nil when the server has no voice port.
	RotateVoiceUplinkKey(serverID int, key []byte) (*VoicePort, error)
	GetUserDataBillingEnabled(userID string) (bool, error)
	SetUserDataBillingEnabled(userID string, v bool) error
	// seen are the aggregator's markers for exactly these bytes. They commit
	// with the usage, so a tick is never billed without being marked billed.
	AddTrafficTick(userID string, period time.Time, edgeBytes, relayBytes int64, cells []TrafficTickCell, seen []TrafficSeen) error
	// The aggregator's markers: every row (one read per tick), one upsert
	// outside a tick, and the cleanup of markers nothing has moved since.
	LoadTrafficSeen() (map[string]int64, error)
	SetTrafficSeen(key string, val int64) error
	PruneTrafficSeen(olderThan time.Time) (int64, error)
	AddVoiceUsage(serverID int, period time.Time, region string, rx, tx int64) error
	ListVoiceUsage(period time.Time) ([]VoiceUsageRow, error)
	SetTrafficBackupBytes(userID string, period time.Time, backupBytes int64) error
	GetTrafficUsage(userID string, period time.Time) (*TrafficUsage, error)
	StartTrafficGrace(userID string, period time.Time) (started bool, err error)
	EndTrafficGrace(userID string, period time.Time) (ended bool, err error)
	ListTrafficUsage(period time.Time) ([]TrafficUsage, error)
	// --- BYON billing lifecycle ---
	GetUserBilling(userID string) (*UserBilling, error)
	SetUserBillingStatus(userID, status string, graceUntil, suspendedAt *time.Time) error
	SetUserBillingAdminHold(userID string, hold bool) error
	SetUserBillingStatusIf(userID, status string, graceUntil, suspendedAt *time.Time, from []string) (bool, error)
	PlaceAdminHold(userID string, at time.Time) error
	LiftAdminHold(userID string) (string, error)
	MarkNodeLinksOff(userID string) (bool, error)
	ClearNodeLinksOff(userID string) error
	SetUserBillingOverrides(userID, gracePeriod, r2Retention, nodeRetention string, r2QuotaGB *int64) error
	// SetUserManualEntitlement grants or revokes an admin entitlement
	// ("byon" | "route_only" | "both", empty = revoke) with an expiry.
	SetUserManualEntitlement(userID, kind string, expiresAt *time.Time, grantedBy string) error
	SetUserManualEntitlementKind(userID, kind string, expiresAt *time.Time, grantedBy string) error
	ListUserBillingByStatus(status string) ([]UserBilling, error)
	ListUserBilling() ([]UserBilling, error)
	SetUserOverLimitSince(userID string, at *time.Time) error
	ListServersByOwner(ownerID string) ([]models.Server, error)
	ListBackupRunsByOwner(ownerID string) ([]BackupRunRef, error)
	// BackupBytesByOwner is what the tenant stores ON OURS, which is what the
	// quota is about. Archives on a bucket they connected themselves are
	// counted separately, because we do not pay for those.
	BackupBytesByOwner(ownerID string) (int64, error)
	BackupBytesByOwnerOnOwnStorage(ownerID string) (int64, error)
	// --- BYON plans + limits ---
	ListPlans() ([]Plan, error)
	GetPlan(id int) (*Plan, error)
	GetDefaultPlan() (*Plan, error)
	CreatePlan(p Plan) (int, error)
	UpdatePlan(p Plan) error
	DeletePlan(id int) error
	GetUserPlanID(userID string) (*int, error)
	SetUserPlan(userID string, planID *int) error
	SetUserLimitOverrides(userID string, adminNodes, adminLinks string, trafficEdge, trafficRelay, trafficCombined *int64) error
	MoveOperatorLimitsToAdminLayer() error
	SetUserPurchasedEntitlement(userID string, maxNodes *int64, setNodes bool, maxLinks *int64, setLinks bool) error
	SetUserTrafficBilling(userID string, ceilingGB int64, enabled bool) error
	CountNodesByOwner(ownerID string) (int, error)
	CountLinkKitsByOwner(ownerID string) (int, error)
	CountNodeWarpKeysByOwner(ownerID string) (int, error)
	SetNodeLastSeen(id int) error
	SetNodePlacement(id int, cpuRatio, ramRatio float64) error
	// SetNodeRAMPadding / SetServerRAMPadding write a RAM padding override;
	// nil clears it so the level inherits (see models.EffectiveRAMPaddingMB).
	SetNodeRAMPadding(id int, mb *int) error
	SetServerRAMPadding(id int, mb *int) error
	// Memory guard (see services/memory_guard.go).
	SetServerMemoryGuardAction(id int, action string) error
	SetServerLastCrash(id int, reason string, at time.Time) error
	UpdateNodeCapacity(id int, totalCPU float64, totalRAMMB int64) error
	SetNodeRegion(id int, region string) error
	SumAllocatedByNode(nodeID int) (totalRAMMB int64, totalCPU float64, err error)
	// ServerDiskLimitsByNode returns uuid -> disk limit in MB for every server
	// on the node, including servers whose limit is 0 (unlimited). Used to sum
	// how much disk a storage path has already PROMISED, which free space alone
	// cannot show.
	ServerDiskLimitsByNode(nodeID int) (map[string]int64, error)
	CountServersByNode(nodeID int) (int, error)
	CountServersPerNode() (map[int]int, error)
	ListServersByNode(nodeID int) ([]models.Server, error)
	// ListServerPinningByNode is every server on the node with id, pinning
	// mode and cpuset only.
	ListServerPinningByNode(nodeID int) ([]models.Server, error)
	DeleteServersByNode(nodeID int) error
	// DeleteStaleOfflineNodes returns the tokens of the rows it deleted.
	DeleteStaleOfflineNodes(offlineSince time.Time) ([]string, error)

	// --- Servers ---
	CreateServer(srv *models.Server) (int64, error)
	ListServers(filterByUser string) ([]models.Server, error)
	GetServerByID(id int) (*models.Server, error)
	GetServerByUUID(uuid string) (*models.Server, error)
	DeleteServer(id int) error
	UpdateServerStatus(id int, status string) error
	UpdateServerDesiredState(id int, desiredState string) error
	UpdateServerSetup(id int, image, command, activeSubServer, extraJvmFlags, installerType, minecraftVersion, buildNumber string) error
	// UpdateServerLoaderMetadata persists ONLY installer_type/minecraft_version/
	// build_number - the "declare metadata" path for an imported server. Unlike
	// UpdateServerSetup it never touches game_image/start_command/
	// active_sub_server/extra_jvm_flags and the caller never dispatches an
	// install/reinstall command, so this cannot trigger a reinstall.
	UpdateServerLoaderMetadata(id int, installerType, minecraftVersion, buildNumber string) error
	UpdateServerActiveSubServer(id int, subServer string) error
	// AdoptServerActiveSubServer sets active_sub_server to `to` and the loader
	// columns only while active_sub_server is still `from`, and reports
	// whether it did: a switch or setup written since must win. It also needs
	// `to`'s install record, so a sub-server being deleted is never adopted.
	AdoptServerActiveSubServer(id int, from, to, installerType, minecraftVersion, buildNumber string) (bool, error)
	UpdateServerName(id int, name string) error
	UpdateServerResources(id int, ram int, cpuLimit float64, diskLimit int64) error
	UpdateServerCPUPinning(id int, mode, cpuset string) error
	ListServerCpusetsByNode(nodeID int) (map[int]string, error)
	ResetServerCPUPinningByNode(nodeID int) (int64, error)
	UpdateServerPorts(id int, hostPort, containerPort int) error
	GetUsedHostPortsOnNode(nodeID int) ([]int, error)
	GetAllActiveServers() ([]models.Server, error)
	CountServersByOwner(ownerID string) (int, error)
	UpdateServerProxyID(id int, proxyID *int) error
	UpdateServerOwner(id int, ownerID *string) error
	SetServerAutoMove(id int, enabled bool) error
	// SetServerProxyProtocol flips the per-server real-IP (PROXY v2) switch.
	SetServerProxyProtocol(id int, enabled bool) error
	// Voice chat port per server and region. See AllocateVoicePort.
	AllocateVoicePort(p VoicePort, min, max int) (VoicePort, error)
	GetVoicePort(serverID int) (*VoicePort, error)
	UpdateVoicePortMod(serverID int, region string, port int, mod string, internalPort int, host string) (bool, error)
	DeleteVoicePort(serverID int) error
	ListVoicePorts() ([]VoicePort, error)
	// White-label voice name of a voice row (phase 71). FallBack* moves only
	// an active row that still holds host; changed=false: nothing matched.
	SetVoicePublicHost(serverID int, host, state string) error
	FallBackVoicePublicHost(serverID int, host string) (changed bool, err error)
	SetLinkRouteVoicePublicHost(domain, host, state string) error
	FallBackLinkRouteVoicePublicHost(domain, host string) (changed bool, err error)
	// Voice chat port per route-only domain, same pool. See AllocateLinkRouteVoice.
	AllocateLinkRouteVoice(domain, region, host string, targetPort int, key []byte, min, max int) (LinkRouteVoice, error)
	GetLinkRouteVoice(domain string) (*LinkRouteVoice, error)
	DeleteLinkRouteVoice(domain string) (bool, error)
	ListLinkRouteVoice() ([]LinkRouteVoice, error)
	// Voice chat permission per scope (server:, user:, role:). nil = no row.
	GetVoicePermission(scope string) (*bool, error)
	SetVoicePermission(scope string, allowed bool) error
	DeleteVoicePermission(scope string) error
	ListVoicePermissions() ([]VoicePermission, error)
	// Real player IP mode per server (proxy_protocol_mode.go).
	// Per-server Floodgate keys (postgres_bedrock.go).
	EnableBedrock(serverID int, key []byte) error
	// SetBedrockKey replaces the key (remote mode); changed=false: same bytes.
	SetBedrockKey(serverID int, key []byte) (changed bool, err error)
	GetBedrockKey(serverID int) ([]byte, bool, error)
	DisableBedrock(serverID int) error
	ListBedrockServers() ([]BedrockServer, error)
	ListBedrockServerRefs() ([]BedrockServerRef, error)

	// Local state of the remote gateway provider (store/remote_gateway.go).
	GetRemoteKit(nodeID uint) (*RemoteKit, error) // nil, nil when absent
	SaveRemoteKit(k RemoteKit) error
	InsertRemoteKit(k RemoteKit) (inserted bool, err error) // false: the node already has a kit
	DeleteRemoteKit(nodeID uint) error
	ListRemoteKits() ([]RemoteKit, error)
	SetRemoteKitRetireAt(nodeID uint, linkID string, at time.Time) error
	UpsertRemoteRoute(r RemoteRoute) error
	// ClaimRemoteRoute inserts r unless its domain has a row; claimed=false
	// returns the row that holds it.
	ClaimRemoteRoute(r RemoteRoute) (claimed bool, existing *RemoteRoute, err error)
	DeleteRemoteRoute(domain string) error
	// Voice and edition of a remote route; found=false: no row. A second
	// address of the same server is ErrRemoteVoiceTaken / ErrRemoteBedrockTaken.
	SetRemoteRouteVoice(domain string, port *int, mod, host string) (found bool, err error)
	SetRemoteRouteVoicePublicHost(domain, host string) (found bool, err error)
	SetRemoteRouteEdition(domain, edition string) (found bool, err error)
	TouchRemoteRoute(domain string) error
	ListRemoteRoutesByServer(serverUUID string) ([]RemoteRoute, error)
	ListRemoteRoutes() ([]RemoteRoute, error)
	EnqueueOutbox(op, domain string, payload any) error
	HasOpenOutbox(domain, op string) (bool, error) // op "" = any op
	OpenOutboxDomains(op string) (map[string]bool, error)
	ClaimDueOutbox(now time.Time, limit int) ([]OutboxItem, error)
	FinishOutbox(id int64) error
	FailOutbox(id int64, lastError string, next time.Time) error
	CountOpenOutbox() (open int, oldest time.Time, err error)
	ListRefusedOutbox(limit int) ([]OutboxItem, error)  // open route changes the provider refused, newest first
	GetRemoteRoute(domain string) (*RemoteRoute, error) // nil, nil when absent
	OldestOpenOutboxID(domain string) (int64, error)    // 0 when none is open
	DeferOutbox(id int64, next time.Time) error         // reschedule without counting an attempt
	PurgeDoneOutbox(olderThan time.Time) (int64, error)
	AddBedrockUsage(serverID int, period time.Time, region string, rx, tx int64) error
	ListBedrockUsage(period time.Time) ([]BedrockUsageRow, error)
	// Per-route Java/Bedrock editions (postgres_route_editions.go).
	SetRouteEdition(serverID int, domain string, java, bedrock bool) error
	SetRouteEditionOwn(serverID int, domain string, java bool, target string, key []byte) error // Mode B
	DeleteRouteEdition(domain string) error
	ListRouteEditions(serverID int) ([]RouteEdition, error)
	// Which server holds a managed route (postgres_managed_route_claims.go).
	RecordManagedRoutes(routes []ManagedRouteSeen) error
	GetManagedRouteClaim(domain string) (*ManagedRouteClaim, error) // nil, nil when absent
	DeleteManagedRouteClaim(domain string) error
	// The same for route-only addresses, each with its own Floodgate key
	// (postgres_link_route_editions.go).
	SetLinkRouteEdition(domain string, java, bedrock bool, key []byte) error
	SetLinkRouteEditionOwn(domain string, java bool, target string, key []byte) error
	GetLinkRouteEdition(domain string) (*LinkRouteEdition, error)
	ListLinkRouteEditions() ([]LinkRouteEdition, error)
	// Templates and their shares (postgres_templates.go).
	CreateTemplate(t *models.Template) error
	GetTemplate(id int) (*models.Template, error)
	UpdateTemplate(t *models.Template) error
	DeleteTemplate(id int) error
	ListTemplatesVisibleTo(userID string, includeAdmin, includePlatform bool) ([]models.Template, error)
	CountTemplatesByOwner(ownerID string) (int, error)
	CountTemplatesOnStorageConnection(connID int) (int, error)
	ListTemplateStorageConnectionIDs() ([]int, error)
	TemplateExists(id int) (bool, error)
	SetTemplateSize(id int, size int64) error
	ListTemplateIDsByOwner(ownerID string) ([]int, error)
	ListTemplateShares(id int) ([]models.TemplateShare, error)
	UpsertTemplateShare(id int, userID, level string) error
	DeleteTemplateShare(id int, userID string) error
	UpsertOwnerShare(ownerID, userID, level string) error
	DeleteOwnerShare(ownerID, userID string) error
	ListOwnerShares(ownerID string) ([]models.TemplateShare, error)
	TemplateShareLevel(templateID int, userID string) (string, error)
	// Modrinth references a template keeps instead of stored jars.
	ListTemplateModrinth(templateID int) ([]models.TemplateModrinthRef, error)
	UpsertTemplateModrinth(r *models.TemplateModrinthRef) error
	DeleteTemplateModrinth(templateID, id int) (bool, error)
	DeleteTemplateModrinthPath(templateID int, rel string) error
	GetServerProxyMode(id int) (string, error)
	SetServerProxyMode(id int, mode string) error
	ListProxyAutoServers() ([]ProxyAutoServer, error)
	// Extra ports per server in direct routing (server_ports.go).
	ListServerPorts(serverID int) ([]ServerPort, error)
	ListAllServerPorts(q string) ([]ServerPortRow, error)
	GetServerPort(id int) (*ServerPort, error)
	CreateServerPort(p ServerPort) (ServerPort, error)
	FreeServerPort(nodeID int, protocol string, min, max int, skip []int) (int, error)
	UpdateServerPortMeta(id int, name, note string) error
	UpdateServerPortPreset(id int, preset string, containerPort int) error
	MoveServerPort(id, nodeID, hostPort int) error
	DeleteServerPort(id int) error
	CountServerPortsByOwner(ownerID string) (int, error)
	ListServerIDsWithPorts() ([]int, error)
	GetPortPermission(scope string) (*bool, error)
	SetPortPermission(scope string, allowed bool) error
	DeletePortPermission(scope string) error
	ListPortPermissions() ([]PortPermission, error)
	GetPortLimit(scope string) (*PortLimit, error)
	SetPortLimit(scope string, max *int) error
	DeletePortLimit(scope string) error
	ListPortLimits() ([]PortLimit, error)
	GetNodeExtraPortRanges() (map[int]string, error)
	SetNodeExtraPortRange(nodeID int, r string) error
	GetNodeExtraPortsHosts() (map[int]string, error)
	SetNodeExtraPortsHost(nodeID int, host string) error
	// UpdateServerNode reassigns a server to a different node. Used by the
	// auto-move migration flow (later wave) to flip the FK after transport.
	UpdateServerNode(serverID int, newNodeID int) error
	// ResetAllAutoMove clears the auto_move opt-in on every server. Called when
	// gateway routing is switched off, since auto-move cannot run without it.
	ResetAllAutoMove() error

	// --- Server Invites ---
	CreateInvite(serverID int, userID, invitedBy string, permissions map[string]bool) error
	DeleteInvite(serverID int, userID string) error
	UpdateInvitePermissions(serverID int, userID string, permissions map[string]bool) error
	GetInvite(serverID int, userID string) (*models.ServerInvite, error)
	ListInvitesByServer(serverID int) ([]models.ServerInvite, error)
	CountInvitesPerServer() (map[int]int, error)
	// ListServersForUser answers "what may this account see". For an admin that
	// is the platform's own servers plus the ones they own or were invited to -
	// NOT servers on a customer's own node. Use ListAllServers when the answer
	// is not being shown to anybody.
	ListServersForUser(userID string, isAdmin bool) ([]models.Server, error)
	ListAllServers() ([]models.Server, error)

	// --- Refused node connections (panel-driven re-admission) ---
	RecordNodeJoinAttempt(a models.NodeJoinAttempt) error
	ListNodeJoinAttempts() ([]models.NodeJoinAttempt, error)
	ApproveNodeJoinAttempt(nodeToken, peerIP, presentedKey, approvedBy string) (bool, error)
	ApproveNodeJoinAttemptForKey(nodeToken, keyFingerprint, approvedBy string) (bool, error)
	GetNodeJoinAttempt(nodeToken string) (*models.NodeJoinAttempt, error)
	// ArmNodeJoinApproval is the roll-key half: the same admission, bound to the
	// address the node last authenticated from rather than to a refusal.
	ArmNodeJoinApproval(nodeToken, fromIP, approvedBy string) (bool, error)
	// GetNodePublicKeys returns the node's login key and the last one that was
	// rejected, both hex, empty for none.
	GetNodePublicKeys(id int) (key, rejected string, err error)
	ConsumeNodeJoinApproval(nodeToken, peerIP, keyFingerprint string, secretProved bool) (bool, error)
	GetNodeLastAuthPeerIP(id int) (string, error)
	DeleteNodeJoinAttempt(nodeToken string) error

	// --- Authz (permission-system foundation, phase 1; additive) ---
	// Read-side accessors the authz.Resolver depends on. Write-side CRUD
	// (create/update panel + server roles, reworked invites) lands in phases
	// 3-4. GetServerGrant/GetAccountGrant read the reworked server_invites
	// columns; the legacy GetInvite path stays intact for existing callers.
	GetPanelRole(id int) (*PanelRole, error)
	GetServerRole(id int) (*ServerRole, error)
	GetUserPanelAuthz(userID string) (*int, CapOverrides, error)
	ListUserPanelAssignments() ([]PanelAssignment, error)
	GetServerGrant(serverID int, userID string) (*ServerGrant, error)
	GetAccountGrant(ownerUserID, userID string) (*ServerGrant, error)

	// Write-side panel-role CRUD + per-user assignment (phase 2). Server-role
	// + reworked-invite writes land in phase 4. Capability validation against
	// the catalog happens in the handler (the store package must not import
	// authz - authz imports store).
	CreatePanelRole(name string, capabilities []string, createdBy *string) (int, error)
	ListPanelRoles() ([]PanelRole, error)
	UpdatePanelRole(id int, name string, capabilities []string) error
	DeletePanelRole(id int) error
	SetUserPanelRole(userID string, roleID *int) error
	SetUserPanelCapOverrides(userID string, ov CapOverrides) error

	// Write-side owner-scoped server-role CRUD (phase 3). Capability validation
	// against the catalog happens in the handler (the store must not import
	// authz). Update/Delete are owner-scoped so a user only touches their realm.
	CreateServerRole(ownerUserID, name string, capabilities []string) (int, error)
	ListServerRolesByOwner(ownerUserID string) ([]ServerRole, error)
	UpdateServerRole(id int, ownerUserID, name string, capabilities []string) error
	DeleteServerRole(id int, ownerUserID string) error

	// Write-side reworked-invite grant upsert/delete (phase 3). serverID nil =
	// account-wide grant (relies on the F6 partial unique index). Capability +
	// delegation-cap checks are the handler's job.
	UpsertServerGrant(serverID *int, userID, ownerUserID string, serverRoleID *int, overrides CapOverrides, inherit bool) error
	DeleteServerGrant(serverID *int, ownerUserID, userID string) error
	ListGrantsByOwner(ownerUserID string) ([]OwnerGrant, error)

	// --- Backups ---
	// ListBackupStorages returns the PLATFORM's own storages only. A tenant's
	// private bucket must never appear in an admin dropdown as a target for
	// somebody else's backups; ListBackupStoragesByOwner is the other half.
	ListBackupStorages() ([]models.BackupStorage, error)
	ListBackupStoragesByOwner(ownerID string) ([]models.BackupStorage, error)
	// ListAllBackupStorages is both halves. Only for checks on where data lives,
	// never for a list somebody picks a target from.
	ListAllBackupStorages() ([]models.BackupStorage, error)
	GetBackupStorage(id int) (*models.BackupStorage, error)
	GetDefaultBackupStorage() (*models.BackupStorage, error)
	// GetUserDefaultBackupStorage is the middle step of the resolution chain.
	// nil is not an error: it means "this tenant has not set one, ask the
	// platform".
	GetUserDefaultBackupStorage(ownerID string) (*models.BackupStorage, error)
	// GetUserStoragePrefs is the user's chosen target per feature; nil means
	// Dylaris storage (or, for backups, no choice recorded).
	GetUserStoragePrefs(userID string) (backups, templates *int, err error)
	// One column per setter (see postgres_storage_prefs.go). The backups one
	// also moves the owner's is_default flag, which a nil pref falls back to.
	SetUserBackupsStoragePref(userID string, id *int) error
	SetUserTemplatesStoragePref(userID string, id *int) error
	ClearUserBackupsStoragePrefIf(userID string, id int) error
	CreateBackupStorage(s *models.BackupStorage) (int, error)
	UpdateBackupStorage(s *models.BackupStorage) error
	DeleteBackupStorage(id int) error

	ListBackupJobs(serverID int) ([]models.BackupJob, error)
	GetBackupJob(id int) (*models.BackupJob, error)
	CreateBackupJob(j *models.BackupJob) (int, error)
	UpdateBackupJob(j *models.BackupJob) error
	DeleteBackupJob(id int) error
	// The archives a delete is about to make unnameable. backup_jobs.server_id
	// and backup_runs.job_id both cascade, and the run row is the only record of
	// an archive's storage key, so these are read BEFORE the rows go.
	ListBackupRunRefsForJob(jobID int) ([]BackupRunRef, error)
	ListBackupRunRefsForServers(serverIDs []int) ([]BackupRunRef, error)
	// Every archive key any backup row names, for the storage orphan scan.
	ListReferencedBackupKeys() (map[string]bool, error)
	ListDueBackupJobs(now time.Time) ([]models.BackupJob, error)
	// SetBackupJobScheduled records a dispatched slot of the job as it was
	// listed and moves next_run_at on, nil disarming it. An edit made since the
	// listing keeps its own next_run_at.
	SetBackupJobScheduled(listed *models.BackupJob, lastRun time.Time, next *time.Time) error
	// QueueBackupJob makes the job due at at, unless it is due earlier already.
	QueueBackupJob(jobID int, at time.Time) error
	// SetBackupJobRanByHand records a manual run. It arms a job that has no next
	// run yet and leaves a planned one where it is.
	SetBackupJobRanByHand(jobID int, lastRun time.Time, next *time.Time) error
	// SetBackupJobSkipped records a scheduled slot that did not run and moves
	// next_run_at on like SetBackupJobScheduled, leaving last_run_at alone.
	SetBackupJobSkipped(listed *models.BackupJob, at time.Time, reason string, next *time.Time) error
	BackupKeptByJob(serverID int) (map[int]BackupJobKept, error)

	ListBackupRuns(jobID int, limit int) ([]models.BackupRun, error)
	GetBackupRun(id int) (*models.BackupRun, error)
	CreateBackupRun(r *models.BackupRun) (int, error)
	// StartBackupRunIfIdle creates the run only while no job of the server has one
	// running; false means one is already in progress.
	StartBackupRunIfIdle(r *models.BackupRun) (int, bool, error)
	UpdateBackupRunStatus(id int, status, errorMsg string, sizeBytes int64, storageKey string, completed time.Time) error
	DeleteBackupRun(id int) error
	PruneOldBackupRuns(jobID, keep int) ([]models.BackupRun, error)

	// --- SSH keys an account signs in to SFTP with ---
	ListSSHKeysByUser(userID string) ([]models.SSHKey, error)
	// ListAllSSHKeys is every account's keys by user id, for the SFTP sync.
	ListAllSSHKeys() (map[string][]string, error)
	AddSSHKey(k *models.SSHKey, maxPerUser int) (added bool, err error)
	DeleteSSHKey(userID string, id int) (found bool, err error)
	DeleteAllSSHKeys(userID string) (int, error)

	// --- Beam issuer keys: managed-gateway customers' beam ticket keys ---
	// CreateBeamIssuerKeyUnderCap inserts a key only while the owner holds fewer
	// than cap live keys; false (no error) when the cap is reached.
	CreateBeamIssuerKeyUnderCap(k models.BeamIssuerKey, cap int) (bool, error)
	// ListBeamIssuerKeysByOwner includes revoked keys.
	ListBeamIssuerKeysByOwner(ownerID string) ([]models.BeamIssuerKey, error)
	RevokeBeamIssuerKey(ownerID, kid string) (found bool, err error)
	ListBeamIssuerOwners() ([]string, error)
	ListBeamIssuerKids() ([]string, error)
	// BackupRunRestoring reports whether a queued or running restore (requested
	// in the last six hours) is waiting on the run's archive.
	BackupRunRestoring(runID int) (bool, error)
	BackupJobRestoring(jobID int) (bool, error)
	ListAbandonedBackupRuns(quietSince time.Time, limit int) ([]models.BackupRun, error)
	// FailAbandonedBackupRun closes a run as failed only while it is still
	// running with no upload Core completed, and reports whether it did.
	FailAbandonedBackupRun(id int, errorMsg string, sizeBytes int64, completed time.Time) (bool, error)
	// SetBackupRunUpload stores a run's multipart upload id and part size only
	// where none is stored yet and the run is still running, and reports whether
	// this call's values were the ones stored.
	SetBackupRunUpload(runID int, uploadID string, partSize int64) (bool, error)
	// ReplaceBackupRunUpload swaps a running run's stored upload oldUploadID for
	// uploadID before it completed, and reports whether it did.
	ReplaceBackupRunUpload(runID int, oldUploadID, uploadID string, partSize int64) (bool, error)
	// SetBackupRunUploaded records the size Core measured on completing a run's
	// upload, only while the run is still running, and reports whether it did.
	SetBackupRunUploaded(runID int, size int64) (bool, error)
	// TouchBackupRunTransfer marks a running run's upload as active now, which
	// ListAbandonedBackupRuns measures silence from.
	TouchBackupRunTransfer(runID int) error

	CreateBackupRestore(r *models.BackupRestore) (int, error)
	GetBackupRestore(id int) (*models.BackupRestore, error)
	ListBackupRestores(serverID, limit int) ([]models.BackupRestore, error)
	// UpdateBackupRestoreStatus writes a result to a restore that is still
	// open (or failed, for a success) and reports whether it changed the row.
	UpdateBackupRestoreStatus(id int, status, errorMsg string, completed time.Time) (bool, error)
	// ListOpenBackupRestores lists every queued or running restore, with only
	// ID and ServerUUID set.
	ListOpenBackupRestores() ([]models.AbandonedBackupRestore, error)
	// ListAbandonedBackupRestores lists queued or running restores requested
	// before the cutoff, oldest first.
	ListAbandonedBackupRestores(requestedBefore time.Time, limit int) ([]models.AbandonedBackupRestore, error)
	// CloseAbandonedBackupRestore fails a restore only while it is still open,
	// and reports whether it did: a result that arrived meanwhile stands.
	CloseAbandonedBackupRestore(id int, message string, completed time.Time) (bool, error)

	// --- Storage connections ---
	ListStorageConnections() ([]models.StorageConnection, error)
	GetStorageConnection(id int) (*models.StorageConnection, error)
	CreateStorageConnection(c *models.StorageConnection) (int, error)
	UpdateStorageConnection(c *models.StorageConnection) error
	SetStorageConnectionSecret(id int, secret string) error
	DeleteStorageConnection(id int) error

	// --- Storage migration manifests ---
	CreateStorageManifest(m *models.StorageManifest, entries []models.StorageManifestEntry) (int, error)
	GetStorageManifest(id int) (*models.StorageManifest, error)
	ListStorageManifests(dataSet string, limit int) ([]models.StorageManifest, error)
	ListStorageManifestEntries(manifestID int) ([]models.StorageManifestEntry, error)
	DeleteStorageManifest(id int) error
	// ListModpackStorageKeys returns the union of modversions.storage_key,
	// pack_builds.mrpack_storage_key and loaders.client_storage_key. It is the
	// ONLY way to enumerate the modpacks key space: ModpackStorageProvider has
	// no List.
	ListModpackStorageKeys() ([]string, error)
	// ListModversionSHA512ByStorageKey maps storage_key -> the third-party
	// SHA-512 already recorded for that mod file. Opportunistic cross-check
	// input only; never a manifest source of truth.
	ListModversionSHA512ByStorageKey() (map[string]string, error)

	// --- Modules ---
	ListModules() ([]models.Module, error)
	GetModuleByID(id int) (*models.Module, error)
	CreateModule(mod *models.Module) (int, error)
	DeleteModule(id int) error
	UpdateModuleStatus(id int, isEnabled bool) error
	UpdateModulePosition(id int, position int) error
	SetModuleAccessRole(id int, role string) error

	// --- Settings ---
	GetSetting(key string) (string, error)
	SetSetting(key, value string) error
	// UpdateSetting rewrites a setting from its current value under a row lock.
	UpdateSetting(key string, fn func(old string) (string, error)) error
	// InsertSettingIfAbsent writes only when the key has no row; true means this
	// call wrote it.
	InsertSettingIfAbsent(key, value string) (bool, error)
	DeleteSetting(key string) error

	// --- Health ---
	// Ping verifies the underlying database connection is alive. Backed by
	// sql.DB.PingContext so the status endpoint can report DB liveness without
	// running a real query.
	Ping(ctx context.Context) error
	// TimescaleEnabled reports whether the TimescaleDB extension is installed.
	// server_stats is created as a hypertable only when the extension is present;
	// without it the table still works as plain Postgres but loses automatic
	// retention and fast long-range history queries, which the status endpoint
	// surfaces as a degraded (not failed) component.
	TimescaleEnabled(ctx context.Context) (bool, error)
	// IsServerStatsHypertable reports whether server_stats is already a TimescaleDB
	// hypertable. Only meaningful when the timescaledb extension is installed.
	IsServerStatsHypertable(ctx context.Context) (bool, error)
	// ConvertServerStatsToHypertable promotes the existing plain server_stats table
	// to a hypertable IN PLACE (migrate_data) and (re)applies the retention policy.
	// Used after swapping a plain-Postgres image for a TimescaleDB one on the same DB.
	ConvertServerStatsToHypertable(ctx context.Context) error
	// EstimateServerStatsRows returns the planner's row-count estimate for
	// server_stats (pg_class.reltuples) - instant, unlike COUNT(*) on a huge table.
	EstimateServerStatsRows(ctx context.Context) (int64, error)

	// --- Warp ---
	CreateWarpAPIKey(k WarpAPIKey) (int, error)
	GetWarpAPIKeyByHash(hash string) (*WarpAPIKey, error)
	ListWarpAPIKeysByOwner(ownerID string) ([]WarpAPIKey, error)
	ListAllWarpAPIKeysByOwner(ownerID string) ([]WarpAPIKey, error)
	ListWarpAPIKeys() ([]WarpAPIKey, error)
	GetWarpAPIKeyByID(id int) (*WarpAPIKey, error)
	RevokeWarpAPIKeyByID(id int) error
	// CreateLinkKitUnderCap inserts a tenant's link kit only while they hold
	// fewer than cap live kits, counted and inserted under one per-owner lock.
	// false (no error) when the cap is reached.
	CreateLinkKitUnderCap(k WarpAPIKey, cap int64) (bool, error)
	// RetireLinkKit, ListDueRetiringLinkKits and PurgeKitRetirements are link
	// kit retirement (services/kit_retire.go); see store/warp.go.
	RetireLinkKit(ownerID, linkID string, now, retireAt, monthStart time.Time, allow func(retiring, thisMonth int64) error) (time.Time, error)
	ListDueRetiringLinkKits(now time.Time) ([]WarpAPIKey, error)
	PurgeKitRetirements(before time.Time) error
	// ListWarpKeyIDsBoundToNode names the overlay keys bound to one node, revoked
	// or not. Read before the node row goes: the binding is ON DELETE SET NULL.
	ListWarpKeyIDsBoundToNode(nodeID int) ([]int, error)
	DeleteWarpAPIKeyByID(id int) error
	GetWarpAPIKeyByNodeID(nodeID string) (*WarpAPIKey, error)
	RevokeWarpAPIKeyByNodeID(nodeID string) error
	// BindWarpAPIKey ties a live, unbound BYON node key to its node; false when
	// the key was revoked or bound in the meantime.
	BindWarpAPIKey(keyID, nodeID int) (bool, error)
	RollWarpAPIKeyHash(nodeID, newHash string) error
	InsertWarpPeer(p WarpPeer) (int, error)
	GetWarpPeerByPubkey(pubkey string) (*WarpPeer, error)
	ListWarpPeersByKey(apiKeyID int) ([]WarpPeer, error)
	ListAllWarpPeers() ([]WarpPeer, error)
	CountWarpPeersByOwnership() (customer, platform int, err error)
	// Custom-domain ownership proof. Keyed on (user, domain) so a block can
	// never be global - see database/db_custom_domains.go.
	GetCustomDomainClaim(userID, domain string) (*CustomDomainClaim, error)
	RequestCustomDomainClaim(userID, domain string) (*CustomDomainClaim, error)
	RequestCustomDomainClaimCreated(userID, domain string) (claim *CustomDomainClaim, created bool, err error)
	DeleteCustomDomainClaim(userID, domain string) (bool, error)
	StartCustomDomainClaim(userID, domain string, deadline time.Time) (*CustomDomainClaim, error)
	MarkCustomDomainVerified(id int) error
	FailCustomDomainClaim(id int) (string, error)
	ListExpiredPendingClaims(now time.Time) ([]CustomDomainClaim, error)
	ListPendingClaims() ([]CustomDomainClaim, error)
	ListCustomDomainClaimsByUser(userID string) ([]CustomDomainClaim, error)
	CountLiveCustomDomainClaims(domain, exceptUserID string) (int, error)
	SetCustomDomainTXTToken(id int, token string) error
	ListClaimsDueRecheck(every time.Duration, limit int) ([]CustomDomainClaim, error)
	RecheckFailedCustomDomainClaim(id int) (time.Time, error)
	// Direct-mode server domains and the DNS accounts behind them.
	CreateDNSAccount(a DNSAccount) (int, error)
	UpdateDNSAccount(a DNSAccount) error
	DeleteDNSAccount(id int) error
	ListDNSAccounts() ([]DNSAccount, error)
	GetDNSAccount(id int) (*DNSAccount, error)
	SetDNSAccountError(id int, msg string) error
	ReplaceDNSZones(accountID int, names []string, manual bool) error
	AddDNSZone(accountID int, name string) error
	ListDNSZones() ([]DNSZone, error)
	SetDNSZoneAccess(zoneID int, principals []string) error
	ListDNSZoneAccess() ([]DNSZoneAccess, error)
	CreateServerDomain(d ServerDomain) (int, error)
	DeleteServerDomain(id int) error
	ListServerDomains() ([]ServerDomain, error)
	ListServerDomainsByServer(serverID int) ([]ServerDomain, error)
	CountServerDomainsByOwner(ownerID string) (int, error)
	SetServerDomainState(id int, state string, problems []string, at time.Time) error
	AddDNSOwnedRecord(r DNSOwnedRecord) error
	ListDNSOwnedRecords() ([]DNSOwnedRecord, error)
	DeleteDNSOwnedRecord(id int) error
	GetDNSSubdomainLimit(scope string) (*DNSSubdomainLimit, error)
	SetDNSSubdomainLimit(scope string, max *int64) error
	LapseCustomDomainClaim(id int, grace time.Duration) error

	ListWarpPeersByRegion(region string) ([]WarpPeer, error)
	SetWarpPeerAssignedLeader(pubkey, leaderID string) error
	CountWarpPeersByRegion() (map[string]int, error)
	DeleteWarpPeerByPubkey(pubkey string) error
	// Warp regions + leaders (multi-hub: region = identity, leaders = endpoints)
	ListWarpRegions() ([]WarpRegion, error)
	GetWarpRegion(region string) (*WarpRegion, error)
	UpsertWarpRegion(region, subnet string, enabled bool) error
	DeleteWarpRegion(region string) (bool, error)
	ListWarpLeaders() ([]WarpLeader, error)

	// Route-only routes. The durable side of route:<domain> in Redis - see
	// CoreLinkRoute.
	UpsertCoreLinkRoute(r CoreLinkRoute) error
	ListCoreLinkRoutes() ([]CoreLinkRoute, error)
	GetCoreLinkRoute(domain string) (*CoreLinkRoute, error) // nil, nil when absent
	ListCoreLinkRoutesByOwner(ownerID string) ([]CoreLinkRoute, error)
	DeleteCoreLinkRoute(domain string) error
	SetCoreLinkRouteSuspended(domain string, at *time.Time, reason string) (bool, error)
	SetCoreLinkRouteProxyProtocol(domain string, enabled bool) (bool, error)
	// Daily peak of concurrent players per route-only account (provider side).
	RaisePlayerPeak(ownerID string, day time.Time, java, bedrock, total int) error
	ListPlayerPeaks(ownerID string, since time.Time) ([]PlayerPeak, error)
	PurgePlayerPeaks(before time.Time) (int64, error)
	// Last DNS pointing check of an own-domain address. See AddressDNSCheck.
	RecordAddressDNSCheck(name, status, region string, ok bool) (AddressDNSCheck, error)
	GetAddressDNSChecks(names []string) (map[string]AddressDNSCheck, error)
	ListAddressDNSChecksDue(before time.Time, limit int) ([]AddressDNSCheck, error)
	DeleteAddressDNSChecksNotIn(names []string) (int64, error)
	ListWarpLeadersByRegion(region string) ([]WarpLeader, error)
	UpsertWarpLeader(leaderID, region, endpoint string, enabled bool) error
	DeleteWarpLeader(leaderID string) (bool, error)
	SeedWarpRegionIfEmpty(region, subnet, leaderID, endpoint string) error

	// --- SFTP ---
	GetSFTPAccessByNode(nodeID int) ([]SFTPAccess, error)

	// --- Stats ---
	InsertStatsBatch(stats []models.ServerStatRow) error
	GetStatsHistory(serverUUID string, since time.Time) ([]models.ServerStatRow, error)
	InsertGatewayBandwidthBatch(rows []models.GatewayBandwidthRow) error
	GetGatewayBandwidthHistory(since time.Time, component, host string) ([]models.GatewayBandwidthRow, error)

	// --- Traffic limits: what a tenant may use and buy, per (region, kind) ---
	// Same three-scope shape as the route limits below. nil from Get means the
	// scope says nothing, not that there is no limit - see
	// services.ResolveTrafficLimit.
	GetTrafficLimit(scope, region, kind string) (*models.TrafficLimit, error)
	SetTrafficLimit(scope, region, kind string, includedGB, maxPurchaseGB *int64) error
	ListTrafficLimits() ([]models.TrafficLimit, error)
	DeleteTrafficLimit(scope, region, kind string) error
	// ReplaceTrafficLimits makes rows the exact set of the store-owned ("*", edge)
	// rows one scope holds, in one transaction; other rows of the scope stay.
	ReplaceTrafficLimits(scope string, rows []models.TrafficLimit) error

	// --- Gateway Route Limits (still managed by Core, not Hub) ---
	GetGatewayRouteLimit(scope string) (*models.GatewayRouteLimit, error)
	SetGatewayRouteLimit(scope string, max *int) error
	ListGatewayRouteLimits() ([]models.GatewayRouteLimit, error)
	DeleteGatewayRouteLimit(scope string) error
	GetGatewayCustomDomainLimit(scope string) (*models.GatewayCustomDomainLimit, error)
	SetGatewayCustomDomainLimit(scope string, max *int64) error
	DeleteGatewayCustomDomainLimit(scope string) error
	// SetUserCustomDomainLimit / ClearUserCustomDomainLimit write the store's
	// user:<id> row and keep user_billing.custom_domain_cap_since in step: set
	// clears it, a clear that removed a row stamps it. One transaction each.
	SetUserCustomDomainLimit(userID string, max *int64) error
	ClearUserCustomDomainLimit(userID string) error

	// --- Regions ---
	ListRegions(includeDisabled bool) ([]models.Region, error)
	GetRegion(id string) (*models.Region, error)
	// EnsureRegion creates the row for an announced region id if it is
	// missing (display name = id, enabled) and leaves an existing one alone.
	EnsureRegion(id string) error

	// --- Identity Audit Log (append-only) ---
	// InsertAuditIdentity sets ev.ID.
	InsertAuditIdentity(ev *models.AuditEventIdentity) error
	SetAuditIdentityCount(id, count int64) error
	ListAuditIdentity(targetUserID *string, eventType string, limit int) ([]models.AuditEventIdentity, error)

	// --- Settings audit trail ---
	// SetSettingBy stores a setting value plus the user who changed it. Existing
	// callers can keep using SetSetting (updated_by = NULL) — only new flows
	// that care about audit need this variant.
	SetSettingBy(key, value string, updatedBy string) error
	// SetSettingsBy stores several settings in one transaction, all or none.
	// For values that only mean something together, such as a credential and
	// the host it is sent to. An empty updatedBy stores NULL.
	SetSettingsBy(pairs []SettingPair, updatedBy string) error

	// --- Email verification + login tracking ---
	GetUserByEmail(email string) (*models.User, error)
	GetUserByEmailVerificationToken(token string) (*models.User, error)
	SetEmailVerificationToken(userID string, token string) error
	MarkEmailVerified(userID string) error
	// SetUserEmail also clears the verification state; see the implementation
	// for why the two are one operation.
	SetUserEmail(userID, email string) error
	// SetPendingEmail / ConfirmPendingEmail: a self-service change waits for
	// its confirmation with the current address left in force.
	SetPendingEmail(userID, email, token string) error
	// ConfirmPendingEmail only confirms while the row still holds token, the
	// one the pending address was mailed with.
	ConfirmPendingEmail(userID, token string) (oldEmail, newEmail string, ok bool, err error)
	UpdateLastLoginAt(userID string) error

	// --- Password reset ---
	GetUserByPasswordResetToken(token string) (*models.User, error)
	SetPasswordResetToken(userID string, token string, expiresAt, issueWhenExpiryAtOrBefore time.Time) (bool, error)
	// BurnPasswordResetToken kills the given link, if it is still the
	// account's current one. Its expiry stays, which keeps the mail cooldown.
	BurnPasswordResetToken(userID, token string) error

	// --- Security questions ---
	// GetUserSecurityQuestions returns the question texts only (no hashes),
	// in the same order they were stored — the verify path matches answers
	// positionally so order is part of the contract.
	GetUserSecurityQuestions(userID string) ([]string, error)
	// SetUserSecurityQuestions replaces the user's whole list. Pass an empty
	// slice to clear (allowed when the policy lets users opt out).
	SetUserSecurityQuestions(userID string, qaJSON string) error
	// GetUserSecurityQuestionsRaw returns the stored JSON for verification
	// — caller bcrypt-compares answer-by-answer.
	GetUserSecurityQuestionsRaw(userID string) (string, error)
	CountUsersMissingSecurityQuestions() (missing int, total int, err error)

	// --- Roles + granular permissions ---
	// SetUserRole writes both role and the legacy is_admin flag so handlers
	// that still read is_admin stay in sync. Valid roles: 'user', 'support', 'admin'.
	SetUserRole(userID string, role string) error
	// SetUserPermissionFlags sets the can_* booleans. SupportTeam is optional;
	// pass "" to clear.
	SetUserPermissionFlags(userID string, canDeleteServers, canChangeResources bool, supportTeam string) error

	// --- Tickets ---
	// Categories
	ListTicketCategories(includeDisabled bool) ([]models.TicketCategory, error)
	GetTicketCategory(id int) (*models.TicketCategory, error)
	CreateTicketCategory(c *models.TicketCategory) (int, error)
	UpdateTicketCategory(c *models.TicketCategory) error
	DeleteTicketCategory(id int) error

	// Tickets
	CreateTicket(t *models.Ticket) (int, error)
	GetTicket(id int) (*models.Ticket, error)
	// ListTickets supports the user list (filter user_id), the support inbox
	// (status, assignedUserID, assignedTeam filters), and admin global view.
	// Pass empty/nil for filters you don't want applied. limit caps at 200.
	ListTickets(filter TicketFilter) ([]models.Ticket, error)
	UpdateTicketStatus(id int, status string) error
	UpdateTicketPriority(id int, priority string) error
	UpdateTicketAssignment(id int, assignedUserID *string, assignedTeam string) error
	TouchTicketUpdated(id int) error // bump updated_at — call after any mutation

	// Messages
	AddTicketMessage(m *models.TicketMessage) (int, error)
	ListTicketMessages(ticketID int, includeInternal bool) ([]models.TicketMessage, error)

	// Watchers
	ListTicketWatchers(ticketID int) ([]models.TicketWatcher, error)
	// AddTicketWatcher reports whether the watcher is new (false: updated).
	AddTicketWatcher(w *models.TicketWatcher) (bool, error)
	RemoveTicketWatcher(ticketID int, userID string) (removed bool, err error)
	IsTicketWatcher(ticketID int, userID string) (bool, error)

	// Audit
	InsertTicketAudit(ev *models.TicketAuditEvent) error
	ListTicketAudit(ticketID int) ([]models.TicketAuditEvent, error)
	// PurgeTicketAuditOlderThan backs the retention sweep, mirroring
	// PurgeServerAuditOlderThan.
	PurgeTicketAuditOlderThan(cutoff time.Time) (int, error)

	// Sidebar: servers attached to active tickets assigned to a support user.
	ListServersViaActiveTickets(supportUserID string) ([]models.Server, error)

	// --- Ticket deletion (admin-only, audited) ---
	// DeleteTicket removes the ticket + every attached row in one tx. Returns
	// sql.ErrNoRows when the ticket id doesn't exist.
	DeleteTicket(id int) error
	// InsertTicketDeletion stamps the audit row. The handler builds the
	// snapshot fields before calling DeleteTicket so the row is independent of
	// the now-gone source data.
	InsertTicketDeletion(rec *models.TicketDeletion) error
	// ListTicketDeletions returns (rows, total) for the admin Deletion-Log UI.
	// deletedBy "" means no filter; limit is clamped server-side.
	ListTicketDeletions(limit, offset int, deletedBy string) ([]models.TicketDeletion, int, error)
	// ListAttachmentStorageKeysByTicket returns the on-disk storage keys for a
	// ticket so the handler can delete the file blobs after the DB rows are
	// gone. Called BEFORE DeleteTicket so the keys are still readable.
	ListAttachmentStorageKeysByTicket(ticketID int) ([]string, error)
	// ListAttachmentStorageKeysByUser is the same for every ticket the account
	// filed, whoever uploaded the file. Read before the account goes: the
	// tickets cascade with it.
	ListAttachmentStorageKeysByUser(userID string) ([]string, error)

	// --- Tickets (attachments, canned responses, notifications) ---
	// Attachments
	AddTicketAttachment(a *models.TicketAttachment) (int, error)
	GetTicketAttachment(id int) (*models.TicketAttachment, error)
	ListTicketAttachments(ticketID int) ([]models.TicketAttachment, error)
	DeleteTicketAttachment(id int) error
	SumAttachmentBytesByTicket(ticketID int) (int64, error)
	SumAttachmentBytesByUser(userID string) (int64, error)

	// Canned responses
	ListCannedResponses(categoryID *int) ([]models.CannedResponse, error)
	GetCannedResponse(id int) (*models.CannedResponse, error)
	CreateCannedResponse(c *models.CannedResponse) (int, error)
	UpdateCannedResponse(c *models.CannedResponse) error
	DeleteCannedResponse(id int) error

	// Notifications
	InsertNotification(n *models.Notification) (int64, error)
	ListNotifications(userID string, includeRead bool, limit int) ([]models.Notification, error)
	CountUnreadNotifications(userID string) (int, error)
	MarkNotificationRead(id int64, userID string) error
	MarkAllNotificationsRead(userID string) error
	DeleteNotification(id int64, userID string) error
	ListPackFolders(ctx context.Context, buildID int) ([]string, error)
	SetPackFolder(ctx context.Context, buildID int, path string, remove bool) error
	ListModrinthFavorites(ctx context.Context, userID string) ([]models.ModrinthFavorite, error)
	SetModrinthFavorite(ctx context.Context, userID string, favorite models.ModrinthFavorite, remove bool) error
	ListModrinthWatches(ctx context.Context, userID string, due bool) ([]models.ModrinthWatch, error)
	CreateModrinthWatch(ctx context.Context, watch *models.ModrinthWatch) error
	DeleteModrinthWatch(ctx context.Context, id int64, userID string) error
	CompleteModrinthWatch(ctx context.Context, watch models.ModrinthWatch, versions []models.ModrinthWatchVersion, failure string) error

	// Auto-close support
	ListResolvedTicketsOlderThan(cutoff time.Time) ([]int, error)
	// Watchers + assignee lookup for notification fan-out
	ListTicketParticipantsForNotify(ticketID int, excludeUserID string) ([]string, error)
	// Who a newly opened ticket is announced to: admins and support.
	ListTicketStaffIDs() ([]string, error)

	// --- Migration + backup raw access ---
	// CountTicketRows returns the row count for a single ticket-related
	// table from the main DB. Used by the dry-run + status endpoints
	// without dragging full per-table SELECTs into the migration handler.
	CountTicketRows(table string) (int, error)
	// DumpTicketTable streams all rows of the named table as
	// []map[string]interface{}. Used by both backup and migration.
	DumpTicketTable(table string) ([]map[string]interface{}, error)

	// --- Server audit ---
	// InsertServerAudit sets ev.ID.
	InsertServerAudit(ev *models.ServerAuditEvent) error
	SetServerAuditCount(id, count int64) error
	ListServerAudit(serverID int, eventType string, limit, offset int) ([]models.ServerAuditEvent, int, error)
	SetServerAuditEnabled(serverID int, enabled bool) error
	SetServerAuditForceOn(serverID int, force bool) error
	// GetServerAuditState returns the (enabled, forceOn, count) tuple in one
	// query so the status endpoint stays cheap.
	GetServerAuditState(serverID int) (enabled, forceOn bool, count int, err error)
	// PurgeServerAuditOlderThan supports the retention sweep service.
	PurgeServerAuditOlderThan(cutoff time.Time) (int, error)

	// --- Auto-delete inactive users ---
	// ListInactiveCandidates returns active non-admin users whose last login
	// (or creation when never logged in) is older than `idleSince`. The
	// HasHistory flag lets the calling job apply an extra grace window
	// without a second query.
	ListInactiveCandidates(idleSince time.Time) ([]InactiveCandidate, error)
	// MarkUserPendingDeletion stages the user; the warning mail is sent
	// separately by the job so a mail failure doesn't roll back the stamp.
	MarkUserPendingDeletion(userID string, scheduledAt time.Time) error
	// ListUsersDueForDeletion returns user IDs whose scheduled_at is <= now
	// AND who are still in pending_deletion state.
	ListUsersDueForDeletion(now time.Time) ([]string, error)
	// DeleteUserIfDue is DeleteUser only while the account is still pending
	// deletion and not an admin; otherwise ErrUserNotDue.
	DeleteUserIfDue(id string) error
	// CancelUserDeletion clears warning/scheduled stamps and resets status.
	// Idempotent: safe to call on already-active users.
	CancelUserDeletion(userID string) error
	// AnonymizeUser wipes PII (username/email/password/2FA/security questions)
	// but keeps the row + id so audit references stay valid.
	AnonymizeUser(userID string) error

	// --- Scheduled Tasks ---
	// Per-server cron jobs. NextRun is computed on insert/update from the cron
	// string + now() and re-computed by the leader-gated executor after each
	// run. ListDueScheduledTasks is the executor's hot path; the partial
	// index in applyPhase8Schema keeps it cheap.
	ListScheduledTasksByServer(serverID int) ([]models.ScheduledTask, error)
	GetScheduledTask(id int) (*models.ScheduledTask, error)
	CreateScheduledTask(t *models.ScheduledTask) (int, error)
	// UpdateScheduledTask writes next_run only when nextRunChanged: the
	// executor's claim moves it on, and an edit that read the row before the
	// claim must not put the old, already-fired value back.
	UpdateScheduledTask(t *models.ScheduledTask, nextRunChanged bool) error
	DeleteScheduledTask(id int) error
	SetScheduledTaskEnabled(id int, enabled bool, nextRun *time.Time) error
	ListDueScheduledTasks(now time.Time, limit int) ([]models.ScheduledTask, error)
	// ClaimScheduledTaskRun advances next_run from dueAt to next only if the row
	// still holds dueAt, and reports whether this call won - so two Core
	// replicas never both fire one task.
	ClaimScheduledTaskRun(id int, dueAt, next time.Time) (bool, error)
	// RecordScheduledTaskRun leaves next_run alone: the claim already moved it,
	// and an edit made while the task ran must win over the executor's copy.
	RecordScheduledTaskRun(id int, ranAt time.Time, status, errMsg string) error

	// --- RCON config ---
	// Lazy accessors so RCON fields don't bloat every server-list scan.
	// Password is stored in plaintext for V1 — the column is excluded from
	// any list query and only fetched by the RCON-exec path.
	GetServerRconConfig(serverID int) (enabled bool, port int, password string, err error)
	SetServerRconConfig(serverID int, enabled bool, port int, password string) error

	// rcon_needs_restart tracks whether a server.properties RCON change is still
	// waiting on a (re)start. MC only reads RCON settings at JVM start, so the
	// change is inert until then. Persisting it lets the panel restore the
	// "restart required" banner and keep the RCON-dependent Players tabs locked
	// across a reload, instead of losing that state to client-only React state.
	// Set on SetServerRconConfig writes, cleared when the server (re)starts.
	GetServerRconNeedsRestart(serverID int) (bool, error)
	SetServerRconNeedsRestart(serverID int, needsRestart bool) error

	// rcon_log_filter is the per-server console toggle that drops Minecraft's
	// per-RCON-connection thread chatter from the log stream. Same lazy-accessor
	// shape as the two above; ListServerRconLogFilter is the bulk read the
	// periodic Redis republish uses (the log-shipper reads the live value from
	// Redis so the toggle applies without recreating the container).
	GetServerRconLogFilter(serverID int) (bool, error)
	SetServerRconLogFilter(serverID int, on bool) error
	ListServerRconLogFilter() ([]ServerRconLogFilter, error)

	// --- Edge transitional MOTD (per-server) ---
	// Lazy accessors (same rationale as RCON): the two columns stay off the
	// giant server-list scans. ListServerEdgeMotd is a single bulk query used
	// by the periodic Redis republish loop (one query, not one per server).
	GetServerEdgeMotd(serverID int) (mode, text string, err error)
	SetServerEdgeMotd(serverID int, mode, text string) error
	ListServerEdgeMotd() ([]ServerEdgeMotd, error)

	// --- API Keys ---
	// Public RCON surface backing. Plaintext key is shown to the user once
	// on creation; the DB only ever sees sha256 hash. Scope JSON shape:
	//   { "servers": ["uuid-1", ...], "permissions": ["rcon.exec"] }
	CreateAPIKey(k *models.APIKey) (int, error)
	ListAPIKeysByUser(userID string) ([]models.APIKey, error)
	GetAPIKeyByHash(hash string) (*models.APIKey, error)
	RevokeAPIKey(id int, userID string) error
	// RollAPIKey swaps in newHash and keeps the old hash valid for grace. It
	// only applies if the row still belongs to ownerID, is live and still holds
	// expectHash (the hash the caller saw); otherwise ErrAPIKeyRollConflict, so
	// two concurrent rolls cannot both succeed. Only one previous hash is kept.
	RollAPIKey(ctx context.Context, id int, ownerID, expectHash, newHash string, grace time.Duration) error
	TouchAPIKey(id int) error

	// --- Installed Mods ---
	// Per-server-per-sub-server inventory of Modrinth-sourced mods/plugins.
	// Drives the "Installed" view + the lazy update-detection scan.
	UpsertServerMod(m *models.ServerMod) (int, error)
	ListServerMods(serverID int, subServerName string) ([]models.ServerMod, error)
	// SetServerModProjectMeta fills title and slug on a row that has no slug
	// yet, and only then, so it never overwrites an install that landed since.
	SetServerModProjectMeta(id int, slug, title string) error
	// ListServerModSubServers lists sub-servers that HAVE mod rows, which is not
	// the same set as the ones with install records.
	ListServerModSubServers(serverID int) ([]string, error)
	// ReplaceServerMods makes the rows for one sub-server exactly mods, in one
	// transaction. An empty slice clears the scope, which is a restore saying
	// "there were none" rather than saying nothing.
	ReplaceServerMods(serverID int, subServerName string, mods []models.ServerMod) error
	DeleteServerMod(id, serverID int) error
	// SetServerModUpdatesPaused pins one mod against "Update all". Not found
	// when the id is not a mod row of that server.
	SetServerModUpdatesPaused(id, serverID int, paused bool) error
	// SetServerModDisabled records whether the mod's jar is in .disabled/.
	SetServerModDisabled(id, serverID int, disabled bool) error
	// GetServerModByProject is what an install has to read BEFORE its own
	// upsert: that upsert overwrites file_name, and the overwritten value is
	// the name of the jar the old version left behind.
	GetServerModByProject(serverID int, subServerName, projectID string) (*models.ServerMod, error)
	// SetServerModStatus applies a node's report. Reports false when the row
	// has moved on to another attempt, which is a late answer rather than an
	// error.
	SetServerModStatus(serverID int, subServerName, projectID, installID, status, message string) (bool, error)
	// RecordServerModHistory files the version an install replaces, keeping the
	// newest three per project so a bad update can be undone.
	RecordServerModHistory(serverID int, subServerName string, prev *models.ServerMod) error
	ListServerModHistory(serverID int, subServerName string) ([]models.ServerModHistoryEntry, error)

	// SetUserBillingConsent records what a tenant agreed to be charged for.
	// A nil argument leaves that flag alone.
	SetUserBillingConsent(userID string, traffic, backup *bool) error

	// UpdateServerRuntime changes ONLY the Java image and the JVM flags, for a
	// settings edit that must not rewrite the installer metadata alongside them.
	UpdateServerRuntime(serverID int, javaImage, extraJvmFlags string) error

	// SetBackupRunInstallSnapshot records how the archived sub-servers were
	// installed, so a restore can put those records back.
	SetBackupRunInstallSnapshot(runID int, snapshot string) error
	// SetBackupRunManifest records the archive's own description, the same bytes
	// the node writes into the archive.
	SetBackupRunManifest(runID int, manifest string) error

	// --- Platform backups ---
	// The platform's OWN backups, as opposed to a game server's: a selection of
	// components (database, modpacks, servers) sealed under the
	// operator's backup passphrase. Separate tables from backup_jobs because a
	// platform job is keyed on nothing, runs in Core rather than on a node, and
	// is bounded by no tenant's quota.
	ListBackupTargetServers() ([]models.BackupTargetServer, error)
	CreatePlatformBackupJob(j *models.PlatformBackupJob) (int, error)
	GetPlatformBackupJob(id int) (*models.PlatformBackupJob, error)
	ListPlatformBackupJobs() ([]models.PlatformBackupJob, error)
	ListDuePlatformBackupJobs() ([]models.PlatformBackupJob, error)
	UpdatePlatformBackupJob(j *models.PlatformBackupJob) error
	DeletePlatformBackupJob(id int) error
	SetPlatformBackupJobSchedule(id int, next *time.Time) error
	// SetPlatformBackupJobRanByHand is SetBackupJobRanByHand for a platform job.
	SetPlatformBackupJobRanByHand(id int, next *time.Time) error
	// BackupStorageInUse reports whether runs, jobs, storage preferences or
	// templates still name the storage.
	BackupStorageInUse(id int) (bool, error)
	// BackupStorageUsage counts the jobs, runs, templates and storage choices
	// that name the storage.
	BackupStorageUsage(id int) (models.BackupStorageUsage, error)
	// FailStalePlatformBackupRuns closes runs still "running" after olderThan.
	FailStalePlatformBackupRuns(olderThan time.Duration) (int64, error)
	CreatePlatformBackupRun(jobID int, storageID *int) (int, error)
	FinishPlatformBackupRun(id int, status string, sizeBytes int64,
		storageKey, errMessage string, components []models.PlatformBackupComponent) error
	GetPlatformBackupRun(id int) (*models.PlatformBackupRun, error)
	ListPlatformBackupRuns(jobID, limit int) ([]models.PlatformBackupRun, error)
	// ListPlatformBackupRunsOverRetention returns the SUCCESSFUL runs beyond
	// the newest keep. Successful only: a failed run's archive is partial or
	// absent, so counting every row would delete a good archive to make room
	// for a broken one.
	ListPlatformBackupRunsOverRetention(jobID, keep int) ([]models.PlatformBackupRun, error)
	DeletePlatformBackupRun(id int) error

	// ResealAtRest moves every at-rest value from a key derived off one secret
	// to one derived off another, in a single transaction. It is what a
	// CLUSTER_SECRET rotation needs and what a bundle restored onto a different
	// instance needs, and it is the same operation either way.
	ResealAtRest(fromSecret, toSecret string) (*ResealReport, error)

	// --- Sub-server installs ---
	// How each sub-server was installed, per (server, sub-server): installer,
	// versions, and the exact modpack or pack it came from. Written on every
	// install; read by the panel so an edit can put the same choices back on
	// screen instead of asking the operator to remember them.
	UpsertSubServerInstall(in models.SubServerInstall) error
	GetSubServerInstall(serverID int, subServer string) (*models.SubServerInstall, error)
	ListSubServerInstalls(serverID int) ([]models.SubServerInstall, error)
	DeleteSubServerInstall(serverID int, subServer string) error

	// --- Modpack contents snapshot ---
	// Per-server-per-sub-server snapshot of the modpack's Modrinth-identified
	// members, captured at install/reinstall. Backs the advisory Content-tab
	// cross-check (client-side). Cleared + rewritten on each (re)install.
	ReplaceServerModpackContents(serverID int, subServer string, rows []models.ServerModpackContent) error
	ListServerModpackContents(serverID int, subServer string) ([]models.ServerModpackContent, error)
	// Scan state for packs that carry no manifest (Technic, uploads): their
	// members are found by hashing the jars on disk. scan is empty (none owed),
	// 'pending' or 'done'; jars is how many unmanaged jars the scan found.
	// Get answers ("", 0) when the sub-server has no install record. Set is a
	// no-op without one. Complete writes the rows and 'done' only while the
	// scan is still 'pending', so a reinstall racing the scan wins.
	GetModpackScan(serverID int, subServer string) (scan string, jars, gen int, err error)
	SetModpackScan(serverID int, subServer, scan string, jars int) error
	CompleteModpackScan(serverID int, subServer string, gen int, rows []models.ServerModpackContent, jars int) (bool, error)

	// Modrinth PATs. One row per user; SetModrinthPAT upserts and
	// stamps last_validated_at on success. ClearModrinthPAT removes the
	// row entirely so a revoked PAT can't accidentally be re-used.
	SetModrinthPAT(userID string, ciphertext, modrinthUsername string) error
	GetModrinthPAT(userID string) (*models.ModrinthPAT, error)
	HiddenModrinthProjects(userID string) ([]string, error)
	SetModrinthProjectHidden(userID, projectID string, hidden bool) error
	ListModrinthBoundPacks() ([]models.Pack, error)
	GetPackByModrinthProject(projectID string) (*models.Pack, error)
	GetModrinthMembership(userID, projectID string) (*models.ModrinthMembership, error)
	UpsertModrinthMembership(m *models.ModrinthMembership) error
	ListModrinthMemberships(userID string) ([]models.ModrinthMembership, error)
	ClearModrinthMemberships(userID string) (int64, error)
	ClearModrinthPAT(userID string) error

	// --- Packs (the pack builder) ---
	CreatePack(p *models.Pack) (int, error)
	UpdatePack(p *models.Pack) error
	DeletePack(id int, ownerID string) error
	GetPack(id int) (*models.Pack, error)
	ListPacksByOwner(ownerID string) ([]models.Pack, error)
	// Modpack collaboration (pack_collaborators, pack_audit_events).
	ListPackCollaboratorsByOwner(ownerID string) ([]PackCollaborator, error)
	ListPackCollaborationsForUser(userID string) ([]PackCollaborator, error)
	PackRightsFor(ownerID, userID string, packID int) (PackRights, error)
	UpsertPackCollaborator(c PackCollaborator, createdBy string) (int, error)
	UpdatePackCollaboratorRights(ownerID string, id int, canCreate, canEdit, canDelete bool) error
	GetPackCollaborator(ownerID string, id int) (*PackCollaborator, error)
	DeletePackCollaborator(ownerID string, id int) error
	AddPackAudit(ownerID string, packID int, packName, actorID, action string, detail map[string]any) error
	ListPackAudit(ownerID string, packID, limit int) ([]PackAuditEvent, error)
	CreatePackBuild(b *models.PackBuild) (int, error)
	ClonePackBuild(ctx context.Context, b *models.PackBuild, sourceID int) (int, error)
	UpdatePackBuild(b *models.PackBuild) error
	DeletePackBuild(id, packID int) error
	ClaimPackBuildPublish(buildID int) (bool, error)
	ReleasePackBuildPublish(buildID int) error
	GetPackBuild(id int) (*models.PackBuild, error)
	ListPackBuilds(packID int) ([]models.PackBuild, error)
	SetPackRecommended(context.Context, int, int) error
	ForkPackBuild(context.Context, *models.PackFork) (int, int, error)
	UnreferencedPackForkUploads(context.Context, string, []string) ([]string, error)

	UpsertMod(m *models.Mod) (int, error)
	GetModBySlug(ownerID, slug string) (*models.Mod, error)
	CreateModversion(mv *models.Modversion) (int, error)
	// CopyUploadedModversion files a second row for the object of modversion id
	// under modID. sql.ErrNoRows: that row is gone or holds another object now.
	CopyUploadedModversion(id, modID int, storageKey string) (int, error)
	UpdateModversion(mv *models.Modversion) error
	GetModversion(id int) (*models.Modversion, error)
	FindModversionBySHA1(ownerID, sha1 string) (*models.Modversion, error)
	// CountModversionsByStorageKey guards a storage delete: an object can have
	// more than one modversion row pointing at it (see copyUploadedContent).
	CountModversionsByStorageKey(key string) (int, error)
	// ListBuildContentStorageKeys / ListOwnerContentStorageKeys name the content
	// objects a build delete or an account delete frees; read them first.
	ListBuildContentStorageKeys(buildID int) ([]string, error)
	ListOwnerContentStorageKeys(ownerID string) ([]string, error)
	AttachModversionToBuild(buildID, modversionID int, side string) (int, error)
	// DetachFromBuild also drops the modversion once no build holds it, and
	// then returns its storage key ("" when the row stays or stored nothing).
	DetachFromBuild(buildID, modversionID int) (storageKey string, err error)
	// DeleteUnusedModversion drops a modversion no build holds.
	DeleteUnusedModversion(id int) error
	IsModversionInBuild(buildID, modversionID int) (bool, error)
	ListBuildContent(buildID int) ([]models.BuildContentEntry, error)
	ListModversionsDueForCheck(before time.Time) ([]ModversionCheckRow, error)
	SetModversionCheckResult(id int, latestVersionID string, checkedAt time.Time) error

	// --- Username history + admin rename ---
	RenameUser(userID string, newUsername string, changedBy string) error
	ListUsernameHistory(userID string) ([]models.UsernameHistory, error)
	GetUserAccountPolicy() (allowChange bool, cooldownDays int, err error)
	SetUserAccountPolicy(allowChange bool, cooldownDays int) error

	// --- Per-user feature flag ---
	SetUserCanCreateModpacks(userID string, can bool) error
	// ClearUserCanCreateModpacksManual puts a user back under the platform
	// authoring toggle by dropping the manual marker, leaving the value alone.
	ClearUserCanCreateModpacksManual(userID string) error
	// BulkSetCanCreateModpacks applies one value to every non-admin user and
	// returns the number of rows changed. includeManual=false skips rows an
	// admin set by hand; true overwrites them and clears their marker.
	BulkSetCanCreateModpacks(can bool, includeManual bool) (int64, error)

	// In-panel update feed: per-user acknowledged feed counts (platform,
	// gateway) so the navbar bell badge clears. Missing/legacy rows default to 0.
	GetUserUpdatesSeen(userID string) (version string, err error)
	GetUserTimePreferences(userID string) (timezone, timeFormat string, err error)
	SetUserTimePreferences(userID, timezone, timeFormat string) error
	// The owner's self-set monthly data budget, raw as ParseLimitSetting reads
	// it: "" never set, "unlimited" none, a number of GB.
	GetUserDataBudget(userID string) (string, error)
	SetUserDataBudget(userID, raw string) error
	// MinecraftEulaAccepted reports whether the user has accepted the
	// Minecraft EULA; AcceptMinecraftEula records it (the first time only).
	MinecraftEulaAccepted(userID string) (bool, error)
	AcceptMinecraftEula(userID string) error
	// GetServerTimezone: own is "" when the server inherits; effective is
	// own, else the owner's, else "UTC".
	GetServerTimezone(serverID int) (own, effective string, err error)
	SetServerTimezone(serverID int, timezone string) error
	SetUserUpdatesSeen(userID, version string) error

	// --- Setup wizard ---
	// CountUsers is declared above in the Users block; only CountAdmins is new.
	CountAdmins() (int, error)
	// HasUsers reports whether any user row exists. It is the per-request
	// setup gate, so it must stop at the first row instead of counting.
	HasUsers() (bool, error)
	// CreateFirstAdmin atomically inserts the first admin via a guarded CTE
	// (guard: no admin exists yet). Returns ErrSetupAlreadyComplete when an
	// admin already exists, so the handler can map outcomes to HTTP status
	// codes without parsing strings.
	CreateFirstAdmin(username, passwordHash, totpSecret string) (*models.User, error)
	// CreateAdditionalAdmin unconditionally inserts another admin (break-glass
	// path). Returns ErrUsernameTaken on a username-unique violation.
	CreateAdditionalAdmin(username, passwordHash, totpSecret string) (*models.User, error)
}

// InactiveCandidate is the minimal slice of user data the auto-delete job
// needs to make a decision without fetching the whole row.
type InactiveCandidate struct {
	ID         string
	Username   string
	Email      string
	LastLogin  *time.Time
	HasHistory bool
}

// TicketFilter is the optional filter struct for ListTickets. Zero-value
// means "no filter applied" — every pointer/slice that's nil/empty is
// ignored. Limit is clamped to [1, 200] by the store; 0 falls back to 50.
type TicketFilter struct {
	// Visibility scope — exactly one of these is typically set per request.
	UserID         *string // user's own tickets
	AssignedUserID *string // tickets assigned to a supporter
	AssignedTeam   string  // tickets owned by a team (cross-team visibility scope)
	WatcherUserID  *string // tickets the user is CC'd on
	// Unassigned keeps only tickets with neither a user nor a team.
	Unassigned bool
	// SupportViewer, when set, keeps only what a team-limited supporter may
	// see (canSeeTicket with cross-team off): their own, assigned to them,
	// teamless, or SupportTeam's. In SQL so LIMIT/OFFSET page the visible set.
	SupportViewer *string
	SupportTeam   string

	// Refinements layered on top of the scope.
	Status     []string // include only these statuses
	Priority   []string // include only these priorities
	CategoryID *int
	ServerUUID string
	Region     string

	// Pagination.
	Limit  int
	Offset int
}
