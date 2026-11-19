import type { TaskRecurrence } from './recurrence.js';

export type EntityId = string;
/** Calendar date in `YYYY-MM-DD` form. */
export type IsoDate = `${number}-${number}-${number}`;
/** ISO-8601 timestamp with a time component. */
export type IsoTimestamp = `${IsoDate}T${number}:${number}:${number}${string}`;

export type TaskStatus = 'backlog' | 'todo' | 'progress' | 'review' | 'done';
export type TaskPriority = 'urgent' | 'high' | 'medium' | 'low' | 'none';
export type ProjectStatus = 'planning' | 'active' | 'risk' | 'hold' | 'complete';
export type MemberRole = 'Owner' | 'Admin' | 'Member' | 'Guest';
export type MemberStatus = 'active' | 'invited' | 'inactive' | 'suspended';
export type ActivityVerb =
  | 'completed'
  | 'moved'
  | 'renamed'
  | 'assigned'
  | 'changed priority of'
  | 'changed due date of'
  | 'changed start date of'
  | 'updated labels on'
  | 'set repeat on'
  | 'estimated'
  | 'updated dependencies of'
  | 'added subtask to'
  | 'removed a subtask from'
  | 'updated subtasks on'
  | 'added a file to'
  | 'removed a file from'
  | 'updated the description of'
  | 'updated'
  | 'renamed project'
  | 'changed status of project'
  | 'updated project'
  | 'created'
  | 'archived'
  | 'restored'
  | 'created project'
  | 'commented on';

export type EntityKind = 'workspace' | 'member' | 'project' | 'task' | 'comment' | 'file' | 'savedView' | 'event' | 'label';

export interface EntityReference {
  type: EntityKind;
  ids: EntityId[];
}

/** Primary entities touched by a command plus any rows removed or rewritten by cascade. */
export interface AffectedEntities extends EntityReference {
  cascaded?: EntityReference[];
}

export interface Subtask {
  id: EntityId;
  title: string;
  done: boolean;
  due?: IsoDate | null;
  assignee?: EntityId | null;
  note?: string;
}

export interface Attachment {
  id: EntityId;
  name: string;
  type: string;
  size: string;
  by: EntityId | null;
  at: number;
  contentType?: string | null;
  byteSize?: number | null;
  sha256?: string | null;
  storageKey?: string | null;
}

export interface LabelDefinition {
  id: EntityId;
  name: string;
  color: string;
}

export interface Task {
  id: EntityId;
  project: EntityId;
  key: string;
  title: string;
  status: TaskStatus;
  assignee: EntityId | null;
  priority: TaskPriority;
  due: IsoDate | null;
  start: IsoDate | null;
  labels: string[];
  subtasks: Subtask[];
  attachments: Attachment[];
  deps: EntityId[];
  desc: string;
  estimate: string | null;
  created: number;
  updated: number;
  order: number;
  fav: boolean;
  recur: TaskRecurrence | null;
  completedAt?: number | null;
  prevStatus?: TaskStatus | null;
  archived?: boolean;
  archivedAt?: number | null;
  revision: number;
}

export interface Project {
  id: EntityId;
  key: string;
  name: string;
  icon: string;
  color: string;
  status: ProjectStatus;
  team: string;
  lead: EntityId;
  due: IsoDate;
  start: IsoDate;
  fav: boolean;
  members: EntityId[];
  desc: string;
  milestones: Array<{ name: string; date: IsoDate }>;
  last: number;
  seq?: number;
  archived?: boolean;
  archivedAt?: number | null;
  private?: boolean;
  revision: number;
}

export interface Member {
  id: EntityId;
  name: string;
  email: string;
  role: MemberRole;
  team: string;
  title: string;
  c: string;
  status: MemberStatus;
  last: number | null;
  tz: string;
}

export interface Comment {
  id: EntityId;
  task: EntityId;
  by: EntityId;
  at: number;
  text: string;
  re: Record<string, EntityId[]>;
}

export interface Activity {
  id: EntityId;
  by: EntityId | null;
  verb: ActivityVerb;
  task: EntityId | null;
  project: EntityId | null;
  at: number;
  extra: string;
}

export interface FileRecord {
  id: EntityId;
  project: EntityId;
  task?: EntityId | null;
  name: string;
  type: string;
  size: string;
  by: EntityId | null;
  at: number;
  contentType?: string | null;
  byteSize?: number | null;
  sha256?: string | null;
  storageKey?: string | null;
}

export interface SavedView {
  id: EntityId;
  project: EntityId;
  name: string;
  type: string;
  filters: Array<{ f: string; op: string; v: string[] }>;
}

export interface CalendarEvent {
  id: EntityId;
  title: string;
  date: IsoDate;
  time: string;
  project: EntityId;
  notes?: string;
}

export interface WorkspaceSummary {
  id: EntityId;
  name: string;
  c?: string;
  plan?: string;
  brand?: boolean;
  [key: string]: unknown;
}

export interface NotificationRecord {
  id: EntityId;
  [key: string]: unknown;
}

export interface SessionRecord {
  id: EntityId;
  [key: string]: unknown;
}

export interface InvoiceRecord {
  id: EntityId;
  [key: string]: unknown;
}

export interface WorkspaceSnapshot {
  ws: {
    name: string;
    url?: string;
    c?: string;
    brand?: boolean;
  };
  workspaces: WorkspaceSummary[];
  me: EntityId;
  members: Member[];
  projects: Project[];
  tasks: Task[];
  labels: LabelDefinition[];
  comments: Comment[];
  activity: Activity[];
  notifs: NotificationRecord[];
  files: FileRecord[];
  events: CalendarEvent[];
  projOrder: EntityId[];
  savedViews: SavedView[];
  recentSearches: string[];
  sessions: SessionRecord[];
  invoices: InvoiceRecord[];
  tfa: boolean;
  notifPrefs: Record<string, boolean>;
}
