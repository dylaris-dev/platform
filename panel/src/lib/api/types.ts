import { API_URL as API_BASE, getAuthHeader } from './core';
import { handleUnauthorized } from './session';
import type { GatewayBandwidthOverview, BandwidthHistory } from '../bandwidth';

export interface AppModule {
    id: number;
    name: string;
    type: string;
    icon: string;
    url?: string;
    isEnabled: boolean;
    isSystem: boolean;
    position: number;
    accessRole: 'all' | 'admin';
}
export const setModuleAccessRole = (id: number, role: 'all' | 'admin') =>
    fetchAPI(`/modules/${id}/role`, { method: 'PATCH', body: JSON.stringify({ role }) });

export interface User {
    id: string;
    username: string;
    password?: string; // FIX: Allows setting passwords in the form
    email?: string;
    minecraftUsername?: string;
    isAdmin: boolean;
    is2FAEnabled?: boolean;
    createdAt?: string;
    lastUsernameChange?: string;
    // Lifecycle (surfaced for UI badges).
    emailVerifiedAt?: string;
    lastLoginAt?: string;
    deletionStatus?: string;
    // When status === 'pending_deletion', this is the date the
    // auto-delete job will execute. Surfaced in the admin UsersTab so admins
    // can see how urgent a rescue is.
    deletionScheduledAt?: string;
    deletionWarningSentAt?: string;
    // Roles + granular capability flags.
    role?: 'user' | 'support' | 'admin';
    canDeleteServers?: boolean;
    canChangeResources?: boolean;
    supportTeam?: string;
    // Effective ticket rights, on the caller's own profile only. Not derivable
    // from role: a panel role grants them too.
    isSupport?: boolean;
    canManageTickets?: boolean;
    // Per-user modpack authoring gate. Optional for forward-compat
    // with older API responses; the current backend always populates it.
    canCreateModpacks?: boolean;
    // True once an admin set canCreateModpacks by hand. Read-only: it is set as a
    // side effect of the per-user write, and it is what keeps that decision from
    // being flattened by the platform "Open authoring to users" switch.
    canCreateModpacksManual?: boolean;
}

export interface Node {
    id: number;
    name: string;
    address: string;
    token: string;
    status: string;
    lastSeenAt?: string;
    isLocal: boolean;
    tags?: string;
    region?: string;
    linkEnabled?: boolean;
    linkInstances?: number;
    cpusetCpus?: string;
    publicIp?: string;
    privateIps?: string[];
    // lan, docker or overlay per privateIps entry, as the node read it off its
    // interfaces. Absent from a node that does not report it.
    privateIpKinds?: Record<string, string>;
    // Per-server ingress policy: whether this node refuses server-to-server
    // traffic nothing allowed, how many of its servers currently carry the
    // rules, and the one sentence worth showing. Undefined means the node has
    // not reported - which an older node and an offline one both are.
    netPolicy?: boolean;
    netPolicyServers?: number;
    netPolicyNotice?: string;
    /** The host's Docker cannot enforce a server's RAM limit. Absent = fine or not reported. */
    noMemoryLimit?: boolean;
    serverCount?: number;
    // Placement (persisted)
    cpuOvercommitRatio?: number;
    ramOvercommitRatio?: number;
    // Container RAM headroom override in MB; null = the global default.
    ramPaddingMb?: number | null;
    totalCpu?: number;
    totalRamMb?: number;
    // Live (from heartbeat, set by infrastructure overview)
    cpuUsage?: number;
    ramFree?: number;
    ramTotal?: number;
    // Link containers the node counted on its host. Undefined is unknown (no
    // heartbeat), never zero - see lib/linkPresence.
    linkCount?: number;
    // Adoption state. configured=true once an admin set name/region/tags in the
    // panel (DB then wins over the heartbeat env). needsConfiguration=true when
    // the node has no region yet (booted with only a CLUSTER_SECRET).
    configured?: boolean;
    needsConfiguration?: boolean;
    // Optional, non-unique human label, set from the name the node called
    // itself with when it enrolled. Read-only: the node supplies it.
    displayName?: string;
    // Set only for a BYON machine; see lib/nodeKind.
    ownerId?: string | null;
}

// P0b-5 node admission + enroll/recovery tokens.
export interface AdmissionCIDR {
    id: string;
    cidr: string;
    label: string;
    createdAt: string;
}

export interface NodeEnrollToken {
    id: string;
    userId: string;
    label: string;
    createdAt: string;
    expiresAt?: string;
    consumedAt?: string;
}

export interface TabPermissions {
    console: boolean;
    files: boolean;
    config: boolean;
    setup: boolean;
    overview: boolean;
    power: boolean;
    // Newer than the rest: it comes from the resolved players.read, not from a
    // legacy invite blob, which has no such key. A legacy invite carrying
    // `power` maps to players.read on the backend, so those keep the tab.
    players: boolean;
    // Resolved players.manage: whether the Players page actions are accepted.
    // Not a tab, and absent (false) when the member does not hold it.
    playersManage?: boolean;
    // Resolved-only like playersManage. `power` is power.start alone; the other
    // three actions and the Content tab (mods.read) have their own bits.
    mods?: boolean;
    powerStop?: boolean;
    powerRestart?: boolean;
    powerKill?: boolean;
    // Resolved domains.read / domains.write, same kind of bit.
    domains?: boolean;
    domainsWrite?: boolean;
    members: boolean;
    network: boolean;
    backups: boolean;
    inherit: boolean;
}

export interface ServerInvite {
    id: number;
    serverId: number;
    userId: string;
    username: string;
    permissions: TabPermissions;
    invitedBy: string;
    inviterName: string;
    createdAt: string;
}

export interface Server {
    id: number;
    uuid: string;
    name: string;
    nodeId: number;
    nodeName?: string;
    ownerId: string;
    ownerName?: string;
    owner?: string;
    node?: string;
    image?: string;
    port: number;
    memory: number;
    cpuLimit?: number;
    startCommand?: string;
    status: string;
    activeSubServer?: string;
    extraJvmFlags?: string;
    installerType?: string;
    minecraftVersion?: string;
    buildNumber?: string;
    diskLimit?: number;
    hostPort?: number;
    containerPort?: number;
    cpusetCpus?: string;
    cpuPinningMode?: 'shared' | 'auto' | 'manual';
    cpuset?: string;
    nodeAddress?: string;
    // Node reachability for the honest connectivity display (joined from nodes).
    nodeStatus?: string;
    nodeLastSeenAt?: string;
    // Whose machine this server runs on, derived by Core from the node row.
    // The node's owner id is deliberately NOT sent - only the class.
    nodeKind?: 'platform' | 'external' | 'byon';
    serverType?: 'game' | 'proxy';
    proxyId?: number | null;
    // Real player IP forwarding (PROXY v2 through the gateway) for this server.
    proxyProtocol?: boolean;
    createdAt?: string;
    role?: 'owner' | 'invited' | 'admin' | 'inherited' | 'demo';
    /** On an admin's 'admin' row: an invite names this server, so it is filed with the invitations. */
    invitedHere?: boolean;
    permissions?: TabPermissions;
    region?: string;
    // Read-only showcase server (admin-flagged). Non-owner viewers may only read;
    // the panel suppresses write affordances when this is set.
    isDemo?: boolean;
    // Set by Core when the server reads "installing" but nothing is working on
    // it, because the node holding the job is offline. The status stays
    // "installing" - it is still true, and the install resumes on its own when
    // the node returns. This is the explanation, not a different state.
    installStalled?: boolean;
    installStallReason?: string;
    // RAM headroom: the server's own override (null = inherited) and the
    // value its container gets after server -> node -> global resolution.
    ramPaddingMb?: number | null;
    effectiveRamPaddingMb?: number;
    // Memory guard (lib/memoryGuard): what Core does when the node reports the
    // container held near its limit, and the last OOM kill. Absent from an
    // older Core.
    memoryGuardAction?: MemoryGuardAction;
    lastCrashReason?: string | null;
    lastCrashAt?: string | null;
}

export type MemoryGuardAction = 'stop' | 'restart' | 'off';

export interface SftpCredentials {
    host: string;
    port: number;
    username: string;
    path: string;
}

async function fetchAPI(endpoint: string, options: RequestInit = {}) {
    return (await fetchAPIWithStatus(endpoint, options)).body;
}

// fetchAPI plus the HTTP status, for a caller that must not read a refusal
// as a success whatever shape its body has.
async function fetchAPIWithStatus(endpoint: string, options: RequestInit = {}): Promise<{ status: number; body: any }> {
    // No Authorization: the session cookie is sent automatically on these
    // same-origin requests.
    const headers = {
        'Content-Type': 'application/json',
        ...options.headers,
    };

    const res = await fetch(`${API_BASE}${endpoint}`, { ...options, headers });
    return { status: res.status, body: await readAPIBody(res) };
}

async function readAPIBody(res: Response) {
    if (handleUnauthorized(res)) {
        return { success: false, error: 'Session expired', message: 'Session expired' };
    }
    // Some Go handlers send `http.Error(...)` which is text/plain. Trying to
    // parse that as JSON throws an unhelpful SyntaxError and callers lose the
    // server's actual message. Read the body once, parse it if it's JSON, and
    // otherwise wrap the text in a typed-shape envelope so callers can read
    // res.error / res.message uniformly.
    const text = await res.text();
    let parsed: any = null;
    try {
        parsed = text ? JSON.parse(text) : null;
    } catch {
        parsed = null;
    }
    if (parsed !== null) return parsed;
    if (!res.ok) {
        const msg = text.trim() || `Request failed with status ${res.status}`;
        return { success: false, error: msg, message: msg };
    }
    return {};
}

// --- PLATFORM HEALTH (admin Status page) ---
export type HealthStatus = 'up' | 'degraded' | 'down' | 'disabled';

export interface HealthItem {
    name: string;
    status: HealthStatus;
    detail?: string;
}

export interface HealthComponent {
    key: string;
    name: string;
    status: HealthStatus;
    detail?: string;
    reason?: string;
    items?: HealthItem[];
    /**
     * Machine-readable failure class, where the component has one. `status`
     * cannot carry this: two components can both be `down` for reasons that
     * need entirely different fixes, and a free-text `reason` is not something
     * the UI can branch on. Only the Redis component sets it today
     * (core/database/rediserror.go RedisFailure.Slug). Absent means the
     * component reports no classification and the card shows detail and reason
     * alone.
     */
    cause?: string;
}

export interface SystemHealth {
    overall: 'healthy' | 'degraded' | 'down';
    components: HealthComponent[];
    checkedAt: string;
}

export const getSystemHealth = (): Promise<{ success: boolean; health: SystemHealth }> =>
    fetchAPI('/admin/health');

// --- MODULES ---
export const getModules = () => fetchAPI('/modules');
export const createModule = (data: Partial<AppModule>) => fetchAPI('/modules', { method: 'POST', body: JSON.stringify(data) });
export const deleteModule = (id: number) => fetchAPI(`/modules/${id}`, { method: 'DELETE' });
export const toggleModule = (id: number, isEnabled: boolean) => fetchAPI(`/modules/${id}/toggle`, { method: 'PATCH', body: JSON.stringify({ isEnabled }) });
export const updateModulePosition = (id: number, position: number) => fetchAPI(`/modules/${id}/position`, { method: 'PATCH', body: JSON.stringify({ position }) });

// --- USERS ---
/** The acting administrator's own credential, asked for again before an action
 *  that hands somebody durable access. Nested rather than flat because on these
 *  routes "password" already means the password being SET - one word cannot
 *  mean both the credential being set and the credential being proven.
 *  See components/ui/ReauthDialog for what collects it. */
export interface Reauth { password: string; code: string }
export const getUsers = () => fetchAPI('/users');
/** Core asks for the reauth block only when the new account would be
 *  PRIVILEGED (admin, support, or a permission flag); an ordinary account holds
 *  nothing until something is granted to it. Sending it always is simpler than
 *  mirroring that rule here and costs nothing when it is not needed. */
export const createUser = (data: Partial<User>, reauth?: Reauth) =>
    fetchAPI('/users', { method: 'POST', body: JSON.stringify({ ...data, reauth }) });
export const deleteUser = (id: string, reauth?: Reauth) =>
    fetchAPI(`/users/${id}`, { method: 'DELETE', body: JSON.stringify({ reauth }) });
export const cancelUserDeletion = (id: string) => fetchAPI(`/admin/users/${id}/cancel-deletion`, { method: 'POST' });
export const setUserRole = (id: string, role: 'user' | 'support' | 'admin', reauth?: Reauth) =>
    fetchAPI(`/admin/users/${id}/role`, { method: 'PUT', body: JSON.stringify({ role, reauth }) });
/** Change an account's address. Core stores it UNVERIFIED and sends a
 *  verification when the policy requires one, because an admin typing an address
 *  has not shown that anyone reads it - and the reset link aims there. */
export const setUserEmail = (id: string, email: string, reauth?: Reauth) =>
    fetchAPI(`/admin/users/${id}/email`, { method: 'PATCH', body: JSON.stringify({ email, reauth }) });
export const setUserPermissions = (
    id: string,
    data: { canDeleteServers: boolean; canChangeResources: boolean; supportTeam?: string },
    reauth?: Reauth,
) => fetchAPI(`/admin/users/${id}/permissions`, { method: 'PUT', body: JSON.stringify({ ...data, reauth }) });

// Maintenance API
export interface MaintenanceState {
    active: boolean;
    title: string;
    message: string;
    expectedEnd: string;
    blockLevel: 'off' | 'banner_only' | 'block_writes' | 'block_all';
}
export const getMaintenance = () => fetchAPI('/maintenance');
export const saveMaintenance = (state: MaintenanceState) =>
    fetchAPI('/admin/maintenance', { method: 'PUT', body: JSON.stringify(state) });
export const resetUserPassword = (id: string, password: string, reauth?: Reauth) =>
    fetchAPI(`/users/${id}/password`, { method: 'PUT', body: JSON.stringify({ password, reauth }) });
export const getUserRouteLimit = (id: string) => fetchAPI(`/users/${id}/route-limit`);
export const setUserRouteLimit = (id: string, data: { mode: string; maxRoutes: number }) => fetchAPI(`/users/${id}/route-limit`, { method: 'PUT', body: JSON.stringify(data) });

// --- NODES ---
export interface CpuCore { id: number; type: 'P' | 'E' | 'standard'; sibling: number; maxClockMHz: number; cacheGroup: number; l3KB: number; }
export interface NodeCpuTopology { logicalCount: number; physicalCount: number; hybrid: boolean; cores: CpuCore[]; scannedAt: number; }
// Returns { success, topology: NodeCpuTopology | null, load: { [coreId]: number }, suggested? }.
// With a limit, `suggested` is the cpuset Core's allocator would give that
// server (its own pin left out of the load), for a manual pin to start from.
export const getNodeCpu = (nodeId: number, suggest?: { limit: number; serverId?: number }) =>
    fetchAPI(`/nodes/${nodeId}/cpu${suggest && suggest.limit > 0 ? `?limit=${suggest.limit}${suggest.serverId ? `&server=${suggest.serverId}` : ''}` : ''}`);
// How a node picks a storage path for NEW servers. "auto" takes the path with
// the most free space; "manual" walks `order` and takes the first usable path.
// Paths missing from `order` are tried last, so a disk added later needs no edit.
// Existing servers never move: their path is pinned at creation time.
export interface StoragePlacement { mode: 'auto' | 'manual'; order: string[]; }
// Returns { success, storage: StorageInfo[], placement: StoragePlacement }.
export const getNodeStorage = (nodeId: number) => fetchAPI(`/nodes/${nodeId}/storage`);
// Returns { success, nodeId, grpcTlsFingerprint }.
// The secret-free BYON deploy bundle for an already-enrolled node.
export const getNodeDeployBundle = (nodeId: number) => fetchAPI(`/nodes/${nodeId}/deploy-bundle`);

/**
 * `scope` narrows the list to one kind of machine:
 *   'external' - the operator's own machines outside the swarm. Admin only;
 *                Core answers 403 to anyone else, so this is not a UI-side rule.
 *   'byon'     - machines the CALLER brought. Owner-scoped for everyone, admins
 *                included: it answers "your machines", and an admin's own are
 *                not the fleet's. The unscoped call is how an admin sees all.
 *   'fleet'    - the machines the OPERATOR runs: platform and external, never a
 *                customer's. Admin only. This is what an administration screen
 *                wants, because Configure and Reset pairing have no meaning on
 *                hardware somebody else owns.
 * Omitted returns everything the caller may see, which is what the node pickers
 * elsewhere in the panel want.
 */
export const getNodes = (scope?: 'external' | 'byon' | 'placement' | 'fleet') =>
    fetchAPI(scope ? `/nodes?scope=${scope}` : '/nodes');
export const createNode = (data: Partial<Node>) => fetchAPI('/nodes', { method: 'POST', body: JSON.stringify(data) });
export const getNodeServers = (id: number) => fetchAPI(`/nodes/${id}/servers`);
export const forceDeleteNode = (id: number) => fetchAPI(`/nodes/${id}/force`, { method: 'DELETE' });
export const setNodeStoragePlacement = (id: number, placement: StoragePlacement) =>
    fetchAPI(`/nodes/${id}/storage-placement`, { method: 'PUT', body: JSON.stringify(placement) });

// How a node's backups yield to players. null = not set: no uplink means the
// node's NODE_UPLINK_MBIT, else no slowing down; no read cap means none.
// None of them is ever 0 - a zero rate would hang the backup.
export interface NodeBackupThrottle {
    uplinkMbit: number | null;
    readMBps: number | null;
    spoolEnabled: boolean;
    /** Largest server, uncompressed, that is spooled; larger ones upload directly. */
    spoolMaxGB: number;
}
/** What the node reports about itself; all null for an older or offline node. */
export interface NodeBackupEnv {
    uplinkMbit: number | null;
    spoolDir: string | null;
    spoolFreeBytes: number | null;
}
export interface NodeBackupThrottleResponse {
    success: boolean;
    message?: string;
    throttle?: NodeBackupThrottle;
    node?: NodeBackupEnv;
}
// mine: the caller's own BYON machine, through /me, which answers to its owner.
export const getNodeBackupThrottle = (id: number, mine = false): Promise<NodeBackupThrottleResponse> =>
    fetchAPI(`${mine ? '/me' : ''}/nodes/${id}/backup-throttle`);
export const setNodeBackupThrottle = (id: number, t: NodeBackupThrottle, mine = false): Promise<NodeBackupThrottleResponse> =>
    fetchAPI(`${mine ? '/me' : ''}/nodes/${id}/backup-throttle`, { method: 'PUT', body: JSON.stringify(t) });
// The fleet-wide default a node uses when it has no policy of its own. Returns
// { success, placement, paths } - paths is every path ANY node reports, since
// no single node's list describes the fleet.
export const getFleetStoragePlacement = () => fetchAPI('/settings/storage-placement');
export const setFleetStoragePlacement = (placement: StoragePlacement) =>
    fetchAPI('/settings/storage-placement', { method: 'PUT', body: JSON.stringify(placement) });
// Set the node's container CPU pool (which host cores its containers may use).
// "" clears the restriction (all cores allowed).
export const updateNodeCpuset = (id: number, cpusetCpus: string) =>
    fetchAPI(`/nodes/${id}`, { method: 'PUT', body: JSON.stringify({ cpusetCpus }) });

// --- SERVERS ---
export const getServers = () => fetchAPI('/servers');
export const createServer = (data: any) => fetchAPI('/servers', { method: 'POST', body: JSON.stringify(data) });
export const deleteServer = (id: number) => fetchAPI(`/servers/${id}`, { method: 'DELETE' });
export const deleteSubServer = (id: number, subServerName: string) => fetchAPI(`/servers/${id}/sub-servers/${encodeURIComponent(subServerName)}`, { method: 'DELETE' });
export const serverPower = (id: number, action: string) => fetchAPI(`/servers/${id}/power`, { method: 'POST', body: JSON.stringify({ action }) });
// Seconds remaining on the post-install cooldown. Reads the same Redis TTL
// the backend's PowerAction handler enforces, so the UI shows the truth.
export const getInstallCooldown = (id: number): Promise<{ success: boolean; seconds: number }> =>
    fetchAPI(`/servers/${id}/install-cooldown`);
export const setupServer = (id: number, data: any) => fetchAPI(`/servers/${id}/setup`, { method: 'POST', body: JSON.stringify(data) });
// Whether the caller has accepted the Minecraft EULA. Setup asks once, and the
// acceptance itself rides on the next setupServer call (acceptMinecraftEula).
export const getMinecraftEulaStatus = (): Promise<{ success: boolean; accepted?: boolean }> =>
    fetchAPI('/auth/minecraft-eula');

/**
 * Change the Java image and the JVM flags WITHOUT reinstalling.
 *
 * setupServer re-runs the installer over the server directory, which is right
 * when the install is actually changing and destructive when it is not. This is
 * the non-destructive half: the node rebuilds the start command from what is
 * already on disk and recreates the container around it, leaving the server in
 * whatever run state it was in.
 */
export const updateServerRuntime = (
    id: number,
    data: { javaImage: string; extraJvmFlags: string },
): Promise<{ success: boolean; warning?: string; message?: string }> =>
    fetchAPI(`/servers/${id}/runtime`, { method: 'PATCH', body: JSON.stringify(data) });
export const switchSubServer = (id: number, subServerName: string) => fetchAPI(`/servers/${id}/switch`, { method: 'POST', body: JSON.stringify({ subServerName }) });
export const getSftpCredentials = (id: number) => fetchAPI(`/servers/${id}/sftp-credentials`);

// --- STORAGE MIGRATION ---
export interface StoragePathInfo {
    path: string;
    total_bytes: number;
    free_bytes: number;
    used_bytes: number;
    server_count: number;
}

export const getServerStoragePath = (id: number) => fetchAPI(`/servers/${id}/storage-path`);
export const migrateServerStorage = (id: number, targetPath: string) =>
    fetchAPI(`/servers/${id}/migrate-storage`, { method: 'POST', body: JSON.stringify({ targetPath }) });

// --- SERVER NAME / RESOURCES ---
export const updateServerName = (id: number, name: string) =>
    fetchAPI(`/servers/${id}/name`, { method: 'PATCH', body: JSON.stringify({ name }) });

// Metadata-only declare (no reinstall): persists installerType/minecraftVersion/
// buildNumber for an imported/uploaded server so the Content tab's loader/
// version auto-filtering starts working. See core DeclareServerLoaderMetadata.
export const declareServerLoaderMetadata = (
    id: number,
    installerType: string,
    minecraftVersion: string,
    buildNumber?: string,
) => fetchAPI(`/servers/${id}/loader-metadata`, {
    method: 'PATCH',
    body: JSON.stringify({ installerType, minecraftVersion, buildNumber: buildNumber || '' }),
});

export const updateServerResources = (
    id: number,
    ram: number,
    cpuLimit: number,
    diskLimit: number,
    ports?: { hostPort?: number; containerPort?: number },
    cpusetCpus?: string,
    // CPU pinning. Omit to leave pinning unchanged. For mode 'manual' the
    // cpuset is sent; for 'auto'/'shared' the backend ignores it.
    pinning?: { mode: 'shared' | 'auto' | 'manual'; cpuset?: string },
    // From ramPaddingPatch: absent leaves the RAM headroom override unchanged.
    ramPadding?: { ramPaddingMb?: number; resetRamPadding?: true },
    // From memoryGuardPatch: absent leaves the out-of-memory action unchanged.
    memoryGuard?: { memoryGuardAction: MemoryGuardAction },
) => fetchAPI(`/servers/${id}/resources`, {
    method: 'PATCH',
    body: JSON.stringify({
        ram, cpuLimit, diskLimit,
        ...ports,
        ...(cpusetCpus !== undefined ? { cpusetCpus } : {}),
        ...(pinning !== undefined ? { cpuPinningMode: pinning.mode } : {}),
        ...(pinning !== undefined && pinning.cpuset !== undefined ? { cpuset: pinning.cpuset } : {}),
        ...ramPadding,
        ...memoryGuard,
    }),
});

export const sendConsoleCommand = (id: number, command: string) =>
    fetchAPI(`/servers/${id}/console/command`, { method: 'POST', body: JSON.stringify({ command }) });

// --- PROXY LINKING ---
export const linkServerToProxy = (serverId: number, proxyId: number) =>
    fetchAPI(`/servers/${serverId}/proxy`, { method: 'PUT', body: JSON.stringify({ proxyId }) });
export const unlinkServerFromProxy = (serverId: number) =>
    fetchAPI(`/servers/${serverId}/proxy`, { method: 'DELETE' });

// --- BACKUPS ---
// 'connection' references a saved storage connection instead of carrying its
// own credentials, so rotating that connection updates every subsystem using it.
export type BackupProvider = 'local' | 's3' | 'node-local' | 'shared' | 'core-storage' | 'connection';

// Config blob for the 'connection' provider. Holds no credentials on purpose.
export interface BackupConnectionConfig {
    connectionId: number;
    /** Key prefix inside the bucket. Defaults to "server-backups" server-side. */
    prefix?: string;
}

export interface BackupStorage {
    id: number;
    name: string;
    provider: BackupProvider;
    config: Record<string, unknown>;
    isDefault: boolean;
    createdAt?: string;
    /**
     * True when an s3 secret is stored. The secret itself is never returned by
     * the API (redacted server-side), so the edit form shows the field empty
     * and leaving it blank keeps the stored secret.
     */
    secretSet?: boolean;
    /**
     * Most a backup may upload to this storage, in Mbit/s, from any node and
     * whether anyone plays or not. null is no cap; never 0 (it would hang).
     */
    uploadCapMbit?: number | null;
}

// Global backup-mode + quota config (persisted server-side under
// backup.mode / backup.quota_per_server_gb / backup.share_quota_with_server).
// The mode picks which provider the panel exposes as creatable; per-instance
// credentials still live in the BackupStorage rows above.
export interface BackupConfig {
    mode: 'shared' | 's3' | 'node-local';
    // null = no cap, 0 = none (node-local backups not allowed), n = the cap.
    quotaPerServerGb: number | null;
    // What the PLATFORM holds for a server owner who bought nothing. Applies in
    // every mode, unlike quotaPerServerGb above, which bounds one server's
    // folder on one node's disk.
    defaultUserQuotaGb: number | null;
    shareQuotaWithServer: boolean;
    // How backups yield to players, on every node: the share of a node's
    // uplink kept for players (0-90), and how many minutes world saving may
    // stay off before the pacing gives way (null = no ceiling, 0 = never pace
    // while saving is off).
    throttleHeadroomPct: number;
    throttleSaveOffMaxMin: number | null;
}

export const getBackupConfig = (): Promise<{ success: boolean; settings?: BackupConfig }> =>
    fetchAPI('/settings/backup');
export const saveBackupConfig = (cfg: BackupConfig): Promise<{ success: boolean; message?: string }> =>
    fetchAPI('/settings/backup', { method: 'POST', body: JSON.stringify(cfg) });

// Per-server backup-folder usage (bytes on disk, archive count). Used by
// the Overview tab to render a separate or combined storage bar when the
// global backup.mode is "node-local". `degraded` is true when the Node
// couldn't be reached — the UI uses that to suppress the row instead of
// rendering misleading zeros.
export interface BackupUsage {
    success: boolean;
    usedBytes: number;
    count: number;
    degraded?: boolean;
}
export const getBackupUsage = (serverId: number): Promise<BackupUsage> =>
    fetchAPI(`/servers/${serverId}/backup-usage`);
export interface BackupJob {
    id: number;
    serverId: number;
    subServer?: string | null;
    name: string;
    schedule: string;             // see lib/backupSchedule.ts
    timezone?: string;            // IANA zone the schedule is read in
    includePatterns: string[];
    excludePatterns: string[];
    retentionCount: number;
    storageId?: number | null;
    enabled: boolean;
    lastRunAt?: string | null;
    nextRunAt?: string | null;
    // Newest scheduled slot that did not run; current while newer than lastRunAt.
    lastSkipAt?: string | null;
    lastSkipReason?: string | null;
    // Successful runs the job keeps right now, and their total size.
    keptRuns?: number;
    keptBytes?: number;
    createdAt?: string;
}
export interface BackupRun {
    id: number;
    jobId: number;
    startedAt: string;
    completedAt?: string | null;
    status: 'running' | 'success' | 'failed';
    sizeBytes: number;
    storageKey: string;
    errorMessage: string;
    // Whether a restore overlays; absent from a Core before it said so.
    partial?: boolean;
}

export const listBackupStorages = (): Promise<{ success: boolean; storages?: BackupStorage[] }> =>
    fetchAPI('/backup-storages');
// message carries the server's reason on a rejected write (409 for a duplicate
// name, 404 for a storage that no longer exists). Declared so the UI can show
// it instead of a bare "Save failed."
export const createBackupStorage = (s: Partial<BackupStorage>): Promise<{ success: boolean; id?: number; message?: string }> =>
    fetchAPI('/backup-storages', { method: 'POST', body: JSON.stringify(s) });
export const updateBackupStorage = (id: number, s: Partial<BackupStorage>): Promise<{ success: boolean; message?: string }> =>
    fetchAPI(`/backup-storages/${id}`, { method: 'PATCH', body: JSON.stringify(s) });
export const deleteBackupStorage = (id: number): Promise<{ success: boolean; message?: string }> =>
    fetchAPI(`/backup-storages/${id}`, { method: 'DELETE' });
// The signal is how the shared test lifecycle (lib/connectionTest.ts) stops
// waiting. `stage` says whether the endpoint answered at all - a dead endpoint
// and a rejected key are different problems and no longer share a message.
export const testBackupStorage = (id: number, signal?: AbortSignal): Promise<{ success: boolean; stage?: string; message?: string; warning?: string }> =>
    fetchAPI(`/backup-storages/${id}/test`, { method: 'POST', signal });

// --- STORAGE CONNECTIONS ---
// Named, reusable storage backends (currently s3) that any feature can
// reference instead of re-entering credentials. The secret access key lives
// encrypted server-side in its own column and is never returned by the API.

export interface StorageConnectionConfig {
    endpoint?: string;
    region?: string;
    bucket?: string;
    forcePathStyle?: boolean;
    prefix?: string;
}

export interface StorageConnection {
    id: number;
    name: string;
    provider: 's3';
    config: StorageConnectionConfig;
    accessKey: string;
    createdAt?: string;
    updatedAt?: string;
    /**
     * True when a secret is stored. The secret itself is never returned by the
     * API, so the edit form shows the field empty; leaving it blank keeps the
     * stored secret.
     */
    secretSet?: boolean;
}

// Write payload: the secret is sent separately (write-only) and omitted on an
// edit that keeps the existing one.
export interface StorageConnectionInput {
    name: string;
    provider: 's3';
    config: StorageConnectionConfig;
    accessKey: string;
    secretAccessKey?: string;
    /** Confirms moving a connection something uses; Core answers 409 code connection_in_use without it. */
    relocate?: boolean;
}

export const listStorageConnections = (): Promise<{ success: boolean; connections?: StorageConnection[] }> =>
    fetchAPI('/storage-connections');
// message: see createBackupStorage - same 409/404 reasons apply here.
export const createStorageConnection = (c: StorageConnectionInput): Promise<{ success: boolean; id?: number; message?: string }> =>
    fetchAPI('/storage-connections', { method: 'POST', body: JSON.stringify(c) });
export const updateStorageConnection = (id: number, c: StorageConnectionInput): Promise<{ success: boolean; message?: string; code?: string }> =>
    fetchAPI(`/storage-connections/${id}`, { method: 'PATCH', body: JSON.stringify(c) });
export const deleteStorageConnection = (id: number): Promise<{ success: boolean; message?: string }> =>
    fetchAPI(`/storage-connections/${id}`, { method: 'DELETE' });
export const testStorageConnection = (id: number, signal?: AbortSignal): Promise<{ success: boolean; ok?: boolean; stage?: string; message?: string }> =>
    fetchAPI(`/storage-connections/${id}/test`, { method: 'POST', signal });

// Test a connection that has NOT been saved, from inside the dialog.
//
// `id` names the saved connection whose stored secret may be borrowed when the
// form leaves the secret field blank. The server only allows that when the
// endpoint, bucket and access key are unchanged - otherwise it would be a way to
// point somebody else's credential at a host of your choosing. Pass 0 for a new
// connection, which then has to carry its own secret.
export const testDraftStorageConnection = (
    c: StorageConnectionInput & { id: number },
    signal?: AbortSignal,
): Promise<{ success: boolean; ok?: boolean; stage?: string; message?: string }> =>
    fetchAPI('/storage-connections/test', { method: 'POST', body: JSON.stringify(c), signal });

export const listBackupJobs = (serverId: number): Promise<{ success: boolean; jobs?: BackupJob[] }> =>
    fetchAPI(`/servers/${serverId}/backup-jobs`);
export const createBackupJob = (serverId: number, j: Partial<BackupJob>): Promise<{ success: boolean; id?: number; message?: string }> =>
    fetchAPI(`/servers/${serverId}/backup-jobs`, { method: 'POST', body: JSON.stringify(j) });
export const updateBackupJob = (jobId: number, j: Partial<BackupJob>): Promise<{ success: boolean; message?: string }> =>
    fetchAPI(`/backup-jobs/${jobId}`, { method: 'PATCH', body: JSON.stringify(j) });
// The next runs of a schedule before it is saved; Core owns the grammar and
// the daylight-saving rule, so the preview cannot disagree with the scheduler.
export const previewBackupSchedule = (schedule: string, timezone: string): Promise<{ success: boolean; valid?: boolean; error?: string; nextRuns?: string[]; message?: string }> =>
    fetchAPI('/backup-schedules/preview', { method: 'POST', body: JSON.stringify({ schedule, timezone }) });
export const deleteBackupJob = (jobId: number): Promise<{ success: boolean }> =>
    fetchAPI(`/backup-jobs/${jobId}`, { method: 'DELETE' });
// message is declared because Core sends one on every refusal here (quota
// reached, no storage configured, node unreachable) and a type without it
// makes the reason unreachable at the call site - which is how "Run Now"
// ended up silently doing nothing.
export const triggerBackupJob = (jobId: number): Promise<{ success: boolean; runId?: number; message?: string }> =>
    fetchAPI(`/backup-jobs/${jobId}/trigger`, { method: 'POST' });
export const listBackupRuns = (jobId: number): Promise<{ success: boolean; runs?: BackupRun[] }> =>
    fetchAPI(`/backup-jobs/${jobId}/runs`);
export const deleteBackupRun = (runId: number): Promise<{ success: boolean }> =>
    fetchAPI(`/backup-runs/${runId}`, { method: 'DELETE' });
export const restoreBackupRun = (runId: number): Promise<{ success: boolean; message?: string; restoreId?: number }> =>
    fetchAPI(`/backup-runs/${runId}/restore`, { method: 'POST' });

export interface BackupRestore {
    id: number;
    runId: number;
    serverId: number;
    requestedBy?: string | null;
    requestedAt: string;
    completedAt?: string | null;
    status: 'queued' | 'running' | 'success' | 'failed';
    errorMessage: string;
    /** Set at response time, not stored: still queued while the node that would
     *  run it is gone. The status stays "queued" because the job sits on the
     *  node's durable stream and really does resume - so this explains the wait
     *  rather than declaring a failure. */
    stalled?: boolean;
    stallReason?: string;
}
export const listBackupRestores = (serverId: number): Promise<{ success: boolean; restores?: BackupRestore[] }> =>
    fetchAPI(`/servers/${serverId}/backup-restores`);
export const backupDownloadUrl = (runId: number) => {
    // A plain anchor cannot send an Authorization header, which is why this
    // used to carry ?token=. It no longer needs to: the link is same-origin, so
    // the browser attaches the session cookie by itself.
    return `${API_BASE}/backup-runs/${runId}/download`;
};

export interface ProxyEndpoint {
    serverId: number;
    serverName: string;
    proxyId: number;
    proxyUuid: string;
    ip: string;
    hostname: string;
}
export const getProxyEndpoint = (serverId: number): Promise<{ success: boolean; endpoints?: ProxyEndpoint[] }> =>
    fetchAPI(`/servers/${serverId}/proxy-endpoint`);


// --- FILE MANAGER SETTINGS ---
// On the platform limit convention: null is no limit, 0 refuses the transfer,
// n is the ceiling in bytes. They used to be plain numbers whose enforcement
// guarded on `> 0`, so a stored 0 meant "use the default" and neither extreme
// was reachable from the screen.
export interface FileManagerSettings {
    adminUploadLimit: number | null;
    adminDownloadLimit: number | null;
    userUploadLimit: number | null;
    userDownloadLimit: number | null;
}
export const getFileManagerSettings = () => fetchAPI('/settings/filemanager');
export const saveFileManagerSettings = (data: FileManagerSettings) => fetchAPI('/settings/filemanager', { method: 'POST', body: JSON.stringify(data) });
export const getUserLimits = () => fetchAPI('/settings/filemanager/limits');

// --- STATS ---
export interface ServerStats {
    ts: number;
    cpu: number;
    cpuLimit: number;
    memUsed: number;
    memLimit: number;
    // Post-GC live JVM heap size in MB. Populated by the log-shipper's
    // GC log parser; absent on Java 8 (which can't emit -Xlog), or for
    // the first few seconds of a fresh boot before the JVM has GC'd.
    // When present this is the "real" memory usage that fluctuates with
    // GC cycles; memUsed is the container-level metric that always
    // reads near Xmx because the heap is pre-committed.
    javaHeapUsed?: number | null; // history sends null for "not measured"
    players: number;
    maxPlayers: number;
    motd: string;
}

export interface DiskUsage {
    total: number;
    limit: number;
    subServers: Record<string, number>;
    warning?: '' | '80' | '90' | 'full';
    // Whether `limit` is actually ENFORCED, or only recorded. Project quotas
    // need xfs or ext4; on NFS, CIFS or a Docker Desktop bind mount from a
    // Windows host the number is stored and nothing holds a server to it.
    //
    // Optional on purpose: a node that predates the field sends nothing, and
    // `undefined` must not be read as "not enforced" or every server would carry
    // the warning until the whole fleet is updated. Only an explicit false means
    // the node said so.
    enforceable?: boolean;
    // The file count and its limit, and reason "files" when they, not the
    // bytes, set `warning`. Sent only by a node with inode limits.
    inodes?: number;
    inodeLimit?: number;
    reason?: 'files';
}

export const getStatsHistory = (id: number, range?: string) =>
    fetchAPI(`/servers/${id}/stats/history${range ? `?range=${range}` : ''}`);

export const getDiskUsage = (id: number) => fetchAPI(`/servers/${id}/stats/disk`);

/** One core a pinned server runs on. id and shared reach admins only. */
export interface CoreLoad {
    index: number;
    id?: number;
    load: number;
    shared?: boolean;
}
export interface ServerCoreLoad {
    cores: CoreLoad[];
    exclusive: boolean;
}
export const getServerCoreLoad = (id: number): Promise<ServerCoreLoad> => fetchAPI(`/servers/${id}/stats/cores`);

/** Players connected through the gateway, by server id, as the edges count them.
 *  `editions` (Java and Bedrock per server id) comes only from the managed gateway. */
export const getGatewayPlayers = (): Promise<{
    players?: Record<string, number>;
    editions?: Record<string, { java: number; bedrock: number }>;
}> => fetchAPI('/servers/players');

// --- SERVER SETTINGS ---
export interface ServerLimitSettings {
    // null = no cap, 0 = none may be created, n = the cap.
    maxSubServers: number | null;
    // Same convention: scheduled tasks one server may hold.
    maxScheduledTasks: number | null;
}
export const getServerSettings = () => fetchAPI('/settings/servers');
export const saveServerSettings = (data: ServerLimitSettings) => fetchAPI('/settings/servers', { method: 'POST', body: JSON.stringify(data) });

// --- FEATURE SETTINGS ---
export interface FeatureSettings {
    proxyEnabled: boolean;
}
export const getFeatureSettings = () => fetchAPI('/settings/features');
export const saveFeatureSettings = (data: FeatureSettings) => fetchAPI('/settings/features', { method: 'POST', body: JSON.stringify(data) });

// --- GATEWAY ---
export interface GatewayLink {
    ID: number;
    name: string;
    token: string;
    enabled: boolean;
    is_system: boolean;
    node_id?: string;
    online: boolean;
}

export interface EdgeStats {
    cpu: number;
    ram_used: number;
    ram_total: number;
    ram_pct: number;
    rx_speed: number;
    tx_speed: number;
    active_tokens: number;
    active_mc_streams: number;
}

export interface GatewayEdge {
    edge_id: string;
    name: string;
    ip: string;
    private_ip: string;
    service_port: string;
    splice_port: string;
    status: string;
    region?: string;
    // splice_version = the RUNNING splice sidecar on this edge; splice_version_latest
    // = the LATEST available splice (baked into the edge's rolling :latest image).
    // Compared per region to flag a pending, deliberately-scheduled splice bump.
    // Empty when a pre-versioning edge/splice is deployed.
    splice_version?: string;
    splice_version_latest?: string;
    // The IMAGE the splice container runs, and the image SPLICE_IMAGE resolves
    // to. The version pair above cannot answer "is the running splice the
    // pinned one": a tag deleted from the registry frees the name for a later
    // build, so two different images report the same version. Empty means the
    // edge could not tell - never read two empties as agreement.
    splice_image_running?: string;
    splice_image_available?: string;
    stats?: EdgeStats;
}

export interface GatewayRoute {
    // domain is the unique identity — routes live in Redis as
    // route:{domain} and have no integer ID. Use it as the React key
    // and as the URL segment when deleting.
    domain: string;
    target_ip: string;
    target_port: number;
    link_id?: number;
    link?: GatewayLink;
    server_uuid?: string;
    server_id?: number;
    owner_id?: string;
    owner_name?: string;
    server_name?: string;
    link_name?: string;
    proxy_protocol?: boolean;
    core_owned?: boolean;
    suspended?: boolean;
    suspendedReason?: string;
}

export interface GatewayLog {
    id: number;
    timestamp: string;
    level: string;
    source: string;
    message: string;
}

export interface ServiceError {
    timestamp: string;
    level: string;
    source: string;
    message: string;
}

/**
 * Address caps per scope. Each follows the platform convention:
 * null = no limit, 0 = none, n = the cap. See LimitField.
 *
 * These were plain numbers where -1 meant unlimited, which could not express
 * "none" - while the help text under the very same inputs already promised
 * "0 = zero routes allowed". The UI was right and the wire format could not
 * carry it.
 */
export interface GatewayLimits {
    global: number | null;
    userDefault: number | null;
    portMcEnabled: boolean;
}

export type HosterValidation = 'letters' | 'alphanumeric' | 'dns';

export interface HosterDomain {
    domain: string;
    validation: HosterValidation;
}

export interface GatewaySettings {
    limits: GatewayLimits;
    hosterDomains: HosterDomain[];
    customDomainsEnabled: boolean;
    cnameTarget: string;
    // Reserved leftmost labels users may not register as a route (e.g. admin, dylaris).
    blockedRoutePrefixes: string[];
    // Routes one account may hold on its own domains. null = no limit, 0 = none.
    maxCustomDomains: number | null;
}

export interface GatewayRouteOptions {
    success: boolean;
    hosterDomains: HosterDomain[];
    customDomainsEnabled: boolean;
    cnameTarget: string;
}

// Gateway Admin API (read-only for links/edges — they auto-register via Redis)
export const getGatewayRoutes = () => fetchAPI('/gateway/routes');
export const suspendGatewayRoute = (domain: string, reason: string) =>
    fetchAPI(`/gateway/routes/${encodeURIComponent(domain)}/suspend`, { method: 'POST', body: JSON.stringify({ reason }) });
export const unsuspendGatewayRoute = (domain: string) =>
    fetchAPI(`/gateway/routes/${encodeURIComponent(domain)}/unsuspend`, { method: 'POST' });
export const deleteGatewayRoute = (domain: string) => fetchAPI(`/gateway/routes/${encodeURIComponent(domain)}`, { method: 'DELETE' });

// Bulk route operations (admin)
export interface RouteSuffix {
    suffix: string;
    count: number;
    depth: number; // 1 = apex (one dot), 2 = parent (two dots)
}
export const getRouteSuffixes = (): Promise<{ success: boolean; suffixes: RouteSuffix[] }> =>
    fetchAPI('/gateway/routes/suffixes');
export const bulkDeleteRoutesBySuffix = (suffix: string): Promise<{ success: boolean; deleted: number; failed: number; suffix: string; message?: string }> =>
    fetchAPI('/gateway/routes/bulk-delete', { method: 'POST', body: JSON.stringify({ suffix }) });
export const triggerGatewaySync = () => fetchAPI('/gateway/sync', { method: 'POST' });

export const getGatewaySettings = () => fetchAPI('/settings/gateway');
export const saveGatewaySettings = (data: GatewaySettings) => fetchAPI('/settings/gateway', { method: 'POST', body: JSON.stringify(data) });

// --- PLACEMENT / SCHEDULING ---
export interface PlacementSettings {
    cpuOvercommitDefault: number;
    ramOvercommitDefault: number;
    diskBufferGb: number;
    rebalanceEnabled: boolean;
    rebalanceThreshold: number;
    portMode: 'sequential' | 'random';
    containerPort: number;
    // Per-container process/thread cap (cgroup pids). 0 = unlimited.
    pidsLimit: number;
    // Per-container blkio relative weight (10–1000). 0 = off. Scheduler-dependent.
    ioWeight: number;
    // What happens when a placement would eat into the disk buffer: "soft"
    // places it anyway and reports it, "hard" refuses. Governs ADMISSION only -
    // it never stops an already-running server from writing.
    diskEnforcement: 'soft' | 'hard';
    // PROJECTED fill levels (written + still promised, over total) at which a
    // storage path is flagged in the panel.
    diskWarnPercent: number;
    diskCriticalPercent: number;
    // Global container RAM headroom in MB (memory on top of the booked RAM).
    ramPaddingMb: number;
}
export interface NodeCandidate {
    nodeId: number;
    nodeName: string;
    available: boolean;
    reason: string;
    score: number;
    allocRamMb: number;
    allocCpu: number;
    totalRamMb: number;
    totalCpu: number;
    overcommitRam: number;
    overcommitCpu: number;
    serverCount: number;
}
export interface PickNodeResponse {
    success: boolean;
    picked?: NodeCandidate;
    candidates: NodeCandidate[];
    reason: string;
}
export const getPlacementSettings = () => fetchAPI('/settings/placement');
export const savePlacementSettings = (data: PlacementSettings) =>
    fetchAPI('/settings/placement', { method: 'POST', body: JSON.stringify(data) });
export const getAvailableTags = (): Promise<{ success: boolean; tags: string[] }> =>
    fetchAPI('/placement/tags');
export const pickNode = (data: { tags?: string[]; tag?: string; nodeId?: number; ramMb: number; cpuCores: number; diskGb: number; ramPaddingMb?: number }): Promise<PickNodeResponse> =>
    fetchAPI('/placement/pick', { method: 'POST', body: JSON.stringify(data) });
export const setNodePlacement = (nodeId: number, data: { cpuOvercommitRatio: number; ramOvercommitRatio: number; ramPaddingMb?: number | null }) =>
    fetchAPI(`/nodes/${nodeId}/placement`, { method: 'PUT', body: JSON.stringify(data) });
export const setServerAutoMove = (serverId: number, enabled: boolean) =>
    fetchAPI(`/servers/${serverId}/automove`, { method: 'PATCH', body: JSON.stringify({ enabled }) });

// Manual node-to-node migration (admin). Async — the Core enqueues onto the
// orchestrator and returns 202; progress is polled via getMigrationStatus.
export const moveServer = (serverId: number, targetNodeId: number) =>
    fetchAPI(`/admin/servers/${serverId}/move`, { method: 'POST', body: JSON.stringify({ targetNodeId }) });

// Tenant-facing transfer (BYON). Same orchestrator + status as moveServer, but
// the caller only needs to own the server and be allowed to place on the target
// node. Async — returns 202; progress is polled via getMigrationStatus.
export const transferServer = (serverId: number, targetNodeId: number) =>
    fetchAPI(`/servers/${serverId}/transfer`, { method: 'POST', body: JSON.stringify({ targetNodeId }) });

// Mark/unmark a server as a public read-only demo (admin). Non-owner users with
// no server of their own then see it read-only in their sidebar.
export const setServerDemo = (serverId: number, enabled: boolean) =>
    fetchAPI(`/admin/servers/${serverId}/demo`, { method: 'PATCH', body: JSON.stringify({ enabled }) });

// Orchestrator progress record. `phase` is "none" when no migration is active.
// Terminal phases: done, failed, failed_post_cutover, aborted_players, none.
export interface MigrationStatus {
    phase: string;
    error?: string;
    sourceNodeID?: number;
    targetNodeID?: number;
    reason?: string;
    startedAt?: number;
    updatedAt?: number;
    // True only while the migration is still pre-cutover and in-flight, so an
    // admin cancel would actually take effect (the panel hides the cancel button
    // otherwise). Computed server-side in GetMigrationStatus.
    cancellable?: boolean;
}
export const getMigrationStatus = (serverId: number): Promise<{ success: boolean; status?: MigrationStatus; message?: string }> =>
    fetchAPI(`/servers/${serverId}/migration-status`);

// Cancel an in-flight migration (admin). Rolls the server back to its current
// node - only honored pre-cutover; returns 409 once the move has cut over.
export const cancelMigration = (serverId: number) =>
    fetchAPI(`/admin/servers/${serverId}/migration/cancel`, { method: 'POST' });

// Per-server edge transitional-MOTD config (what players see via the gateway
// edge while the server is down/starting/migrating).
export type EdgeMotdMode = 'auto' | 'private' | 'custom' | 'off';
export const getEdgeMotd = (serverId: number): Promise<{ success: boolean; mode?: EdgeMotdMode; customText?: string; message?: string }> =>
    fetchAPI(`/servers/${serverId}/edge-motd`);
export const setEdgeMotd = (serverId: number, mode: EdgeMotdMode, customText: string) =>
    fetchAPI(`/servers/${serverId}/edge-motd`, { method: 'PATCH', body: JSON.stringify({ mode, customText }) });

// Infrastructure
export const getInfrastructureOverview = () => fetchAPI('/infrastructure/overview');
// Players on every server right now, from each server's own list ping.
// `servers` is the same sample split per server (players > 0, most first).
export interface ServerPlayers { serverId: number; name: string; players: number }
export const getPlayersOnline = (): Promise<{ success?: boolean; playersOnline?: number; servers?: ServerPlayers[]; at?: string }> =>
    fetchAPI('/infrastructure/players-online');
export const getRoutingMigrationStatus = () => fetchAPI('/infrastructure/routing-migration');

// Gateway bandwidth dashboard (F2). Types + pure display helpers live in ../bandwidth.
export const getGatewayBandwidthOverview = (): Promise<GatewayBandwidthOverview> =>
    fetchAPI('/gateway-bandwidth/overview');

// Every series at once: one per component and one per host. One request rather
// than one per card - the screen draws a sparkline for each component plus a
// chart for whatever is selected, and that is seven round trips for data that
// comes from a single table scan.
export const getGatewayBandwidthHistory = (
    range: string,
): Promise<BandwidthHistory> =>
    fetchAPI(`/gateway-bandwidth/history?range=${encodeURIComponent(range)}`);

// F3 warp rebalancer: mode + recent decision feed, surfaced in the Bandwidth panel.
export interface WarpMove {
    pubkey: string;
    from: string;
    to: string;
    txBps: number;
}
export interface WarpDecision {
    ts: number;
    mode: string;
    applied: boolean;
    moves: WarpMove[];
    note?: string;
}
export interface RebalanceView {
    mode: 'off' | 'dry-run' | 'armed' | string;
    decisions: WarpDecision[];
}
export const getGatewayRebalance = (): Promise<RebalanceView> =>
    fetchAPI('/gateway-bandwidth/rebalance');

// setWarpRebalanceMode writes the F3 rebalancer mode. There is no generic
// per-key settings writer in this codebase to reuse here - every /settings/*
// endpoint POSTs a fixed domain struct (features, gateway, placement,
// routing-mode, warp-firewall, ...). This POSTs to the same resource the GET
// reads, mirroring the GET-reads/POST-writes-same-path convention already
// used for routing-mode and warp-firewall. Core's handler (settings.write)
// returns `{ success: true, mode }` on success and `{ success: false, message }`
// on a rejected mode / permission / save failure - callers must check
// `res.success` themselves, fetchAPI does not throw on a non-2xx response.
export const setWarpRebalanceMode = (
    mode: 'off' | 'dry-run' | 'armed',
): Promise<{ success?: boolean; message?: string; mode?: string }> =>
    fetchAPI('/gateway-bandwidth/rebalance', { method: 'POST', body: JSON.stringify({ mode }) });

// Routing Mode
export type RoutingMode = 'ip_port' | 'both' | 'gateway';
export type FileAccessMode = 'sftp' | 'both' | 'beam';

// isGatewayRouting MUST stay byte-equivalent to Core's AppState.gatewayEnabled
// (core/handlers/gateway_gate.go), which is what gates every gateway write.
// Any UI that shows or hides gateway surfaces has to ask this, not a separate
// flag, or the panel and Core disagree about whether the gateway is on.
export const isGatewayRouting = (mode: RoutingMode): boolean =>
    mode === 'gateway' || mode === 'both';

// feature_byon_enabled is the operator's INTENT; this is whether BYON can
// actually work. A tenant node forces gateway routing and beam on its own side
// (NODE_EXTERNAL), so on ip_port there is nothing for it to join. Reading the
// raw flag let an operator with no gateway - which is every self-host build,
// since the gateway is not part of the open-core stack - switch on a whole
// tenant surface: enrolment screens for machines that can never connect, and
// the Usage/Billing/Plans settings behind them.
//
// Same shape as autoMove, whose flag is documented as one "the panel ANDs with
// the live routing mode".
export const isByonUsable = (byonFlag: boolean, mode: RoutingMode): boolean =>
    byonFlag && isGatewayRouting(mode);
export const getRoutingMode = () => fetchAPI('/settings/routing-mode');
export const saveRoutingMode = (data: { mode: RoutingMode; fileMode: FileAccessMode }) =>
    fetchAPI('/settings/routing-mode', { method: 'POST', body: JSON.stringify(data) });

// --- Warp (external/home node WireGuard bridge, multi-hub) ---
// A region owns one WG identity (subnet + key); its leaders are interchangeable
// endpoints. Clients fail over between a region's leaders without changing IP.
export interface WarpLeaderView {
    leaderId: string;
    endpoint: string;
    enabled: boolean;
    alive: boolean;
}
export interface WarpRegionView {
    region: string;
    subnet: string;
    enabled: boolean;
    peerCount: number;
    leaders: WarpLeaderView[] | null;
}
export const getWarpRegions = () => fetchAPI('/warp/regions');
export const upsertWarpRegion = (data: { region: string; subnet: string; enabled: boolean }) =>
    fetchAPI('/warp/regions', { method: 'POST', body: JSON.stringify(data) });
export const deleteWarpRegion = (region: string) =>
    fetchAPI(`/warp/regions/${encodeURIComponent(region)}`, { method: 'DELETE' });
export const upsertWarpLeader = (data: { leaderId: string; region: string; endpoint: string; enabled: boolean }) =>
    fetchAPI('/warp/leaders', { method: 'POST', body: JSON.stringify(data) });
export const deleteWarpLeader = (leaderId: string) =>
    fetchAPI(`/warp/leaders/${encodeURIComponent(leaderId)}`, { method: 'DELETE' });
// Everything an External node needs, minted together: an owner-less node- key
// and the single-use platform enroll token bound to it. The machine it enrols is
// born unowned - the platform's, not the minting admin's - and its Link boots
// from the same key. Both secrets are shown once.
export interface MintedExternalNode {
    success: boolean;
    id?: number;
    node_id?: string;
    warp_key?: string;
    enroll_token?: string;
    /** "" while Core's control channel runs plaintext. */
    grpc_tls_fingerprint?: string;
    message?: string;
    error?: string;
}
export const mintExternalNodeKey = (name: string): Promise<MintedExternalNode> =>
    fetchAPI('/admin/warp/external-nodes', { method: 'POST', body: JSON.stringify({ name }) });

// One enrolled client of a key. A key with no peers was minted but never used.
export interface WarpKeyPeer {
    pubkey: string;
    wg_ip: string;
    region: string;
    assigned_leader: string;
    created_at: string;
}
// The enrollment-key inventory. The key itself is never returned - only its
// hash is stored, so it exists in readable form exactly once, at mint time.
export interface WarpKeyView {
    id: number;
    name: string;
    policy: 'fixed' | 'general';
    max_conns: number;
    on_new_conn: 'kill_old' | 'block';
    region: string;
    node_id: string;
    fixed_wg_ip: string;
    /** The node an External node key enrolled; absent until it has. */
    bound_node_id?: number;
    revoked: boolean;
    created_at: string;
    peers: WarpKeyPeer[];
}
export const listWarpKeys = (): Promise<{ success: boolean; keys: WarpKeyView[] }> =>
    fetchAPI('/admin/warp/keys');
// A new secret for an External node key, same identity. The old one keeps
// working for an hour; Core refuses (409) while the machine's node is too old to
// move its Link onto the new key.
export const rollExternalNodeKey = (id: number): Promise<{ success: boolean; warp_key?: string; node_id?: string; message?: string; error?: string }> =>
    fetchAPI(`/admin/warp/keys/${id}/roll`, { method: 'POST' });
// Revoking also disconnects live peers: an established WireGuard tunnel has no
// memory of the key that created it and would otherwise keep forwarding.
export const revokeWarpKey = (id: number): Promise<{ success: boolean; disconnected?: number; message?: string }> =>
    fetchAPI(`/admin/warp/keys/${id}`, { method: 'DELETE' });
// Removes the row entirely. Disconnects peers first, server-side: warp_peers
// cascades, so deleting the row before pushing the peers out would leave a live
// WireGuard peer with no record that could ever remove it.
export const deleteWarpKey = (id: number): Promise<{ success: boolean; disconnected?: number; message?: string }> =>
    fetchAPI(`/admin/warp/keys/${id}/purge`, { method: 'DELETE' });

// Warp overlay segmentation: the admin-configurable spoke destination-port
// allowlist the region leaders enforce (comma-separated TCP ports).
export interface WarpFirewallSettings {
    allowedPorts: string;
    /**
     * DC overlay CIDR(s) a warp client routes through the tunnel - where Redis
     * and Core gRPC live. Core cannot infer this (it never sees the Docker
     * overlay), so it is stored once here and handed out in deploy snippets.
     * Comma-separated; "" means unset and the snippet shows a placeholder.
     */
    tunnelSubnets: string;
}
// Detected, not stored: what Core works out the overlay CIDR to be, so a
// self-hoster never has to look it up. Candidates are most-confident first.
export interface SuggestedTunnelSubnets {
    suggested: string;
    candidates: string[];
    source: string;
}
export const getWarpFirewallSettings = (): Promise<{ success: boolean; settings: WarpFirewallSettings; suggestedTunnelSubnets?: SuggestedTunnelSubnets }> =>
    fetchAPI('/settings/warp-firewall');
export const saveWarpFirewallSettings = (
    data: WarpFirewallSettings,
): Promise<{ success: boolean; settings?: WarpFirewallSettings; error?: string; message?: string }> =>
    fetchAPI('/settings/warp-firewall', { method: 'POST', body: JSON.stringify(data) });

// Gateway User API (per-server routes)
export const getServerRoutes = (serverId: number) => fetchAPI(`/servers/${serverId}/routes`);
export interface CreateRouteRequest {
    targetPort: number;
    // Either a hoster-picker pair, a custom-domain string, or a raw domain (legacy/admin).
    subdomain?: string;
    hosterDomain?: string;
    customDomain?: string;
    domain?: string;
}
export const createServerRoute = (serverId: number, data: CreateRouteRequest) =>
    fetchAPI(`/servers/${serverId}/routes`, { method: 'POST', body: JSON.stringify(data) });
/** createServerRoute with the HTTP status, for routeCreateRefusal. */
export const createServerRouteWithStatus = (serverId: number, data: CreateRouteRequest) =>
    fetchAPIWithStatus(`/servers/${serverId}/routes`, { method: 'POST', body: JSON.stringify(data) });
// Backend identifies routes by full domain (URL: /servers/{id}/routes/{domain:.+}).
export const deleteServerRoute = (serverId: number, domain: string) =>
    fetchAPI(`/servers/${serverId}/routes/${encodeURIComponent(domain)}`, { method: 'DELETE' });
export const getGatewayRouteOptions = (): Promise<GatewayRouteOptions> => fetchAPI('/gateway/route-options');
// Real player IP forwarding for every route of one server. 409 while the
// platform setting is off (turning it off is always accepted).
export const setServerProxyProtocol = (serverId: number, enabled: boolean): Promise<{ success?: boolean; proxyProtocol?: boolean; message?: string; error?: string; code?: string }> =>
    fetchAPI(`/servers/${serverId}/proxy-protocol`, { method: 'PATCH', body: JSON.stringify({ enabled }) });

// Real player IP mode per server: auto forwards once the server's status ping
// shows it expects the header (`detected`), on always, off never. `active` is
// what the gateway does right now.
export type ProxyMode = 'auto' | 'on' | 'off';
// autoAvailable is false with the managed gateway, which has no Auto; absent means it is offered.
export interface ServerProxyState { mode: ProxyMode; active: boolean; detected: 'yes' | 'no' | 'unknown'; autoAvailable?: boolean }
export const getServerProxyMode = (serverId: number): Promise<{ success?: boolean; error?: string } & Partial<ServerProxyState>> =>
    fetchAPI(`/servers/${serverId}/proxy-protocol`);
export const setServerProxyMode = (serverId: number, mode: ProxyMode): Promise<{ success?: boolean; proxyProtocol?: boolean; mode?: ProxyMode; message?: string; error?: string; code?: string }> =>
    fetchAPI(`/servers/${serverId}/proxy-protocol`, { method: 'PATCH', body: JSON.stringify({ mode }) });

// Voice chat for one server. `allowed` is whether it may be turned ON here;
// turning it off is never refused (except for a suspended owner).
export interface ServerVoice {
    enabled: boolean;
    host: string;
    port: number;
    mod: string; // "svc" | "plasmo"
    allowed: boolean;
    // Only while the server has a white-label name. host is then the mod host
    // (= modHost); ourHost is our regional name the mod gets back on a cancel
    // or a fall back. publicState: "pending" | "active" | "fallen_back".
    modHost?: string;
    publicHost?: string;
    publicState?: string;
    ourHost?: string;
    // Set whenever voice is on: the CNAME target for a name of its own, ""
    // when the server has no own domain (no name possible). Absent from an
    // older Core. nameFailingSince: an active name stopped pointing at the
    // gateway then; publicStateAt: when publicState last changed.
    nameTarget?: string;
    nameFailingSince?: string;
    publicStateAt?: string;
}
type VoiceResult = { success?: boolean; voice?: ServerVoice; restartRequired?: boolean; message?: string; error?: string; code?: string };
export const getServerVoice = (serverId: number): Promise<VoiceResult> =>
    fetchAPI(`/servers/${serverId}/voice`);
export const setServerVoice = (serverId: number, enabled: boolean): Promise<VoiceResult> =>
    fetchAPI(`/servers/${serverId}/voice/switch`, { method: 'PUT', body: JSON.stringify({ enabled }) });
/** Sets, checks again ("Check again" is the same call) or with "" cancels the
 *  white-label voice name. A 409 voice_host_not_pointing carries no view: the
 *  name may be stored pending, so read the voice again. */
export const setServerVoiceName = (serverId: number, name: string): Promise<VoiceResult> =>
    fetchAPI(`/servers/${serverId}/voice/name`, { method: 'PUT', body: JSON.stringify({ name }) });

// Bedrock on one server's routes. `enabled`: some route has it (stored).
// `active`: the platform switch is not off, so those routes take Bedrock now.
// `allowed`: this caller may give a route Bedrock. `available`: routed through
// the gateway and a Bedrock entry runs in the region (`refusal` says why not).
// `routes` lists only routes that differ from Java only.
// `ownDomain`: the address is on an own domain; those are listed with Java only
// too, so `dnsStatus`/`dnsCheckedAt`/`dnsFailingSince` (the last stored DNS
// check, display only, absent until the first) can be shown.
export interface BedrockRouteEdition {
    domain: string; java: boolean; bedrock: boolean; ownDomain?: boolean;
    dnsStatus?: string; dnsCheckedAt?: string | null; dnsFailingSince?: string | null;
    /** Core sends `mode` only for "own" (the customer's Geyser); absent is Geyser at Dylaris or off, told apart by `bedrock`. */
    mode?: 'own'; geyser_target?: string;
}
export interface ServerBedrock {
    enabled: boolean;
    active: boolean;
    allowed: boolean;
    available: boolean;
    refusal?: string;
    address: string;
    loader: 'plugins' | 'mods';
    /** True only when the server's node is the customer's own and no managed gateway is active; absent is false. */
    own_available?: boolean;
    routes: BedrockRouteEdition[];
}
type BedrockResult = { success?: boolean; bedrock?: ServerBedrock; message?: string; error?: string; code?: string };
export const getServerBedrock = (serverId: number): Promise<BedrockResult> =>
    fetchAPI(`/servers/${serverId}/bedrock`);
// restartRequired and warning come only from the managed gateway: a new
// Floodgate key, and a key not yet handed to the node.
type RouteEditionResult = {
    success?: boolean; route?: BedrockRouteEdition; restartRequired?: boolean; warning?: string;
    message?: string; error?: string; code?: string;
};
/** `mode: 'own'` takes no `bedrock`; absent mode is Geyser at Dylaris. */
export type EditionBody = { java: boolean; bedrock?: boolean; mode?: 'edge' | 'own'; geyser_target?: string };
export const setRouteEdition = (serverId: number, domain: string, e: EditionBody): Promise<RouteEditionResult> =>
    fetchAPI(`/servers/${serverId}/bedrock/routes`, { method: 'PUT', body: JSON.stringify({ domain, ...e }) });

// Admin voice overview (Infrastructure > Voice). Bytes are for the period.
export interface VoiceRelay { voice_id: string; region: string; ip: string }
export interface VoiceRegionStat { region: string; relays: number; portsUsed: number; portsTotal: number; rxBytes: number; txBytes: number }
export interface VoiceServerStat { serverId: number; serverName: string; region: string; mod: string; port: number; rxBytes: number; txBytes: number }
export interface BedrockServerStat { serverId: number; serverName: string; region: string; rxBytes: number; txBytes: number }
export interface VoiceOverview { period: string; relays: VoiceRelay[]; regions: VoiceRegionStat[]; servers: VoiceServerStat[]; bedrock?: BedrockServerStat[] }
export const getVoiceOverview = (period?: string): Promise<VoiceOverview & { success?: boolean; message?: string }> =>
    fetchAPI(`/voice/overview${period ? `?period=${encodeURIComponent(period)}` : ''}`);

// Who may turn voice on, per scope: server:<id> over user:<id> over
// role:<panel role id> over the global feature switch (featureFlags.voiceChat).
export interface VoicePermission { scope: string; allowed: boolean; updatedAt: string }
export const getVoicePermissions = (): Promise<{ success?: boolean; permissions?: VoicePermission[]; global?: boolean; message?: string; error?: string }> =>
    fetchAPI('/admin/voice-permissions');
export const setVoicePermission = (scope: string, allowed: boolean): Promise<{ success?: boolean; message?: string; error?: string }> =>
    fetchAPI('/admin/voice-permissions', { method: 'PUT', body: JSON.stringify({ scope, allowed }) });
export const deleteVoicePermission = (scope: string): Promise<{ success?: boolean; message?: string; error?: string }> =>
    fetchAPI(`/admin/voice-permissions?scope=${encodeURIComponent(scope)}`, { method: 'DELETE' });

// Extra ports per server (direct routing only). A failure answers
// {error, code} with a sentence meant for the user.
export interface ServerPort {
    id: number;
    serverId: number;
    nodeId: number;
    protocol: 'tcp' | 'udp';
    hostPort: number;
    containerPort: number;
    name: string;
    note: string;
    preset?: 'svc' | 'plasmo';
    createdAt: string;
}
export interface ServerPortsView {
    ports: ServerPort[];
    allowed: boolean;
    routingMode: 'ip_port' | 'both' | 'gateway';
    /** null = no limit, 0 = none. */
    limit: number | null;
    used: number;
    range: string;
    address: string;
    isAdmin: boolean;
    /** Whether this caller holds network.write on the server (owner, admin or delegated member). */
    canWrite: boolean;
}
type PortsResult = { success?: boolean; message?: string; error?: string; code?: string };
export interface CreateServerPortRequest {
    protocol?: 'tcp' | 'udp';
    containerPort?: number;
    name?: string;
    note?: string;
    preset?: 'svc' | 'plasmo';
    /** Admin only; omitted = lowest free port of the node's range. */
    hostPort?: number;
}
export const getServerPorts = (serverId: number): Promise<PortsResult & { ports?: ServerPortsView }> =>
    fetchAPI(`/servers/${serverId}/ports`);
export const createServerPort = (serverId: number, req: CreateServerPortRequest): Promise<PortsResult & { port?: ServerPort; restartRequired?: boolean }> =>
    fetchAPI(`/servers/${serverId}/ports`, { method: 'POST', body: JSON.stringify(req) });
/** preset undefined leaves it; '' makes the port plain; 'svc' makes it the voice port. */
export const updateServerPort = (serverId: number, portId: number, name: string, note: string, preset?: string): Promise<PortsResult & { restartRequired?: boolean }> =>
    fetchAPI(`/servers/${serverId}/ports/${portId}`, { method: 'PATCH', body: JSON.stringify({ name, note, preset }) });
export const deleteServerPort = (serverId: number, portId: number): Promise<PortsResult & { restartRequired?: boolean }> =>
    fetchAPI(`/servers/${serverId}/ports/${portId}`, { method: 'DELETE' });

export interface ServerPortRow extends ServerPort { serverUuid: string; serverName: string; ownerId: string; ownerName: string; nodeName: string }
/** defaultRange: range is the self-hosted default. host: the address players use for the node's extra ports, '' = its public IP. */
export interface PortsNodeUsage { nodeId: number; nodeName: string; range: string; ownRange: boolean; defaultRange: boolean; host: string; gameRange: string; size: number; used: number; percent: number; conflict: boolean }
/** maxPerUser is "unlimited" or a number as text. defaultRange is read-only: the range nodes use while range was never saved ('' on the SaaS). */
export interface PortsSettings { enabled: boolean; range: string; maxPerUser: string; defaultRange?: string }
/** A server's whole network traffic as its node last counted it: game port and extra ports together. rx/tx since the container started. */
export interface ServerTraffic { rx: number; tx: number; rxBps: number; txBps: number; at: number }
export const getPortsOverview = (q = ''): Promise<PortsResult & { ports?: ServerPortRow[]; nodes?: PortsNodeUsage[]; settings?: PortsSettings; traffic?: Record<string, ServerTraffic> }> =>
    fetchAPI(`/admin/ports${q ? `?q=${encodeURIComponent(q)}` : ''}`);
export const setPortsSettings = (patch: Partial<PortsSettings>): Promise<PortsResult & { settings?: PortsSettings }> =>
    fetchAPI('/admin/ports/settings', { method: 'PUT', body: JSON.stringify(patch) });
export const setNodePortRange = (nodeId: number, range: string, host?: string): Promise<PortsResult> =>
    fetchAPI(`/admin/ports/nodes/${nodeId}/range`, { method: 'PUT', body: JSON.stringify({ range, host }) });
export interface PortPermission { scope: string; allowed: boolean; updatedAt: string }
export const getPortPermissions = (): Promise<PortsResult & { permissions?: PortPermission[]; global?: boolean }> =>
    fetchAPI('/admin/port-permissions');
export const setPortPermission = (scope: string, allowed: boolean): Promise<PortsResult> =>
    fetchAPI('/admin/port-permissions', { method: 'PUT', body: JSON.stringify({ scope, allowed }) });
export const deletePortPermission = (scope: string): Promise<PortsResult> =>
    fetchAPI(`/admin/port-permissions?scope=${encodeURIComponent(scope)}`, { method: 'DELETE' });
export interface PortLimit { scope: string; maxPorts: number | null; updatedAt: string }
export const getPortLimits = (): Promise<PortsResult & { limits?: PortLimit[]; global?: string }> =>
    fetchAPI('/admin/port-limits');
export const setPortLimit = (scope: string, maxPorts: number | null): Promise<PortsResult> =>
    fetchAPI('/admin/port-limits', { method: 'PUT', body: JSON.stringify({ scope, maxPorts }) });
export const deletePortLimit = (scope: string): Promise<PortsResult> =>
    fetchAPI(`/admin/port-limits?scope=${encodeURIComponent(scope)}`, { method: 'DELETE' });

// Route-only ("via Link") routes: a protected address pointed at a server the
// user runs on their OWN machine, reached through their own outbound Link tunnel
// (no managed node, no exposed origin). Owner-scoped.
export interface LinkRoute {
    domain: string;
    target_ip: string;
    target_port: number;
    /**
     * Which link kit this route runs through. Resolved by Core, which is the
     * only side that can: the route itself stores the link's derived tunnel
     * TOKEN - a credential, and no longer part of this response - while the
     * panel knows kits by their link id.
     */
    link_id?: string;
    core_owned?: boolean;
    owner_id?: string;
    proxy_protocol?: boolean;
    /** Voice chat port of this route; target_port is the mod's port on the target host. */
    voice?: LinkRouteVoice;
    /** Whether the owner may turn voice on (the switch also shows while it is on). */
    voice_allowed?: boolean;
    /** Which editions this address takes, and whether it has a Floodgate key to download. */
    bedrock?: LinkRouteBedrock;
    /** Whether this caller may give an address Bedrock (the platform switch). */
    bedrock_allowed?: boolean;
    /** False while the platform switch is off: Bedrock is paused, not forgotten. */
    bedrock_active?: boolean;
}
/** host: our regional voice name for an own domain, else the address itself; absent from an older Core.
 *  mod_host: the name the voice mod is told (the white-label public_host while active, else host or the address).
 *  public_state: "" | "pending" | "active" | "fallen_back".
 *  name_target: the CNAME target for a name of its own, "" for an address on our domains; absent from an older Core.
 *  failing_since: an active name stopped pointing at the gateway then; public_state_at: when public_state last changed. */
export interface LinkRouteVoice {
    enabled: boolean; host?: string; port?: number; target_port?: number;
    mod_host?: string; public_host?: string; public_state?: string;
    name_target?: string; failing_since?: string | null; public_state_at?: string | null;
}
/** refusal: why Bedrock cannot be ADDED here now (no Bedrock entry in its region); empty when it can.
 *  dns_*: the last stored DNS check of an own-domain address, "" / null otherwise and from an older Core. */
export interface LinkRouteBedrock {
    java: boolean; bedrock: boolean; has_key: boolean; refusal?: string;
    mode?: 'own'; geyser_target?: string;
    /** The operator allows the own Geyser (bedrock.own_enabled); absent is false. */
    own_available?: boolean;
    dns_status?: string; dns_checked_at?: string | null; dns_failing_since?: string | null;
}
export interface CreateLinkRouteRequest extends CreateRouteRequest {
    linkId: string;    // the Link kit's id (warp key node_id)
    targetHost: string; // the LOCAL target the Link dials (LAN / loopback allowed)
}
export const getLinkRoutes = (): Promise<LinkRoute[]> => fetchAPI('/gateway/link-routes');
export const createLinkRoute = (data: CreateLinkRouteRequest) =>
    fetchAPI('/gateway/link-routes', { method: 'POST', body: JSON.stringify(data) });
export const deleteLinkRoute = (domain: string) =>
    fetchAPI(`/gateway/link-routes/${encodeURIComponent(domain)}`, { method: 'DELETE' });
export const setLinkRouteProxyProtocol = (domain: string, enabled: boolean): Promise<{ success?: boolean; proxyProtocol?: boolean; message?: string; error?: string; code?: string }> =>
    fetchAPI(`/gateway/link-routes/${encodeURIComponent(domain)}/proxy-protocol`, { method: 'PATCH', body: JSON.stringify({ enabled }) });
export const setLinkRouteBedrock = (domain: string, e: EditionBody): Promise<{ success?: boolean; bedrock?: LinkRouteBedrock; message?: string; error?: string; code?: string }> =>
    fetchAPI(`/gateway/link-routes/${encodeURIComponent(domain)}/bedrock`, { method: 'PUT', body: JSON.stringify(e) });
/**
 * Saves the address's Floodgate key as key.pem. Through fetch, because the API
 * is behind a bearer token a plain link cannot carry (see downloadMetricsExport).
 */
export async function downloadLinkRouteFloodgateKey(domain: string): Promise<void> {
    const res = await fetch(`${API_BASE}/gateway/link-routes/${encodeURIComponent(domain)}/floodgate-key`, { headers: getAuthHeader() });
    if (!res.ok) throw new Error(`Download failed (${res.status})`);
    const url = URL.createObjectURL(await res.blob());
    const a = document.createElement('a');
    a.href = url;
    a.download = 'key.pem';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
}
/** publicHost: the white-label name ("" cancels it); left out, the name stays as it is.
 *  A 409 voice_host_not_pointing carries no view although voice is on: read the routes again. */
export const setLinkRouteVoice = (domain: string, enabled: boolean, targetPort: number, publicHost?: string): Promise<{ success?: boolean; voice?: LinkRouteVoice; message?: string; error?: string; code?: string }> =>
    fetchAPI(`/gateway/link-routes/${encodeURIComponent(domain)}/voice`, { method: 'PUT', body: JSON.stringify(publicHost === undefined ? { enabled, target_port: targetPort } : { enabled, target_port: targetPort, public_host: publicHost }) });

// Link kits: a key + auto link identity bound to the account. The customer runs
// one container, the link, with the key to expose a LOCAL server through the
// gateway. Mint returns the key ONCE; the list is metadata-only.
export interface LinkKit {
    id: number;
    name: string;
    link_id: string;
    created_at: string;
    /**
     * Whether this kit's link is holding its tunnel right now. ABSENT means Core
     * could not ask, which is not the same as false - see lib/linkState.
     */
    online?: boolean;
    /** Set while the link is being replaced: it takes no new routes and is removed then. */
    retire_at?: string;
}
export interface MintedLinkKit {
    success: boolean;
    link_key: string;
    link_id: string;
    note: string;
}
export const listLinkKits = (): Promise<{ success: boolean; kits: LinkKit[]; used?: number; limit?: number }> =>
    fetchAPI('/warp/link-kits');
export const mintLinkKit = (name: string): Promise<MintedLinkKit> =>
    fetchAPI('/warp/link-kits', { method: 'POST', body: JSON.stringify({ name }) });
export const revokeLinkKit = (linkId: string): Promise<{ success: boolean }> =>
    fetchAPI(`/warp/link-kits/${encodeURIComponent(linkId)}`, { method: 'DELETE' });

// Roll replaces the SECRET and nothing else: same link_id, same row. It is not
// a revoke - the running link keeps its tunnels, but its heartbeat stops being
// accepted, so it shows offline until it is redeployed with the new key. Revoke
// is still the immediate-cutoff path for a key that leaked.
export const rollLinkKit = (linkId: string): Promise<MintedLinkKit> =>
    fetchAPI(`/warp/link-kits/${encodeURIComponent(linkId)}/roll`, { method: 'POST' });

// BYON node warp keys: the overlay credential a customer machine needs BEFORE it
// can enroll as a node. Separate product and separate cap from a link kit (max
// nodes, not max links); the two are kept apart server-side by a node_id prefix.
// `used` counts connected nodes AND unredeemed keys, matching what the mint
// endpoint enforces.
export interface NodeWarpKey {
    id: number;
    name: string;
    node_id: string;
    created_at: string;
    /** The machine (nodes.id) this key belongs to; absent until it is bound. */
    bound_node_id?: number;
}
export interface MintedNodeWarpKey {
    success: boolean;
    warp_key: string;
    node_id: string;
    note: string;
    /** On a roll: the machine's node moves its link onto the new key itself. */
    link_swaps?: boolean;
    message?: string;
}
export const listNodeWarpKeys = (): Promise<{ success: boolean; keys: NodeWarpKey[]; used?: number; limit?: number }> =>
    fetchAPI('/warp/node-keys');
export const mintNodeWarpKey = (name: string): Promise<MintedNodeWarpKey> =>
    fetchAPI('/warp/node-keys', { method: 'POST', body: JSON.stringify({ name }) });
export const revokeNodeWarpKey = (nodeId: string): Promise<{ success: boolean }> =>
    fetchAPI(`/warp/node-keys/${encodeURIComponent(nodeId)}`, { method: 'DELETE' });

// Ties a key to the machine it runs on, for a machine that enrolled before keys
// were bound at enrol. Only then can the machine's kit run the Link beside the
// node: Core answers the key with that node's Link.
export const bindNodeWarpKey = (nodeId: string, node: number): Promise<{ success: boolean; message?: string }> =>
    fetchAPI(`/warp/node-keys/${encodeURIComponent(nodeId)}/bind`, { method: 'POST', body: JSON.stringify({ node }) });

// Same in-place roll as rollLinkKit. The node_id and the location name do not
// move, which is what keeps the tenant's servers pointing at the same machine:
// a server resolves through the node row, and the node identifies itself by
// the id Core assigned at enrolment, not by this key.
export const rollNodeWarpKey = (nodeId: string): Promise<MintedNodeWarpKey> =>
    fetchAPI(`/warp/node-keys/${encodeURIComponent(nodeId)}/roll`, { method: 'POST' });

// Live availability check for the route-create form. Accepts the same
// three input shapes the create endpoint does and answers `{available}`
// without leaking who owns a taken domain.
export interface DomainCheckRequest {
    domain?: string;
    subdomain?: string;
    hosterDomain?: string;
    customDomain?: string;
}
export interface DomainCheckResponse {
    available: boolean;
    domain?: string;
    reason?: string;
}
export const checkDomainAvailability = (req: DomainCheckRequest): Promise<DomainCheckResponse> => {
    const params = new URLSearchParams();
    if (req.domain) params.set('domain', req.domain);
    if (req.subdomain) params.set('subdomain', req.subdomain);
    if (req.hosterDomain) params.set('hosterDomain', req.hosterDomain);
    if (req.customDomain) params.set('customDomain', req.customDomain);
    return fetchAPI(`/gateway/check-domain?${params.toString()}`);
};

// --- BEAM SETTINGS ---
export interface BeamRelayInfo {
    beam_id: string;
    ip: string;
    private_ip?: string;
    public_host?: string;       // operator-configured (e.g. beam.dylaris.com)
    service_port: string;
    client_port?: string;
    download_port?: string;
    timestamp: number;
}
export interface BeamSettings {
    relayAddress: string;                // Effective (discovered or manual override)
    manualOverride?: string;             // Admin-configured override (empty = auto)
    discoveredRelays?: BeamRelayInfo[];  // Read-only list from Redis discovery
    bwLimit: number;
    enabled: boolean;
    downloadLink?: string;               // Optional CDN override
    minVersion?: string;                 // Force-update floor (empty = gating off)
}
export const getBeamSettings = (): Promise<{ success: boolean; settings?: BeamSettings }> => fetchAPI('/settings/beam');
export const saveBeamSettings = (data: BeamSettings) => fetchAPI('/settings/beam', { method: 'POST', body: JSON.stringify(data) });

// --- ADMIN API ---
export interface AdminServer {
    id: number;
    uuid: string;
    name: string;
    owner?: string;    // json:"owner" from models.Server.OwnerName
    node?: string;     // json:"node" from models.Server.NodeName
    nodeId?: number;
    status: string;
    activeSubServer?: string;
    createdAt?: string;
    serverType?: 'game' | 'proxy';
    memory?: number;
    diskLimit?: number;
    cpuLimit?: number;
    memberCount?: number;
    proxyId?: number | null;
    region?: string;
    // Whose machine it runs on. 'byon' never appears here: Core does not send
    // servers on customer-owned hardware to an operator's list at all.
    nodeKind?: 'platform' | 'external' | 'byon';
}
export interface DiskAnalysis {
    nodeOnline?: boolean;
    matched: { uuid: string; serverName: string; ownerName: string; status: string }[];
    orphaned: { uuid: string }[];
    missing: { id: number; uuid: string; serverName: string }[];
    // Configured storage paths the node could not mount. While any is listed,
    // Core withholds the missing list: those servers are not dead rows.
    storageUnavailable?: string[];
}
export const getAdminServers = (params?: { search?: string; orphaned?: boolean }) => {
    const q = new URLSearchParams();
    if (params?.search) q.set('search', params.search);
    if (params?.orphaned) q.set('orphaned', 'true');
    return fetchAPI(`/admin/servers${q.toString() ? '?' + q.toString() : ''}`);
};
export const getAdminDiskAnalysis = (nodeId: number): Promise<{ success: boolean } & DiskAnalysis> => fetchAPI(`/admin/nodes/${nodeId}/disk-analysis`);
export const updateServerOwner = (serverId: number, userId: string | null) => fetchAPI(`/admin/servers/${serverId}/owner`, { method: 'PATCH', body: JSON.stringify({ userId }) });
export const deleteOrphanedFolder = (nodeId: number, uuid: string) => fetchAPI(`/admin/nodes/${nodeId}/orphan?uuid=${encodeURIComponent(uuid)}`, { method: 'DELETE' });