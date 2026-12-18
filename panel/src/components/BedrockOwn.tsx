"use client";

import { useId, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import { Input } from '@ui-sdk/react/input';
import Callout from '@/components/server/Callout';
import Segmented from '@/components/ui/Segmented';
import { Snippet } from '@/components/infra/DeployKit';
import { geyserSnippet, modeOptions, type BedrockMode } from '@/lib/bedrock';

/**
 * Off / Geyser at Dylaris / Own Geyser for one address. Off and Geyser at
 * Dylaris go to the host's edition handling (`onMode`); Own Geyser opens the
 * target field and the config snippet, and only a saved target makes it so
 * (`onSaveOwn` answers the error to show, or null).
 *
 * trustedProxy: the address the customer's Geyser sees the link connect from.
 * 127.0.0.1 when Geyser runs next to the link; on a BYON node the link and the
 * server containers share a Docker bridge with no fixed subnet, so the
 * customer fills it in (placeholder).
 */
export default function BedrockOwn({ domain, mode, target, defaultTarget, targetHelp, trustedProxy, ownOk, ownWhy, busy, onMode, onSaveOwn }: {
    domain: string;
    mode: BedrockMode;
    target?: string;
    defaultTarget: string;
    targetHelp: string;
    trustedProxy: string;
    ownOk: boolean;
    ownWhy: string;
    busy: boolean;
    onMode: (m: 'off' | 'edge') => void;
    onSaveOwn: (target: string) => Promise<string | null>;
}) {
    const [wantOwn, setWantOwn] = useState(false);
    const [draft, setDraft] = useState<string | null>(null);
    const [error, setError] = useState('');
    const fieldId = useId();
    const helpId = useId();
    const shown: BedrockMode = wantOwn ? 'own' : mode;
    const value = draft ?? target ?? defaultTarget;

    const pick = (m: BedrockMode) => {
        if (busy || m === shown) return;
        setError('');
        if (m === 'own') { setWantOwn(true); return; }
        setWantOwn(false);
        setDraft(null);
        onMode(m);
    };
    const save = async () => {
        setError('');
        const err = await onSaveOwn(value.trim());
        if (err) { setError(err); return; }
        setWantOwn(false);
        setDraft(null);
    };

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
                        body={geyserSnippet(trustedProxy)}
                        note="Merge these lines into your Geyser config.yml, then restart Geyser. Keep Geyser up to date: Bedrock clients change often, and an old Geyser stops letting players in."
                    />
                </div>
            )}
            {error && <Callout tone="error" icon={<AlertTriangle size={16} />} role="alert">{error}</Callout>}
        </div>
    );
}
