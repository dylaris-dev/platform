import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import BedrockOwn from './BedrockOwn';
import { BYON_PROXIES, OWN_NEEDS_BYON, type BedrockMode, type Edition } from '@/lib/bedrock';

const base = {
    domain: 'play.example.com', edition: 'both' as Edition, mode: 'own' as BedrockMode, target: 'mc_abc:19132', defaultTarget: 'mc_abc:19132',
    targetHelp: 'help', trustedProxies: ['127.0.0.1'], ownOk: true, ownWhy: '', busy: false,
    onEdge: async () => null, onSaveOwn: async () => null,
};
const render = (over: Partial<typeof base> = {}) => renderToStaticMarkup(createElement(BedrockOwn, { ...base, ...over }));

describe('BedrockOwn', () => {
    it('renders own-Geyser choice and snippet', () => {
        const html = render();
        for (const label of ['Geyser at Dylaris', 'Own Geyser']) expect(html).toContain(label);
        expect(html).not.toContain('>Off<');
        expect(html).toMatch(/aria-checked="true"[^>]*data-checked="">Own Geyser/);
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
    it('lists Docker address pools for a BYON node', () => {
        const html = render({ trustedProxies: BYON_PROXIES });
        expect(html).toContain('172.16.0.0/12');
        expect(html).toContain('192.168.0.0/16');
        expect(html).toContain('Docker networks on this machine');
        expect(render()).not.toContain('172.16.0.0/12');
    });
    it('shows no provider choice for a Java-only edition', () => {
        expect(render({ edition: 'java', mode: 'edge', target: undefined })).toBe('');
    });
});

it('keys the stateful part by the stored state, so a draft cannot return', () => {
    const src = readFileSync(join(__dirname, 'BedrockOwn.tsx'), 'utf8');
    expect(src).toMatch(/<OwnInner key=\{ownTag\(props\.edition, props\.mode, props\.target\)\}/);
});
