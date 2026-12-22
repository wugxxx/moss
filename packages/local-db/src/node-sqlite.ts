import { DatabaseSync, type StatementSync } from 'node:sqlite';
import type { SqlDatabase, SqlParameter, SqlResult, SqlStatement } from './sql.js';

class NodeSqliteStatement implements SqlStatement {
  constructor(private readonly statement: StatementSync) {}

  get(...params: SqlParameter[]): unknown {
    return this.statement.get(...(params as never[]));
  }

  all(...params: SqlParameter[]): unknown[] {
    return this.statement.all(...(params as never[]));
  }

  run(...params: SqlParameter[]): SqlResult {
    return this.statement.run(...(params as never[]));
  }
}

/**
 * Node's built-in SQLite adapter. Keep every `node:sqlite` import in this file
 * so an embedded runtime can provide the same `SqlDatabase` port without
 * pulling Node built-ins into the workspace service.
 */
export class NodeSqliteDatabase implements SqlDatabase {
  constructor(private readonly database: DatabaseSync) {}

  get isTransaction(): boolean {
    return this.database.isTransaction;
  }

  exec(sql: string): void {
    this.database.exec(sql);
  }

  prepare(sql: string): SqlStatement {
    return new NodeSqliteStatement(this.database.prepare(sql));
  }

  close(): void {
    this.database.close();
  }
}

export function openNodeSqliteDatabase(database: DatabaseSync): NodeSqliteDatabase {
  return new NodeSqliteDatabase(database);
}

export function openNodeSqliteFile(
  path: string,
  options: {
    enableForeignKeyConstraints?: boolean;
    timeout?: number;
  } = {},
): NodeSqliteDatabase {
  return openNodeSqliteDatabase(new DatabaseSync(path, options));
}
