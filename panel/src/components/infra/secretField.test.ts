import { createElement } from 'react';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { SecretField, writeClipboard } from './DeployKit';

afterEach(() => { vi.unstubAllGlobals(); });

describe('writeClipboard', () => {
    // A panel on plain HTTP has no navigator.clipboard at all, so the call
    // throws before there is a promise to catch.
    it('reports a missing clipboard API instead of throwing', async () => {
        vi.stubGlobal('navigator', {});
        await expect(writeClipboard('k')).resolves.toBe(false);
    });
    it('reports a denied permission', async () => {
        vi.stubGlobal('navigator', { clipboard: { writeText: () => Promise.reject(new Error('denied')) } });
        await expect(writeClipboard('k')).resolves.toBe(false);
    });
    it('copies', async () => {
        const writeText = vi.fn(() => Promise.resolve());
        vi.stubGlobal('navigator', { clipboard: { writeText } });
        await expect(writeClipboard('k')).resolves.toBe(true);
        expect(writeText).toHaveBeenCalledWith('k');
    });
});

describe('SecretField', () => {
    it('starts blurred, copies on click and can always be revealed', () => {
        const html = renderToStaticMarkup(createElement(SecretField, { label: 'API key', value: 'dyl_x', copyOnClick: true }));
        expect(html).toContain('blur-[5px]');
        expect(html).toContain('aria-label="Copy API key"');
        expect(html).toContain('aria-label="Reveal API key"');
    });
});

// The new API key is shown once. Its dialog had its own blurred button with no
// reveal, so on plain HTTP the key was lost.
it('the one-time API key uses SecretField', () => {
    const src = readFileSync(join(__dirname, '../../app/(authed)/account/api-keys/page.tsx'), 'utf8');
    expect(src).toMatch(/<SecretField[^>]*value=\{revealedKey\.plaintext\}/);
    expect(src).not.toContain('navigator.clipboard');
});
