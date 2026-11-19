import { defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';
import electron from 'vite-plugin-electron/simple';
import { lucideSubset } from './scripts/lucide-subset.mjs';

const workspaceAliases = {
  '@moss/contracts': fileURLToPath(new URL('./packages/contracts/src/index.ts', import.meta.url)),
  '@moss/domain': fileURLToPath(new URL('./packages/domain/src/index.ts', import.meta.url)),
  '@moss/application': fileURLToPath(new URL('./packages/application/src/index.ts', import.meta.url)),
  '@moss/client': fileURLToPath(new URL('./packages/client/src/index.ts', import.meta.url)),
  '@moss/local-db': fileURLToPath(new URL('./packages/local-db/src/index.ts', import.meta.url)),
  '@moss/sync-core': fileURLToPath(new URL('./packages/sync-core/src/index.ts', import.meta.url)),
};

const CONTENT_SECURITY_POLICY =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self' ws://localhost:* http://localhost:*; object-src 'none'; base-uri 'none'; frame-src 'none'";

function cspMeta() {
  return {
    name: 'moss-csp-meta',
    transformIndexHtml() {
      return [
        {
          tag: 'meta',
          attrs: { 'http-equiv': 'Content-Security-Policy', content: CONTENT_SECURITY_POLICY },
          injectTo: 'head-prepend',
        },
      ];
    },
  };
}

export default defineConfig(({ mode }) => {
  const desktop = mode === 'desktop';
  return {
    plugins: [
      cspMeta(),
      lucideSubset(),
      ...(desktop
        ? [
            electron({
              main: {
                entry: 'apps/desktop/src/main.ts',
                vite: {
                  resolve: { alias: workspaceAliases },
                },
                onstart({ startup }) {
                  void startup(['.', ...(process.env.ELECTRON_EXTRA_LAUNCH_ARGS?.split(' ').filter(Boolean) ?? [])]);
                },
              },
              preload: {
                input: 'apps/desktop/src/preload.ts',
                vite: {
                  resolve: { alias: workspaceAliases },
                },
              },
            }),
          ]
        : []),
    ],
    resolve: { alias: workspaceAliases },
    build: {
      rollupOptions: {
        input: {
          main: fileURLToPath(new URL('./index.html', import.meta.url)),
          tray: fileURLToPath(new URL('./tray.html', import.meta.url)),
        },
      },
    },
    server: { port: 8080 },
  };
});
