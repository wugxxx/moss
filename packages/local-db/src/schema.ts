import { createHash } from 'node:crypto';
import type { DatabaseSync } from 'node:sqlite';

export interface Migration {
  version: number;
  name: string;
  sql: string;
}

export const migrations: readonly Migration[] = [
  {
    version: 1,
    name: 'initial_workspace',
    sql: `
      CREATE TABLE workspaces (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        url TEXT,
        color TEXT,
        brand INTEGER NOT NULL DEFAULT 0,
        me TEXT NOT NULL,
        data TEXT NOT NULL,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE TABLE projects (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        data TEXT NOT NULL,
        rank INTEGER NOT NULL DEFAULT 0,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE INDEX projects_by_workspace
        ON projects(workspace_id, rank, id);

      CREATE TABLE tasks (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        project_id TEXT,
        data TEXT NOT NULL,
        description_text TEXT NOT NULL DEFAULT '',
        rank REAL NOT NULL DEFAULT 0,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE INDEX tasks_by_workspace
        ON tasks(workspace_id, deleted_at, rank, id);

      CREATE INDEX tasks_by_project
        ON tasks(workspace_id, project_id, deleted_at, rank, id);

      CREATE TABLE members (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE TABLE comments (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        task_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE INDEX comments_by_task
        ON comments(workspace_id, task_id, deleted_at, created_at);

      CREATE TABLE files (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        project_id TEXT,
        task_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE TABLE activity (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        project_id TEXT,
        task_id TEXT,
        data TEXT NOT NULL,
        created_at TEXT NOT NULL
      ) STRICT;

      CREATE INDEX activity_by_workspace
        ON activity(workspace_id, created_at DESC, id);

      CREATE TABLE saved_views (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL,
        project_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE TABLE workspace_settings (
        workspace_id TEXT NOT NULL,
        kind TEXT NOT NULL,
        data TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, kind)
      ) STRICT;

      CREATE TABLE processed_commands (
        workspace_id TEXT NOT NULL,
        client_command_id TEXT NOT NULL,
        result TEXT NOT NULL,
        created_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, client_command_id)
      ) STRICT;

      CREATE TABLE sync_outbox (
        local_sequence INTEGER PRIMARY KEY AUTOINCREMENT,
        workspace_id TEXT NOT NULL,
        client_command_id TEXT NOT NULL,
        device_id TEXT NOT NULL,
        command_type TEXT NOT NULL,
        entity_id TEXT,
        payload TEXT NOT NULL,
        base_revision INTEGER,
        revision INTEGER NOT NULL,
        state TEXT NOT NULL DEFAULT 'pending'
          CHECK (state IN ('pending', 'synced', 'conflict', 'failed')),
        attempts INTEGER NOT NULL DEFAULT 0,
        last_error TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        UNIQUE (workspace_id, client_command_id)
      ) STRICT;

      CREATE INDEX sync_outbox_pending
        ON sync_outbox(workspace_id, state, local_sequence);

      CREATE TABLE entity_tombstones (
        workspace_id TEXT NOT NULL,
        entity_type TEXT NOT NULL,
        entity_id TEXT NOT NULL,
        revision INTEGER NOT NULL,
        deleted_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, entity_type, entity_id)
      ) STRICT;

      CREATE TABLE sync_state (
        workspace_id TEXT PRIMARY KEY,
        server_cursor INTEGER NOT NULL DEFAULT 0,
        last_synced_at TEXT,
        updated_at TEXT NOT NULL
      ) STRICT;
    `,
  },
  {
    version: 2,
    name: 'sync_scheduling',
    sql: `
      ALTER TABLE sync_outbox ADD COLUMN actor_id TEXT NOT NULL DEFAULT '';
      ALTER TABLE sync_outbox ADD COLUMN retry_at TEXT;
      ALTER TABLE sync_outbox ADD COLUMN server_sequence INTEGER;
      ALTER TABLE sync_state ADD COLUMN last_state TEXT NOT NULL DEFAULT 'local';
      ALTER TABLE sync_state ADD COLUMN last_error TEXT;

      UPDATE sync_outbox
         SET actor_id = COALESCE((SELECT me FROM workspaces WHERE workspaces.id = sync_outbox.workspace_id), '')
       WHERE actor_id = '';

      CREATE INDEX sync_outbox_scheduled
        ON sync_outbox(workspace_id, state, retry_at, local_sequence);
    `,
  },
  {
    version: 3,
    name: 'relational_integrity',
    sql: `
      DELETE FROM members WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM projects WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM tasks WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM comments WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM files WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM saved_views WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM activity WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM workspace_settings WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM processed_commands WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM sync_outbox WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM entity_tombstones WHERE workspace_id NOT IN (SELECT id FROM workspaces);
      DELETE FROM sync_state WHERE workspace_id NOT IN (SELECT id FROM workspaces);

      UPDATE tasks
         SET project_id = NULL
       WHERE project_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM projects
            WHERE projects.id = tasks.project_id AND projects.workspace_id = tasks.workspace_id
         );
      UPDATE comments
         SET task_id = NULL
       WHERE task_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM tasks
            WHERE tasks.id = comments.task_id AND tasks.workspace_id = comments.workspace_id
         );
      UPDATE files
         SET project_id = NULL
       WHERE project_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM projects
            WHERE projects.id = files.project_id AND projects.workspace_id = files.workspace_id
         );
      UPDATE files
         SET task_id = NULL
       WHERE task_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM tasks
            WHERE tasks.id = files.task_id AND tasks.workspace_id = files.workspace_id
         );
      UPDATE saved_views
         SET project_id = NULL
       WHERE project_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM projects
            WHERE projects.id = saved_views.project_id AND projects.workspace_id = saved_views.workspace_id
         );
      UPDATE activity
         SET project_id = NULL
       WHERE project_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM projects
            WHERE projects.id = activity.project_id AND projects.workspace_id = activity.workspace_id
         );
      UPDATE activity
         SET task_id = NULL
       WHERE task_id IS NOT NULL
         AND NOT EXISTS (
           SELECT 1 FROM tasks
            WHERE tasks.id = activity.task_id AND tasks.workspace_id = activity.workspace_id
         );

      CREATE TABLE members_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0
      ) STRICT;

      CREATE TABLE projects_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        data TEXT NOT NULL,
        rank INTEGER NOT NULL DEFAULT 0,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0,
        UNIQUE (workspace_id, id)
      ) STRICT;

      CREATE TABLE tasks_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        project_id TEXT,
        data TEXT NOT NULL,
        description_text TEXT NOT NULL DEFAULT '',
        rank REAL NOT NULL DEFAULT 0,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0,
        UNIQUE (workspace_id, id),
        FOREIGN KEY (workspace_id, project_id) REFERENCES projects_new(workspace_id, id) ON DELETE RESTRICT
      ) STRICT;

      CREATE TABLE comments_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        task_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0,
        FOREIGN KEY (workspace_id, task_id) REFERENCES tasks_new(workspace_id, id) ON DELETE RESTRICT
      ) STRICT;

      CREATE TABLE files_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        project_id TEXT,
        task_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0,
        FOREIGN KEY (workspace_id, project_id) REFERENCES projects_new(workspace_id, id) ON DELETE RESTRICT,
        FOREIGN KEY (workspace_id, task_id) REFERENCES tasks_new(workspace_id, id) ON DELETE RESTRICT
      ) STRICT;

      CREATE TABLE activity_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        project_id TEXT,
        task_id TEXT,
        data TEXT NOT NULL,
        created_at TEXT NOT NULL,
        FOREIGN KEY (workspace_id, project_id) REFERENCES projects_new(workspace_id, id) ON DELETE RESTRICT,
        FOREIGN KEY (workspace_id, task_id) REFERENCES tasks_new(workspace_id, id) ON DELETE RESTRICT
      ) STRICT;

      CREATE TABLE saved_views_new (
        id TEXT PRIMARY KEY,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        project_id TEXT,
        data TEXT NOT NULL,
        deleted_at TEXT,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        revision INTEGER NOT NULL DEFAULT 0,
        FOREIGN KEY (workspace_id, project_id) REFERENCES projects_new(workspace_id, id) ON DELETE RESTRICT
      ) STRICT;

      CREATE TABLE workspace_settings_new (
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        kind TEXT NOT NULL,
        data TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, kind)
      ) STRICT;

      CREATE TABLE processed_commands_new (
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        client_command_id TEXT NOT NULL,
        result TEXT NOT NULL,
        created_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, client_command_id)
      ) STRICT;

      CREATE TABLE sync_outbox_new (
        local_sequence INTEGER PRIMARY KEY AUTOINCREMENT,
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        client_command_id TEXT NOT NULL,
        device_id TEXT NOT NULL,
        actor_id TEXT NOT NULL DEFAULT '',
        command_type TEXT NOT NULL,
        entity_id TEXT,
        payload TEXT NOT NULL,
        base_revision INTEGER,
        revision INTEGER NOT NULL,
        state TEXT NOT NULL DEFAULT 'pending'
          CHECK (state IN ('pending', 'synced', 'conflict', 'failed')),
        attempts INTEGER NOT NULL DEFAULT 0,
        last_error TEXT,
        retry_at TEXT,
        server_sequence INTEGER,
        created_at TEXT NOT NULL,
        updated_at TEXT NOT NULL,
        UNIQUE (workspace_id, client_command_id)
      ) STRICT;

      CREATE TABLE entity_tombstones_new (
        workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
        entity_type TEXT NOT NULL,
        entity_id TEXT NOT NULL,
        revision INTEGER NOT NULL,
        deleted_at TEXT NOT NULL,
        PRIMARY KEY (workspace_id, entity_type, entity_id)
      ) STRICT;

      CREATE TABLE sync_state_new (
        workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
        server_cursor INTEGER NOT NULL DEFAULT 0,
        last_synced_at TEXT,
        updated_at TEXT NOT NULL,
        last_state TEXT NOT NULL DEFAULT 'local',
        last_error TEXT
      ) STRICT;

      INSERT INTO members_new (id, workspace_id, data, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, data, deleted_at, created_at, updated_at, revision FROM members;
      INSERT INTO projects_new (id, workspace_id, data, rank, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, data, rank, deleted_at, created_at, updated_at, revision FROM projects;
      INSERT INTO tasks_new (id, workspace_id, project_id, data, description_text, rank, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, project_id, data, description_text, rank, deleted_at, created_at, updated_at, revision FROM tasks;
      INSERT INTO comments_new (id, workspace_id, task_id, data, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, task_id, data, deleted_at, created_at, updated_at, revision FROM comments;
      INSERT INTO files_new (id, workspace_id, project_id, task_id, data, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, project_id, task_id, data, deleted_at, created_at, updated_at, revision FROM files;
      INSERT INTO activity_new (id, workspace_id, project_id, task_id, data, created_at)
        SELECT id, workspace_id, project_id, task_id, data, created_at FROM activity;
      INSERT INTO saved_views_new (id, workspace_id, project_id, data, deleted_at, created_at, updated_at, revision)
        SELECT id, workspace_id, project_id, data, deleted_at, created_at, updated_at, revision FROM saved_views;
      INSERT INTO workspace_settings_new (workspace_id, kind, data, updated_at)
        SELECT workspace_id, kind, data, updated_at FROM workspace_settings;
      INSERT INTO processed_commands_new (workspace_id, client_command_id, result, created_at)
        SELECT workspace_id, client_command_id, result, created_at FROM processed_commands;
      INSERT INTO sync_outbox_new (
        local_sequence, workspace_id, client_command_id, device_id, actor_id, command_type, entity_id, payload,
        base_revision, revision, state, attempts, last_error, retry_at, server_sequence, created_at, updated_at
      )
        SELECT
          local_sequence, workspace_id, client_command_id, device_id, actor_id, command_type, entity_id, payload,
          base_revision, revision, state, attempts, last_error, retry_at, server_sequence, created_at, updated_at
        FROM sync_outbox;
      INSERT INTO entity_tombstones_new (workspace_id, entity_type, entity_id, revision, deleted_at)
        SELECT workspace_id, entity_type, entity_id, revision, deleted_at FROM entity_tombstones;
      INSERT INTO sync_state_new (workspace_id, server_cursor, last_synced_at, updated_at, last_state, last_error)
        SELECT workspace_id, server_cursor, last_synced_at, updated_at, last_state, last_error FROM sync_state;

      DROP TABLE comments;
      DROP TABLE files;
      DROP TABLE activity;
      DROP TABLE saved_views;
      DROP TABLE tasks;
      DROP TABLE projects;
      DROP TABLE members;
      DROP TABLE workspace_settings;
      DROP TABLE processed_commands;
      DROP TABLE sync_outbox;
      DROP TABLE entity_tombstones;
      DROP TABLE sync_state;

      ALTER TABLE members_new RENAME TO members;
      ALTER TABLE projects_new RENAME TO projects;
      ALTER TABLE tasks_new RENAME TO tasks;
      ALTER TABLE comments_new RENAME TO comments;
      ALTER TABLE files_new RENAME TO files;
      ALTER TABLE activity_new RENAME TO activity;
      ALTER TABLE saved_views_new RENAME TO saved_views;
      ALTER TABLE workspace_settings_new RENAME TO workspace_settings;
      ALTER TABLE processed_commands_new RENAME TO processed_commands;
      ALTER TABLE sync_outbox_new RENAME TO sync_outbox;
      ALTER TABLE entity_tombstones_new RENAME TO entity_tombstones;
      ALTER TABLE sync_state_new RENAME TO sync_state;

      CREATE INDEX projects_by_workspace
        ON projects(workspace_id, rank, id);
      CREATE INDEX tasks_by_workspace
        ON tasks(workspace_id, deleted_at, rank, id);
      CREATE INDEX tasks_by_project
        ON tasks(workspace_id, project_id, deleted_at, rank, id);
      CREATE INDEX comments_by_task
        ON comments(workspace_id, task_id, deleted_at, created_at);
      CREATE INDEX activity_by_workspace
        ON activity(workspace_id, created_at DESC, id);
      CREATE INDEX sync_outbox_pending
        ON sync_outbox(workspace_id, state, local_sequence);
      CREATE INDEX sync_outbox_scheduled
        ON sync_outbox(workspace_id, state, retry_at, local_sequence);
    `,
  },
];

function migrationChecksum(migration: Migration): string {
  return createHash('sha256').update(`${migration.version}\n${migration.name}\n${migration.sql}`).digest('hex');
}

export function migrate(db: DatabaseSync): number {
  db.exec('BEGIN IMMEDIATE');
  try {
    db.exec(`
      CREATE TABLE IF NOT EXISTS schema_migrations (
        version INTEGER PRIMARY KEY,
        name TEXT NOT NULL,
        applied_at TEXT NOT NULL
      ) STRICT;
    `);
    const columns = db.prepare('PRAGMA table_info(schema_migrations)').all() as unknown as Array<{ name: string }>;
    if (!columns.some(column => column.name === 'checksum')) {
      db.exec('ALTER TABLE schema_migrations ADD COLUMN checksum TEXT');
    }

    const applied = new Map(
      (db.prepare('SELECT version, checksum FROM schema_migrations').all() as unknown as Array<{ version: number; checksum: string | null }>).map(row => [
        Number(row.version),
        row.checksum,
      ]),
    );

    let latest = 0;
    for (const migration of migrations) {
      const checksum = migrationChecksum(migration);
      if (applied.has(migration.version)) {
        const stored = applied.get(migration.version);
        if (stored && stored !== checksum) throw new Error(`Migration ${migration.version} checksum mismatch`);
        if (!stored) {
          db.prepare('UPDATE schema_migrations SET checksum = ? WHERE version = ?').run(checksum, migration.version);
        }
        latest = migration.version;
        continue;
      }

      db.exec(migration.sql);
      db.prepare('INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (?, ?, ?, ?)').run(
        migration.version,
        migration.name,
        checksum,
        new Date().toISOString(),
      );
      latest = migration.version;
    }

    db.exec('COMMIT');
    return latest;
  } catch (error) {
    try {
      db.exec('ROLLBACK');
    } catch {
      // SQLite already rolled back the failed migration.
    }
    throw error;
  }
}
