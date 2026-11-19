import type { DatabaseSync } from 'node:sqlite';

export function transaction<T>(db: DatabaseSync, run: () => T): T {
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
