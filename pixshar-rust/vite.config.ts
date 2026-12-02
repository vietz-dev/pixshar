import { fileURLToPath } from 'node:url';
import inertia from '@inertiajs/vite';
import react from '@vitejs/plugin-react';
import laravel from 'laravel-vite-plugin';
import { defineConfig, lazyPlugins } from 'vite-plus';

const path = (relative: string) => fileURLToPath(new URL(relative, import.meta.url));

export default defineConfig({
    lint: {
        ignorePatterns: ['public/**', 'bootstrap/ssr/**', 'storage/**', 'target/**'],
        options: { denyWarnings: true, typeAware: true, typeCheck: true },
    },
    fmt: {
        printWidth: 120,
        tabWidth: 4,
        singleQuote: true,
        ignorePatterns: ['**/*.md', 'resources/views/**'],
    },
    resolve: {
        alias: [
            { find: '@/components/AlertDialog', replacement: path('./resources/js/ConfirmAction.tsx') },
            { find: '@', replacement: path('../apps/web/src') },
            { find: 'next-intl', replacement: 'use-intl' },
            { find: 'next/navigation', replacement: path('./resources/js/navigation.ts') },
            { find: 'next/link', replacement: path('./resources/js/Link.tsx') },
        ],
        dedupe: ['react', 'react-dom', 'use-intl', '@chakra-ui/react'],
    },
    plugins: lazyPlugins(() => [
        laravel({
            input: 'resources/js/app.tsx',
            refresh: ['resources/views/**'],
            detectTls: false,
        }),
        inertia(),
        react(),
    ]),
    server: {
        host: 'localhost',
        fs: { allow: [path('..')] },
        watch: { ignored: ['**/storage/**', '**/target/**'] },
    },
});
