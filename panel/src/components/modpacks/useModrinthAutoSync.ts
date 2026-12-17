'use client';

import { useEffect, useState } from 'react';
import { listModrinthPackVersions, importModrinthPackVersion, type ImportVersionResult, type ModrinthImportVersion, type Pack } from '@/lib/api/packs';

// Opening a pack bound to Modrinth imports versions published since its newest
// one, at most every 10 minutes per pack and 5 versions per visit. Core does
// the same every few hours in the background; this makes a fresh release show
// up when someone looks. Older missing versions are left to "Sync from Modrinth".
const EVERY_MS = 10 * 60 * 1000;
const PER_VISIT = 5;

export type AutoSyncState = { phase: 'idle' } | { phase: 'running'; done: number; total: number } | { phase: 'done'; imported: number } | { phase: 'failed'; message: string };

function due(packId: number): boolean {
    try {
        const last = Number(window.localStorage.getItem(`dylaris.modrinthSync.${packId}`) || 0);
        if (Date.now() - last < EVERY_MS) return false;
        window.localStorage.setItem(`dylaris.modrinthSync.${packId}`, String(Date.now()));
    } catch { /* storage unavailable: check anyway */ }
    return true;
}

/** Imports up to PER_VISIT of the given versions, oldest first. */
export async function importFresh(
    fresh: ModrinthImportVersion[],
    importOne: (id: string) => Promise<ImportVersionResult>,
    stopped: () => boolean,
    onProgress: (done: number, total: number) => void,
): Promise<{ imported: number; problem?: string }> {
    let imported = 0;
    let problem: string | undefined;
    for (const v of fresh) {
        if (stopped() || imported >= PER_VISIT) break;
        onProgress(imported, Math.min(fresh.length, PER_VISIT));
        const r = await importOne(v.id);
        if (r.success) { imported++; continue; }
        if (r.status === 409) break; // a teammate or Core's own sync is importing it
        problem ??= `${v.versionNumber}: ${r.message || 'import failed'}`;
        // 422 is the version itself and fails every time; waiting for it would
        // hold back every newer one for good.
        if (r.status !== 422) break;
    }
    return { imported, problem };
}

export function useModrinthAutoSync(pack: Pack | null, enabled: boolean, onImported: () => void): AutoSyncState {
    const [state, setState] = useState<AutoSyncState>({ phase: 'idle' });
    const packId = pack?.id ?? 0;
    const bound = !!pack?.modrinthProjectId;
    useEffect(() => {
        setState({ phase: 'idle' });
        if (!enabled || !bound || !packId || !due(packId)) return;
        let stop = false;
        (async () => {
            const res = await listModrinthPackVersions(packId);
            if (stop || !res.success || !res.versions) return; // quiet: the manual sync reports errors
            const fresh = res.versions.filter(v => v.new && !v.buildId).sort((a, b) => a.datePublished.localeCompare(b.datePublished));
            if (!fresh.length) return;
            const { imported, problem } = await importFresh(fresh, id => importModrinthPackVersion(packId, id), () => stop, (done, total) => setState({ phase: 'running', done, total }));
            if (stop) return;
            if (imported) onImported();
            setState(problem ? { phase: 'failed', message: problem } : imported ? { phase: 'done', imported } : { phase: 'idle' });
        })();
        return () => { stop = true; };
    // onImported is a refresh callback; a new identity must not restart the sync.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [packId, bound, enabled]);
    return state;
}
