import { fileURLToPath } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

const src = fileURLToPath(new URL('./src', import.meta.url));

// Gebaut wird nach dist/, das Go-Binary bettet den Ordner per go:embed ein.
export default defineConfig({
    plugins: [react(), tailwindcss()],
    resolve: {
        alias: [
            { find: '@inertiajs/react', replacement: `${src}/lib/inertia.tsx` },
            { find: '@', replacement: src },
        ],
    },
    // assetsInlineLimit 0: keine data:-URIs, die CSP erlaubt Schriften und Bilder nur vom eigenen Ursprung.
    build: { outDir: 'dist', emptyOutDir: true, assetsDir: 'assets', assetsInlineLimit: 0, chunkSizeWarningLimit: 1500 },
    server: { proxy: { '/api': 'http://127.0.0.1:7420', '/auth': 'http://127.0.0.1:7420' } },
});
