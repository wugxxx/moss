export type SqlParameter = null | number | bigint | string | Uint8Array;

export interface SqlResult {
  changes: number | bigint;
  lastInsertRowid: number | bigint;
}

export interface SqlStatement {
  get(...params: SqlParameter[]): unknown;
  all(...params: SqlParameter[]): unknown[];
  run(...params: SqlParameter[]): SqlResult;
}

/**
 * Synchronous SQLite connection contract.
 *
 * The repository intentionally keeps synchronous transaction semantics: the
 * application layer uses this boundary to group entity writes, processed
 * command receipts, and outbox inserts atomically. Hosts that provide an
 * asynchronous SQLite implementation should run this package behind the
 * long-lived workspace service instead of adapting every repository method.
 */
export interface SqlDatabase {
  readonly isTransaction: boolean;
  exec(sql: string): void;
  prepare(sql: string): SqlStatement;
  close(): void;
}

export function transaction<T>(db: SqlDatabase, run: () => T): T {
  if (db.isTransaction) return run();
  db.exec('BEGIN IMMEDIATE');
  try {
    const result = run();
    if (result && typeof (result as unknown as { then?: unknown }).then === 'function') {
      throw new Error('Transaction callbacks must be synchronous');
    }
    db.exec('COMMIT');
    return result;
  } catch (error) {
    try {
      db.exec('ROLLBACK');
    } catch {
      // The failed statement may already have ended the transaction.
    }
    throw error;
  }
}
