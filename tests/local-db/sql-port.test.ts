import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { sha256Hex } from '../../packages/local-db/src/sha256.js';

const sourceDirectory = fileURLToPath(new URL('../../packages/local-db/src', import.meta.url));

describe('SQLite adapter boundary', () => {
  it('keeps node:sqlite imports inside the Node adapter', () => {
    const files = readdirSync(sourceDirectory)
      .filter(file => file.endsWith('.ts'))
      .filter(file => readFileSync(join(sourceDirectory, file), 'utf8').includes('node:sqlite'));

    expect(files).toEqual(['node-sqlite.ts']);
  });

  it('computes migration-compatible SHA-256 checksums without node:crypto', () => {
    const samples = ['', 'abc', 'Moss workspace migration', '任务 · 工作区 · migration', 'a'.repeat(1_000)];
    for (const sample of samples) {
      expect(sha256Hex(sample)).toBe(createHash('sha256').update(sample).digest('hex'));
    }
  });
});
