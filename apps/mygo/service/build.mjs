import { build } from 'esbuild';
import { Resvg } from '@resvg/resvg-js';
import { mkdir, writeFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { BRAND_MARK_SVG } from '../../../src/core/brand.js';

const serviceDirectory = dirname(fileURLToPath(import.meta.url));
const workspaceRoot = resolve(serviceDirectory, '../../..');
const output = resolve(serviceDirectory, 'dist');
await mkdir(output, { recursive: true });
await writeFile(resolve(output, 'icon.png'), new Resvg(BRAND_MARK_SVG).render().asPng());

await build({
  absWorkingDir: workspaceRoot,
  entryPoints: [resolve(serviceDirectory, 'workspace.ts')],
  outfile: resolve(serviceDirectory, 'dist/workspace.js'),
  bundle: true,
  format: 'iife',
  platform: 'neutral',
  target: 'es2020',
  legalComments: 'none',
  logLevel: 'info',
});
