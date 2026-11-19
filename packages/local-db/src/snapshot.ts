import type { Activity, Comment, FileRecord, Member, Project, SavedView, Task } from '@moss/contracts';

export interface SnapshotRow {
  id: string;
  workspace_id: string;
  data: string;
  deleted_at: string | null;
  revision: number;
}

export function parseRow<T>(row: { data: string }): T {
  const data = row.data;
  if (typeof data !== 'string') throw new Error('Stored entity is corrupted');
  return JSON.parse(data) as T;
}

export { normalizeWorkspaceSnapshot as normalizeSnapshot } from '@moss/contracts';

export type RowByEntity = {
  task: Task;
  project: Project;
  member: Member;
  comment: Comment;
  file: FileRecord;
  savedView: SavedView;
  activity: Activity;
};
