export const TASK_RECURRENCES = ['daily', 'weekly', 'biweekly', 'monthly'] as const;

export type TaskRecurrence = (typeof TASK_RECURRENCES)[number];

const LEGACY_RECURRENCES: Record<string, TaskRecurrence> = {
  Daily: 'daily',
  Weekly: 'weekly',
  'Every 2 weeks': 'biweekly',
  Monthly: 'monthly',
};

/** Accepts stable recurrence ids and the English labels persisted by older builds. */
export function normalizeTaskRecurrence(value: unknown): TaskRecurrence | null {
  if (typeof value !== 'string') return null;
  const key = value.trim();
  if ((TASK_RECURRENCES as readonly string[]).includes(key)) return key as TaskRecurrence;
  return LEGACY_RECURRENCES[key] ?? null;
}
