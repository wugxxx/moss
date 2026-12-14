import { migrate } from './schema.js';
import type { SqlDatabase } from './sql.js';

export interface PrepareWorkspaceDatabaseOptions {
  wal?: boolean;
  migrate?: boolean;
}

/**
 * Applies the connection-local pragmas and schema migrations required by the
 * workspace repository. Portable runtimes can supply their own synchronous
 * SQLite connection and reuse the exact Node initialization path.
 */
export function prepareWorkspaceDatabase<Database extends SqlDatabase>(
  db: Database,
  { wal = true, migrate: shouldMigrate = true }: PrepareWorkspaceDatabaseOptions = {},
): Database {
  if (wal) db.exec('PRAGMA journal_mode = WAL');
  db.exec('PRAGMA foreign_keys = ON');
  db.exec('PRAGMA busy_timeout = 5000');
  db.exec('PRAGMA synchronous = NORMAL');
  if (shouldMigrate) migrate(db);
  return db;
}
