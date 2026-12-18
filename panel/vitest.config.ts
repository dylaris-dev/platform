import path from 'node:path'
import { defineConfig } from 'vitest/config'

export default defineConfig({
    resolve: {
        // One React for the SDK and react-dom/server: the SDK may sit in a hoisted node_modules with its own copy.
        dedupe: ['react', 'react-dom'],
        // Mirrors the "@/*" -> "./src/*" path alias in tsconfig.json so tests
        // can import modules (like lib/api/rcon.ts) that use it, same as the
        // Next.js build already does.
        alias: {
            '@': path.resolve(__dirname, './src'),
        },
    },
    test: {
        environment: 'node',
        server: { deps: { inline: [/@ui-sdk/] } },
        include: ['src/**/*.test.ts'],
        passWithNoTests: true,
    },
})
