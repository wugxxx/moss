import { mkdirSync } from 'node:fs';
import { dirname } from 'node:path';
import { openNodeSqliteFile, type NodeSqliteDatabase } from './node-sqlite.js';
import type { SqlDatabase } from './sql.js';
import { prepareWorkspaceDatabase } from './workspace-database.js';

export interface OpenDatabaseOptions {
  path: string;
  wal?: boolean;
  migrate?: boolean;
}

export type WorkspaceDatabase = SqlDatabase;

export function openDatabase({ path, wal = true, migrate: shouldMigrate = true }: OpenDatabaseOptions): NodeSqliteDatabase {
  if (path !== ':memory:') mkdirSync(dirname(path), { recursive: true });

  const db = openNodeSqliteFile(path, {
    enableForeignKeyConstraints: true,
    timeout: 5_000,
  });

  return prepareWorkspaceDatabase(db, {
    wal: wal && path !== ':memory:',
    migrate: shouldMigrate,
  });
}
