import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import BedrockOwn from './BedrockOwn';
import { OWN_NEEDS_BYON } from '@/lib/bedrock';

const base = {
    domain: 'play.example.com', mode: 'own' as 'own' | 'edge' | 'off', target: 'mc_abc:19132', defaultTarget: 'mc_abc:19132',
    targetHelp: 'help', trustedProxy: '127.0.0.1', ownOk: true, ownWhy: '', busy: false,
    onMode: () => {}, onSaveOwn: async () => null,
};
const render = (over: Partial<typeof base> = {}) => renderToStaticMarkup(createElement(BedrockOwn, { ...base, ...over }));

describe('BedrockOwn', () => {
    it('renders own-Geyser choice and snippet', () => {
        const html = render();
        for (const label of ['Off', 'Geyser at Dylaris', 'Own Geyser']) expect(html).toContain(label);
        expect(html).toContain('value="mc_abc:19132"');
        expect(html).toContain('signaling-trusted-proxies: [127.0.0.1]');
        expect(html).toContain('prefer-signaling-proxy-address: true');
        expect(html).toContain('Keep Geyser up to date');
    });
    it('hides own for non-BYON server', () => {
        const html = render({ mode: 'edge', target: undefined, ownOk: false, ownWhy: OWN_NEEDS_BYON });
        expect(html).toContain(OWN_NEEDS_BYON);
        expect(html).toMatch(new RegExp(`<button title="${OWN_NEEDS_BYON}"[^>]* disabled=""[^>]*>Own Geyser`));
        expect(html).not.toContain('signaling-trusted-proxies');
    });
    it('puts the BYON placeholder into the snippet', () => {
        expect(render({ trustedProxy: '<link container address>' })).toContain('&lt;link container address&gt;');
    });
});
