"use client";

import { useId, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import { Input } from '@ui-sdk/react/input';
import Callout from '@/components/server/Callout';
import Segmented from '@/components/ui/Segmented';
import { Snippet } from '@/components/infra/DeployKit';
import { geyserSnippet, modeOptions, ownTag, providerPick, type BedrockMode, type Edition } from '@/lib/bedrock';

/**
 * Geyser at Dylaris / Own Geyser for an address whose edition includes Bedrock
 * (the edition control above is the on/off). Geyser at Dylaris goes to the
 * host (`onEdge`); Own Geyser opens the target field and the config snippet,
 * and only a saved target makes it so (`onSaveOwn` answers the error, or null).
 *
 * The shown choice comes from `mode` and `edition`. The stateful part is keyed
 * by ownTag, so any change of them remounts it: an unsaved pick, target draft
 * or error never outlives the state it was made under.
 *
 * trustedProxies: the addresses the customer's Geyser sees the link connect
 * from: 127.0.0.1 next to the link, Docker's address pools on a BYON node.
 */
export default function BedrockOwn(props: OwnProps) {
    if (props.edition === 'java') return null;
    return <OwnInner key={ownTag(props.edition, props.mode, props.target)} {...props} />;
}

type OwnProps = {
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
    onEdge: () => Promise<string | null>;
    onSaveOwn: (target: string) => Promise<string | null>;
};

function OwnInner({ domain, mode, target, defaultTarget, targetHelp, trustedProxies, ownOk, ownWhy, busy, onEdge, onSaveOwn }: OwnProps) {
    const [wantOwn, setWantOwn] = useState(false);
    const [draft, setDraft] = useState<string | null>(null);
    const [error, setError] = useState('');
    const fieldId = useId();
    const helpId = useId();
    const shown: BedrockMode = wantOwn ? 'own' : mode;
    const value = draft ?? target ?? defaultTarget;

    const pick = async (m: BedrockMode) => {
        if (busy) return;
        setError('');
        const act = providerPick(mode, shown, m);
        if (act === 'draft') { setWantOwn(true); return; }
        if (act === 'drop') { setWantOwn(false); setDraft(null); return; }
        if (act !== 'save-edge') return;
        const err = await onEdge();
        if (err) {
            // A failed switch leaves the stored mode as it was: no stale pick or target.
            setWantOwn(false);
            setDraft(null);
            setError(err);
        }
    };
    const save = async () => {
        if (busy) return;
        setError('');
        const err = await onSaveOwn(value.trim());
        if (err) setError(err);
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
                        body={geyserSnippet(trustedProxies)}
                        note="Merge these lines into your Geyser config.yml, then restart Geyser. Keep Geyser up to date: Bedrock clients change often, and an old Geyser stops letting players in."
                    />
                </div>
            )}
            {error && <Callout tone="error" icon={<AlertTriangle size={16} />} role="alert">{error}</Callout>}
        </div>
    );
}
