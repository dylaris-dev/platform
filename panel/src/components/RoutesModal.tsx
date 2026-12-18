"use client";

import React, { useState, useEffect, useCallback, useRef } from 'react';
import Tooltip from '@/components/ui/Tooltip';
import CopyText from '@/components/ui/CopyText';
import {
    getServerRoutes, createServerRouteWithStatus, deleteServerRoute, checkDomainAvailability, getServerBedrock,
    GatewayRoute, CreateRouteRequest, Server, ServerBedrock,
} from '@/lib/api';
import { Globe, Plus, Trash2, X, Check, AlertTriangle } from 'lucide-react';
import RouteDomainPicker from '@/components/RouteDomainPicker';
import ModalPanel from '@/components/ui/ModalPanel';
import ServerProxyMode from '@/components/ServerProxyMode';
import VoiceChatSwitch from '@/components/VoiceChatSwitch';
import Segmented from '@/components/ui/Segmented';
import Select from '@/components/ui/Select';
import { BedrockSummary, RouteEdition } from '@/components/BedrockRoutes';
import { bedrockTakenElsewhere, canAddBedrock, editionFlags, editionOptions, saveEdition, showBedrock, type Edition } from '@/lib/bedrock';
import { useAppData } from '@/lib/AppDataContext';
import { CustomDomainsPanel } from '@/components/infra/CustomDomainsPanel';
import { providerErrorText } from '@/lib/gatewayProvider';

interface RoutesModalProps {
    serverId: number;
    serverName: string;
    /** For the real-player-IP switch: its current value, software and node class; and its owner. */
    server?: Pick<Server, 'uuid' | 'installerType' | 'nodeKind' | 'proxyProtocol' | 'ownerId' | 'role'>;
    onClose: () => void;
    onRoutesChanged?: (routes: GatewayRoute[]) => void;
}

/**
 * Why a route create failed, or null when it did not. A non-2xx answer is a
 * failure whatever its body: the success body ({message, domain}) carries no
 * success flag, and a refusal in the session shape ({success:false, message})
 * used to be read as a created route. A bare code in `error` (the gateway-off
 * answer) gives way to its readable message.
 */
export function routeCreateRefusal(
    status: number,
    body: { success?: boolean; error?: string; message?: string; code?: string } | null | undefined,
): string | null {
    const failed = status < 200 || status >= 300 || body?.success === false || !!body?.error;
    if (!failed) return null;
    const bareCode = !!body?.error && /^[a-z_]+$/.test(body.error);
    const error = body?.error && !bareCode ? body.error : '';
    const code = body?.code || (bareCode ? body!.error! : '');
    return error || body?.message || providerErrorText(code, 'The route could not be created. Try again.');
}

/**
 * Whether the routes dialog offers own domains: route create checks the
 * SERVER OWNER's claim, so a claim made by a collaborator or an admin on
 * someone else's server would only spend a provider claim. An admin may act
 * for a server without an owner.
 */
export function ownDomainsHere(
    server: { ownerId?: string; role?: string } | undefined,
    viewer: { id?: string; isAdmin?: boolean } | null | undefined,
): boolean {
    if (!server || !viewer) return false;
    if (server.role === 'owner') return true;
    if (server.ownerId) return !!viewer.id && server.ownerId === viewer.id;
    return !!viewer.isAdmin;
}

type AvailabilityState =
    | { status: 'idle' }
    | { status: 'checking' }
    | { status: 'available'; domain: string }
    | { status: 'taken'; domain: string }
    | { status: 'invalid'; reason: string };

export default function RoutesModal({ serverId, serverName, server, onClose, onRoutesChanged }: RoutesModalProps) {
    const { featureFlags, refreshServers, gatewayVisibility, gatewayProvider, user } = useAppData();
    // Hidden until the operator opens the feature, except while it is on: an
    // owner must always be able to turn their own forwarding off.
    const showProxySwitch = !!featureFlags.proxyProtocol || !!server?.proxyProtocol;
    const [routes, setRoutes] = useState<GatewayRoute[]>([]);
    const [routesLoading, setRoutesLoading] = useState(false);
    const [newRoute, setNewRoute] = useState<CreateRouteRequest>({ targetPort: 25565 });
    const [routeError, setRouteError] = useState('');
    // Core refuses an unproven custom domain with the TXT record to publish,
    // so the notice is empty today; it is still shown if a Core sends one.
    const [routeNotice, setRouteNotice] = useState('');
    const [routeCreating, setRouteCreating] = useState(false);
    const [deleteTarget, setDeleteTarget] = useState<GatewayRoute | null>(null);
    const [deleteError, setDeleteError] = useState('');
    const [deleting, setDeleting] = useState(false);
    const [availability, setAvailability] = useState<AvailabilityState>({ status: 'idle' });

    // The callback is held in a ref, NOT in loadRoutes' dependency list. A parent
    // that passes an inline arrow (SetupView did) hands a new function identity on
    // every render; with it as a dependency, loadRoutes was new every render too,
    // the mount effect re-ran, its result called back into the parent, the parent
    // re-rendered - an endless refetch that read on screen as a modal refreshing
    // forever. The ref keeps the latest callback reachable without making the
    // loader's identity depend on it.
    const onRoutesChangedRef = useRef(onRoutesChanged);
    onRoutesChangedRef.current = onRoutesChanged;

    const loadRoutes = useCallback(async () => {
        setRoutesLoading(true);
        try {
            const res = await getServerRoutes(serverId);
            const next: GatewayRoute[] = Array.isArray(res) ? res : (res.routes ?? []);
            setRoutes(next);
            onRoutesChangedRef.current?.(next);
        } catch { setRoutes([]); }
        setRoutesLoading(false);
    }, [serverId]);

    useEffect(() => { loadRoutes(); }, [loadRoutes]);

    // Bedrock per route. A failed read shows no Bedrock controls rather than
    // controls whose state is a guess.
    const [bedrock, setBedrock] = useState<ServerBedrock | null>(null);
    const [newEdition, setNewEdition] = useState<Edition>('java');
    useEffect(() => {
        if (!gatewayVisibility.bedrock) return;
        let cancelled = false;
        getServerBedrock(serverId)
            .then(res => { if (!cancelled && res?.success !== false && res?.bedrock) setBedrock(res.bedrock); })
            .catch(() => {});
        return () => { cancelled = true; };
    }, [serverId, gatewayVisibility.bedrock]);
    const bedrockShown = !!bedrock && showBedrock(bedrock, routes.map(r => r.domain));

    // Mirrors what Core stored: Java only has no row.
    const editionSaved = (domain: string, e: Edition, own?: { target: string }) => {
        // An add has just stored a fresh DNS check that the PUT answer does
        // not carry; without a re-read the line under it keeps the old state.
        const added = e !== 'java' && !bedrock?.routes.some(r => r.domain === domain && r.bedrock);
        if (added) {
            getServerBedrock(serverId)
                .then(res => { if (res?.success !== false && res?.bedrock) setBedrock(res.bedrock); })
                .catch(() => {});
        }
        setBedrock(prev => {
            if (!prev) return prev;
            // An own-domain address stays listed with its DNS state, as Core lists it.
            const old = prev.routes.find(r => r.domain === domain);
            const routes = prev.routes.filter(r => r.domain !== domain);
            // An own-Geyser address stores bedrock false and says so with mode/geyser_target, as Core lists it.
            if (e !== 'java' || old?.ownDomain) {
                routes.push({ ...old, domain, ...editionFlags(e), ...(own ? { bedrock: false, mode: 'own', geyser_target: own.target } : { mode: undefined, geyser_target: undefined }) });
            }
            return { ...prev, routes, enabled: routes.some(r => r.bedrock) };
        });
    };

    const hasRouteInput = !!(newRoute.subdomain || newRoute.customDomain || newRoute.domain);

    useEffect(() => {
        if (!hasRouteInput) {
            setAvailability({ status: 'idle' });
            return;
        }
        setAvailability({ status: 'checking' });
        const handle = setTimeout(async () => {
            try {
                const res = await checkDomainAvailability({
                    domain: newRoute.domain,
                    subdomain: newRoute.subdomain,
                    hosterDomain: newRoute.hosterDomain,
                    customDomain: newRoute.customDomain,
                });
                if (res.reason) {
                    setAvailability({ status: 'invalid', reason: res.reason });
                } else if (res.available) {
                    setAvailability({ status: 'available', domain: res.domain || '' });
                } else {
                    setAvailability({ status: 'taken', domain: res.domain || '' });
                }
            } catch {
                setAvailability({ status: 'idle' });
            }
        }, 350);
        return () => clearTimeout(handle);
    }, [hasRouteInput, newRoute.domain, newRoute.subdomain, newRoute.hosterDomain, newRoute.customDomain]);

    const handleCreateRoute = async () => {
        setRouteError('');
        setRouteNotice('');
        if (!hasRouteInput) { setRouteError('Domain is required'); return; }
        setRouteCreating(true);
        // Saved once the Hub has committed the route: Core checks it exists.
        const edition = newEdition;
        try {
            const { status, body: res } = await createServerRouteWithStatus(serverId, newRoute);
            const refusal = routeCreateRefusal(status, res);
            if (refusal) {
                setRouteError(refusal);
                setRouteCreating(false);
                return;
            }
            setRouteNotice((res as { ownershipNotice?: string }).ownershipNotice || '');
            const resolvedDomain: string | undefined = res.domain || newRoute.domain || newRoute.customDomain
                || (newRoute.subdomain && newRoute.hosterDomain ? `${newRoute.subdomain}.${newRoute.hosterDomain}` : undefined);
            if (resolvedDomain) {
                setRoutes(prev => prev.some(r => r.domain === resolvedDomain)
                    ? prev
                    : [...prev, { domain: resolvedDomain, target_ip: '', target_port: newRoute.targetPort }]);
            }
            setNewRoute({ targetPort: 25565 });
            setNewEdition('java');
            setAvailability({ status: 'idle' });
            // Poll for Hub-committed route
            for (let i = 0; i < 8; i++) {
                await new Promise(r => setTimeout(r, i === 0 ? 400 : 800));
                try {
                    const list = await getServerRoutes(serverId);
                    const real: GatewayRoute[] = Array.isArray(list) ? list : (list.routes ?? []);
                    if (!resolvedDomain || real.some(r => r.domain === resolvedDomain)) {
                        setRoutes(real);
                        onRoutesChangedRef.current?.(real);
                        if (resolvedDomain && edition !== 'java') {
                            const res = await saveEdition(serverId, resolvedDomain, edition);
                            if (res.error) setRouteNotice(`The route was added as Java only: ${res.error}`);
                            else {
                                editionSaved(resolvedDomain, edition);
                                // Only the managed gateway sends these.
                                if (res.warning) setRouteNotice(res.warning);
                                else if (res.restartRequired) setRouteNotice('Restart the server so it loads the new Bedrock key.');
                            }
                        }
                        break;
                    }
                } catch { /* keep polling */ }
            }
        } catch { setRouteError('Failed to create route'); }
        setRouteCreating(false);
    };

    const handleConfirmDelete = async () => {
        if (!deleteTarget) return;
        const target = deleteTarget.domain;
        setDeleting(true);
        setDeleteError('');
        try {
            // fetchAPI does not throw on 4xx/5xx - it RESOLVES with
            // {success:false}. So this try/catch only ever caught a dead network,
            // and every refusal Core has here fell straight through to the filter
            // below: the route vanished from the list, the dialog closed, and the
            // route was still routing traffic. The user is told an entry is gone
            // that is not. Read the answer instead, and only then drop the row.
            const res = await deleteServerRoute(serverId, target);
            if (res?.success === false) {
                setDeleteError(res.message || res.error || 'The route could not be deleted.');
                setDeleting(false);
                return;
            }
            const next = routes.filter(r => r.domain !== target);
            setRoutes(next);
            onRoutesChangedRef.current?.(next);
        } catch {
            setDeleteError('The request could not be sent.');
            setDeleting(false);
            return;
        }
        setDeleting(false);
        setDeleteTarget(null);
    };

    return (
        <div className="modal-overlay animate-fade-in" onClick={onClose}>
            <ModalPanel onClose={onClose} className="modal-panel w-full max-w-2xl flex flex-col max-h-[85vh]" onClick={e => e.stopPropagation()}>
                <div className="modal-header flex items-center justify-between">
                    <div>
                        <h3 className="modal-title flex items-center gap-2">
                            <Globe size={16} className="text-(--base-06)" aria-hidden="true" />
                            Routes &amp; Domains
                        </h3>
                        <p className="text-xs text-(--base-07) mt-1">{serverName}</p>
                    </div>
                    <button onClick={onClose} className="app-icon-btn size-8!" aria-label="Close">
                        <X size={18} />
                    </button>
                </div>

                <div className="modal-body flex-1 overflow-y-auto space-y-4">
                    <p className="text-sm text-(--base-07)">The addresses players use to join this server. Each one reaches it through the gateway.</p>

                    {showProxySwitch && (
                        <div className="bg-(--base-02) rounded-lg px-4 py-3">
                            {/* The write routes refuse a member without network.write; the
                                control shows the answer as its error. */}
                            <ServerProxyMode
                                serverId={serverId}
                                software={server?.installerType}
                                viaLink={server?.nodeKind === 'byon' || server?.nodeKind === 'external'}
                                canWrite
                                onSaved={() => { void refreshServers(); }}
                            />
                        </div>
                    )}

                    {/* Shows itself only when Core allows voice here or it is on. */}
                    {gatewayVisibility.voice && <VoiceChatSwitch serverId={serverId} />}
                    {bedrockShown && bedrock && <BedrockSummary bedrock={bedrock} />}

                    {routesLoading ? (
                        <p className="text-sm text-(--base-07)">Loading routes...</p>
                    ) : routes.length > 0 ? (
                        <div className="space-y-2">
                            {routes.map(route => (
                                <div key={route.domain} className="app-row justify-between bg-(--base-02)">
                                    <div className="flex items-center gap-2.5">
                                        <Globe size={14} className="text-(--base-06) shrink-0" aria-hidden="true" />
                                        <div>
                                            <CopyText
                                                value={route.domain}
                                                className="text-sm font-medium text-(--base-09) max-w-full"
                                            />
                                            <div className="srv-label">
                                                Port {route.target_port}
                                                {route.link_name && <> &middot; Link: {route.link_name}</>}
                                            </div>
                                            {bedrockShown && bedrock && (
                                                <RouteEdition serverId={serverId} serverUuid={server?.uuid} domain={route.domain} bedrock={bedrock} onChanged={editionSaved} />
                                            )}
                                        </div>
                                    </div>
                                    <Tooltip content="Delete route">
                                        <button
                                            onClick={() => setDeleteTarget(route)}
                                            className="app-icon-btn size-8! text-(--error-light)!"
                                            aria-label={`Delete route ${route.domain}`}
                                        >
                                            <Trash2 size={14} />
                                        </button>
                                    </Tooltip>
                                </div>
                            ))}
                        </div>
                    ) : (
                        <p className="alert alert-info text-xs">No routes configured yet. Add your first one below.</p>
                    )}

                    <div className="bg-(--base-03) rounded-lg p-4 space-y-2">
                        <div className="srv-label">Add Route</div>
                        <RouteDomainPicker
                            value={newRoute}
                            onChange={next => { setNewRoute(next); setRouteError(''); setRouteNotice(''); }}
                            error={routeError}
                            portChildren={
                                <div className="flex gap-2">
                                    <Select
                                        ariaLabel="Target port"
                                        className="w-36"
                                        value={String(newRoute.targetPort)}
                                        onChange={v => setNewRoute(r => ({ ...r, targetPort: Number(v) }))}
                                        options={[{ value: '25565', label: 'MC (25565)' }]}
                                    />
                                    <button
                                        onClick={handleCreateRoute}
                                        disabled={routeCreating || !hasRouteInput || availability.status === 'taken' || availability.status === 'invalid'}
                                        className="btn btn-primary btn-sm disabled:opacity-40"
                                    >
                                        <Plus size={13} />
                                        Add
                                    </button>
                                </div>
                            }
                        />

                        {bedrock && canAddBedrock(bedrock) && (
                            <div className="flex flex-wrap items-center gap-2">
                                <span className="text-xs text-(--base-06)">Players</span>
                                <Segmented
                                    ariaLabel="Players on the new route"
                                    value={newEdition}
                                    onChange={setNewEdition}
                                    options={editionOptions('java', true, '', gatewayProvider === 'remote' ? bedrockTakenElsewhere(bedrock, '') : null)}
                                />
                            </div>
                        )}

                        {routeNotice && (
                            <p className="alert alert-warning text-xs">{routeNotice}</p>
                        )}

                        {hasRouteInput && (
                            <div className="text-[11px] font-mono min-h-3.5">
                                {availability.status === 'checking' && (
                                    <span className="text-(--base-06)">Checking…</span>
                                )}
                                {availability.status === 'available' && (
                                    <span className="text-(--success-light) inline-flex items-center gap-1">
                                        <Check size={11} />
                                        {availability.domain || 'Domain'} is available
                                    </span>
                                )}
                                {availability.status === 'taken' && (
                                    <span className="text-(--error-light) inline-flex items-center gap-1">
                                        <X size={11} />
                                        {availability.domain || 'Domain'} is already in use
                                    </span>
                                )}
                                {availability.status === 'invalid' && (
                                    <span className="text-(--warning-light) inline-flex items-center gap-1">
                                        <AlertTriangle size={11} />
                                        {availability.reason}
                                    </span>
                                )}
                            </div>
                        )}
                    </div>

                    {/* With the managed gateway the infrastructure page, where own
                        domains live locally, is off (BYON and route-only must be);
                        this is where a route on one is made, so its proof is here. */}
                    {gatewayProvider === 'remote' && (ownDomainsHere(server, user)
                        ? <CustomDomainsPanel />
                        : <p className="text-xs text-(--base-06)">Own domains for this server are managed by its owner.</p>)}
                </div>

                <div className="modal-footer">
                    <button onClick={onClose} className="btn btn-secondary">Close</button>
                </div>

                {deleteTarget && (
                    <div className="modal-overlay animate-fade-in" onClick={() => setDeleteTarget(null)}>
                        <ModalPanel onClose={() => setDeleteTarget(null)} className="modal-panel max-w-sm" onClick={e => e.stopPropagation()}>
                            <div className="modal-header">
                                <h3 className="modal-title flex items-center gap-2 text-(--error-light)">
                                    <AlertTriangle size={16} /> Delete Route
                                </h3>
                            </div>
                            <div className="modal-body">
                                <p className="text-sm text-(--base-07)">
                                    Delete route <span className="text-(--base-09) font-medium">{deleteTarget.domain}</span>?
                                    This will immediately stop routing traffic through this entry.
                                </p>
                                {deleteError && (
                                    <div className="alert alert-error text-xs mt-3" role="alert">{deleteError}</div>
                                )}
                            </div>
                            <div className="modal-footer">
                                <button onClick={() => { setDeleteTarget(null); setDeleteError(''); }} disabled={deleting} className="btn btn-secondary">Cancel</button>
                                <button onClick={handleConfirmDelete} disabled={deleting} className="btn btn-danger">
                                    {deleting ? 'Deleting…' : 'Delete'}
                                </button>
                            </div>
                        </ModalPanel>
                    </div>
                )}
            </ModalPanel>
        </div>
    );
}
