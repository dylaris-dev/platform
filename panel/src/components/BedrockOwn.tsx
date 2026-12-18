"use client";

import { useId, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import { Input } from '@ui-sdk/react/input';
import Callout from '@/components/server/Callout';
import Segmented from '@/components/ui/Segmented';
import { Snippet } from '@/components/infra/DeployKit';
import { geyserSnippet, modeOptions, type BedrockMode, type Edition } from '@/lib/bedrock';

/**
 * Geyser at Dylaris / Own Geyser for an address whose edition includes Bedrock
 * (the edition control above is the on/off). Geyser at Dylaris goes to the
 * host (`onEdge`); Own Geyser opens the target field and the config snippet,
 * and only a saved target makes it so (`onSaveOwn` answers the error, or null).
 *
 * The shown choice comes from `mode` and `edition`; an unsaved pick is kept
 * with the props it was made under, so any change of them drops it.
 *
 * trustedProxies: the addresses the customer's Geyser sees the link connect
 * from: 127.0.0.1 next to the link, Docker's address pools on a BYON node.
 */
export default function BedrockOwn({ domain, edition, mode, target, defaultTarget, targetHelp, trustedProxies, ownOk, ownWhy, busy, onEdge, onSaveOwn }: {
    domain: string;
    edition: Edition;
    mode: BedrockMode;
    target?: string;
    defaultTarget: string;
    targetHelp: string;
    trustedProxies: string[];
    ownOk: boolean;
    ownWhy: string;
    busy: boolean;
    onEdge: () => void;
    onSaveOwn: (target: string) => Promise<string | null>;
}) {
    // Unsaved state is tagged with the props it was made under: a saved change or a re-read
    // that changes them makes it stale at once, so the control never contradicts the stored state.
    const tag = `${edition}|${mode}|${target ?? ''}`;
    const [pending, setPending] = useState<{ tag: string; own: boolean; target: string | null }>({ tag: '', own: false, target: null });
    const live = pending.tag === tag ? pending : { tag, own: false, target: null };
    const wantOwn = live.own;
    const draft = live.target;
    const setWantOwn = (own: boolean) => setPending({ ...live, own });
    const setDraft = (t: string | null) => setPending({ ...live, target: t });
    const [error, setError] = useState('');
    const fieldId = useId();
    const helpId = useId();
    const shown: BedrockMode = wantOwn ? 'own' : mode;
    const value = draft ?? target ?? defaultTarget;

    const pick = (m: BedrockMode) => {
        if (busy || m === shown) return;
        setError('');
        if (m === 'own') { setWantOwn(true); return; }
        setPending({ tag, own: false, target: null });
        onEdge();
    };
    const save = async () => {
        if (busy) return;
        setError('');
        const err = await onSaveOwn(value.trim());
        if (err) { setError(err); return; }
        setPending({ tag, own: false, target: null });
    };

    if (edition === 'java') return null;
    return (
        <div className="space-y-1.5">
            <span className="flex flex-wrap items-center gap-2">
                <span className="text-xs text-(--base-07)">Geyser</span>
                <Segmented ariaLabel={`Geyser for ${domain}`} value={shown} onChange={pick} options={modeOptions(ownOk, ownWhy)} />
            </span>
            {!ownOk && mode !== 'own' && <p className="text-xs text-(--base-06)">{ownWhy}</p>}
            {shown === 'own' && (
                <div className="space-y-2">
                    <div className="flex flex-col gap-1.5">
                        <label htmlFor={fieldId} className="srv-label">Geyser target</label>
                        <div className="flex items-center gap-2">
                            <Input
                                id={fieldId}
                                type="text"
                                value={value}
                                onChange={e => setDraft(e.target.value)}
                                aria-describedby={helpId}
                                disabled={busy}
                                spellCheck={false}
                                className="input-field flex-1 min-w-0 font-mono text-sm"
                            />
                            <button type="button" onClick={save} disabled={busy || !value.trim()} className="btn btn-secondary btn-sm shrink-0">
                                Save
                            </button>
                        </div>
                        <p id={helpId} className="text-xs text-(--base-06)">{targetHelp}</p>
                    </div>
                    <Snippet
                        title="Geyser config.yml"
                        body={geyserSnippet(trustedProxies)}
                        note="Merge these lines into your Geyser config.yml, then restart Geyser. Keep Geyser up to date: Bedrock clients change often, and an old Geyser stops letting players in."
                    />
                </div>
            )}
            {error && <Callout tone="error" icon={<AlertTriangle size={16} />} role="alert">{error}</Callout>}
        </div>
    );
}
