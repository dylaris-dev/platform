"use client";

import { useEffect, useState } from 'react';
import { Download, Loader2 } from 'lucide-react';
import Segmented from '@/components/ui/Segmented';
import { Badge } from '@/components/ui/Badge';
import { toast } from '@/components/ui/Toast';
import { downloadLinkRouteFloodgateKey, setLinkRouteBedrock, type LinkRouteBedrock as View } from '@/lib/api';
import BedrockOwn from '@/components/BedrockOwn';
import { bedrockDNSNote, defaultGeyserTarget, editionFlags, editionOptions, linkEdition, modeOf, ownErrorText, pausedNotice, type Edition } from '@/lib/bedrock';

/**
 * Java / Java + Bedrock / Bedrock for one route-only address, one block in the
 * route list like LinkRouteVoiceSwitch. Nothing writes the Floodgate key onto
 * the customer's server, so once Bedrock is on the panel hands them the key
 * and says where it goes.
 */
export default function LinkRouteBedrock({ domain, bedrock, allowed, active, onSaved }: {
    domain: string;
    bedrock: View | undefined;
    allowed: boolean;
    active: boolean;
    onSaved: (v: View) => void;
}) {
    const current = linkEdition(bedrock);
    const canAdd = allowed && !bedrock?.refusal;
    const why = !allowed ? 'Bedrock is turned off on this platform.' : bedrock?.refusal || '';
    const [busy, setBusy] = useState(false);
    const [slow, setSlow] = useState(false);
    const [error, setError] = useState('');

    // House rule: nothing under ~400 ms, then a spinner.
    useEffect(() => {
        if (!busy) { setSlow(false); return; }
        const t = setTimeout(() => setSlow(true), 400);
        return () => clearTimeout(t);
    }, [busy]);

    // Shown when Bedrock can be added, or the address already has it: an owner
    // must always be able to take it away again.
    if (!canAdd && current === 'java') return null;

    // own: the address is (or becomes) the customer's Geyser; force saves an unchanged edition to switch the mode.
    const save = async (next: Edition, own?: { target: string }, force = false): Promise<string | null> => {
        if (busy) return 'Another change is still saving. Try again in a moment.';
        if (next === current && !force) return null;
        setError('');
        setBusy(true);
        try {
            const res = await setLinkRouteBedrock(domain, own
                ? { java: next !== 'bedrock', mode: 'own', geyser_target: own.target }
                : editionFlags(next));
            if (res?.success === false || !res?.bedrock) {
                const fallback = 'The route could not be changed.';
                return own ? ownErrorText(res, fallback) : res?.message || res?.error || fallback;
            }
            onSaved({ ...res.bedrock, refusal: bedrock?.refusal, own_available: bedrock?.own_available });
            toast(own ? `${domain}: your own Geyser.` : next === 'java' ? `${domain}: Java only.` : next === 'both' ? `${domain}: Java and Bedrock.` : `${domain}: Bedrock only.`);
            return null;
        } catch {
            return 'The request could not be sent.';
        } finally {
            setBusy(false);
        }
    };
    const pick = async (next: Edition) => {
        if (busy) return; // clicks while a save runs are ignored, as before
        const err = await save(next, bedrock?.mode === 'own' && next !== 'java' ? { target: bedrock.geyser_target ?? '' } : undefined);
        if (err) setError(err);
    };

    const download = async () => {
        setError('');
        try {
            await downloadLinkRouteFloodgateKey(domain);
        } catch {
            setError('The key could not be downloaded. Try again.');
        }
    };

    const notice = pausedNotice(current, active);
    const dnsNote = bedrock ? bedrockDNSNote(bedrock) : null;
    return (
        <div className="mt-1.5 space-y-1.5">
            <span className="flex flex-wrap items-center gap-2" aria-busy={busy}>
                <span className="text-xs text-(--base-07)">Players</span>
                <Segmented
                    ariaLabel={`Players on ${domain}`}
                    value={current}
                    onChange={pick}
                    options={editionOptions(current, canAdd, why)}
                />
                {current !== 'java' && !active && <Badge variant="warning">Bedrock paused</Badge>}
                {slow && <Loader2 size={14} className="animate-spin text-(--base-06)" aria-hidden="true" />}
            </span>
            <BedrockOwn
                domain={domain}
                edition={current}
                mode={modeOf(bedrock)}
                target={bedrock?.geyser_target}
                defaultTarget={defaultGeyserTarget()}
                targetHelp="Where your Geyser listens, for signaling and media on the same port: 127.0.0.1:<port> on the machine of this link, or a host listed in the link's LINK_ALLOWED_TARGETS."
                trustedProxies={['127.0.0.1']}
                ownOk={!!bedrock?.own_available}
                ownWhy="Your own Geyser is not available on this platform yet."
                busy={busy}
                onEdge={() => save(current, undefined, true)}
                onSaveOwn={target => save(current, { target }, true)}
            />
            {dnsNote && (
                <p className={`text-xs ${bedrock?.dns_status !== 'ok' ? 'text-(--warning-light)' : 'text-(--base-06)'}`} role="status">
                    {dnsNote}
                </p>
            )}
            {notice && <p className="text-xs text-(--warning-light)">{notice}</p>}
            {current !== 'java' && bedrock?.has_key && bedrock.mode !== 'own' && (
                <div className="space-y-1.5 text-xs text-(--base-06)">
                    <p>
                        Install{' '}
                        <a href="https://geysermc.org/download?project=floodgate" target="_blank" rel="noopener noreferrer"
                            className="underline underline-offset-2 hover:text-(--base-09) focus-visible:text-(--base-09)">Floodgate</a>{' '}
                        on the server (the plugin for Paper or Spigot, the mod for Fabric or NeoForge; not Geyser). Save this
                        address&apos;s key as <span className="font-mono">key.pem</span> in{' '}
                        <span className="font-mono">plugins/floodgate/</span> or <span className="font-mono">config/floodgate/</span>,
                        replacing the one Floodgate made, then restart the server.
                    </p>
                    <button type="button" onClick={download} className="btn btn-secondary inline-flex items-center gap-2 text-xs py-1">
                        <Download size={14} aria-hidden="true" />
                        Download key.pem
                    </button>
                </div>
            )}
            {error && <div className="alert alert-error text-xs" role="alert">{error}</div>}
        </div>
    );
}
