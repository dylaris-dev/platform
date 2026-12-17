import { describe, expect, it } from 'vitest';
import type { ImportVersionResult, ModrinthImportVersion } from '@/lib/api/packs';
import { importFresh } from './useModrinthAutoSync';

const versions = (n: number) => Array.from({ length: n }, (_, i) => ({ id: `v${i + 1}`, versionNumber: `${i + 1}` } as ModrinthImportVersion));
const run = async (n: number, answers: Record<string, number>) => {
    const tried: string[] = [];
    const res = await importFresh(versions(n), async id => {
        tried.push(id);
        return (answers[id] ? { success: false, status: answers[id], message: 'no' } : { success: true }) as ImportVersionResult;
    }, () => false, () => {});
    return { ...res, tried: tried.length };
};

describe('automatic Modrinth sync', () => {
    it('gets past versions that can never import', async () => {
        expect(await run(9, { v1: 422, v2: 422, v3: 422, v4: 422, v5: 422 })).toEqual({ imported: 4, problem: '1: no', tried: 9 });
    });
    it('imports at most five per visit', async () => {
        expect(await run(9, { v2: 422 })).toEqual({ imported: 5, problem: '2: no', tried: 6 });
    });
    it('stops at a failure that may pass later', async () => {
        expect(await run(3, { v2: 502 })).toEqual({ imported: 1, problem: '2: no', tried: 2 });
    });
    it('leaves a version someone else is importing to them', async () => {
        expect(await run(3, { v2: 409 })).toEqual({ imported: 1, problem: undefined, tried: 2 });
    });
});
