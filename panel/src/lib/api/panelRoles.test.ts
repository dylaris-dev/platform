import { afterEach, describe, expect, it, vi } from 'vitest';
import { updatePanelRole } from './panelRoles';

afterEach(() => vi.unstubAllGlobals());

// Core refuses an update that adds a capability without the operator's own
// credential, so dropping it here would make every such edit fail.
describe('updatePanelRole', () => {
    it('sends the credential only when there is one', async () => {
        const fetchMock = vi.fn(async (_url: string, _init: RequestInit) => new Response(JSON.stringify({ success: true }), { status: 200 }));
        vi.stubGlobal('fetch', fetchMock);

        await updatePanelRole(3, 'Support', ['users.read'], { password: 'pw', code: '' });
        await updatePanelRole(3, 'Support', ['users.read']);

        const bodies = fetchMock.mock.calls.map(([, init]) => JSON.parse(String(init.body)));
        expect(bodies).toEqual([
            { name: 'Support', capabilities: ['users.read'], reauth: { password: 'pw', code: '' } },
            { name: 'Support', capabilities: ['users.read'] },
        ]);
    });
});
