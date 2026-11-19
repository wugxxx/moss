/* ---------- vocab ---------- */
import { t } from '../i18n/index.js';
import { LABEL_COLOR_IDS } from '@moss/contracts';

export const STATUSES = [
  {
    id: 'backlog',
    get name() {
      return t('vocab.status.backlog');
    },
  },
  {
    id: 'todo',
    get name() {
      return t('vocab.status.todo');
    },
  },
  {
    id: 'progress',
    get name() {
      return t('vocab.status.progress');
    },
  },
  {
    id: 'review',
    get name() {
      return t('vocab.status.review');
    },
  },
  {
    id: 'done',
    get name() {
      return t('vocab.status.done');
    },
  },
];
export const ST = Object.fromEntries(STATUSES.map(s => [s.id, s]));
export const statusMeta = id => ST[id] || ST.todo;
export const PRIOS = [
  {
    id: 'urgent',
    get name() {
      return t('vocab.priority.urgent');
    },
    w: 4,
  },
  {
    id: 'high',
    get name() {
      return t('vocab.priority.high');
    },
    w: 3,
  },
  {
    id: 'medium',
    get name() {
      return t('vocab.priority.medium');
    },
    w: 2,
  },
  {
    id: 'low',
    get name() {
      return t('vocab.priority.low');
    },
    w: 1,
  },
  {
    id: 'none',
    get name() {
      return t('vocab.priority.none');
    },
    w: 0,
  },
];
export const PR = Object.fromEntries(PRIOS.map(p => [p.id, p]));
export const priorityMeta = id => PR[id] || PR.none;
export const LABEL_COLORS = LABEL_COLOR_IDS.map(id => ({ id, c: `var(--${id})` }));
export const labelColorValue = value => LABEL_COLORS.find(color => color.id === value)?.c || LABEL_COLORS.at(-1).c;
export const PSTAT = {
  planning: {
    get name() {
      return t('vocab.projectStatus.planning');
    },
    c: 'var(--gray)',
  },
  active: {
    get name() {
      return t('vocab.projectStatus.active');
    },
    c: 'var(--blue)',
  },
  risk: {
    get name() {
      return t('vocab.projectStatus.risk');
    },
    c: 'var(--red)',
  },
  hold: {
    get name() {
      return t('vocab.projectStatus.hold');
    },
    c: 'var(--amber)',
  },
  complete: {
    get name() {
      return t('vocab.projectStatus.complete');
    },
    c: 'var(--green)',
  },
};
export const projectStatusMeta = id => PSTAT[id] || PSTAT.planning;
export const RECURRENCES = [
  { id: '', key: 'popovers.doesNotRepeat' },
  { id: 'daily', key: 'popovers.daily' },
  { id: 'weekly', key: 'popovers.weekly' },
  { id: 'biweekly', key: 'popovers.everyTwoWeeks' },
  { id: 'monthly', key: 'popovers.monthly' },
];
export const recurrenceLabel = id => {
  const item = RECURRENCES.find(recurrence => recurrence.id === (id || ''));
  return item ? t(item.key) : '';
};
export const PCOLORS = {
  indigo: '#4e765f',
  blue: '#7899a0',
  violet: '#8d7b9d',
  teal: '#6e9888',
  rose: '#ae786f',
  amber: '#a88742',
  green: '#4e765f',
  slate: '#81776e',
};
export const PICONS = [
  'globe',
  'smartphone',
  'megaphone',
  'rocket',
  'component',
  'building-2',
  'layout-grid',
  'palette',
  'code',
  'briefcase',
  'target',
  'layers',
  'zap',
  'heart',
  'folder',
  'sparkles',
];
