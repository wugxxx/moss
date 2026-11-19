/* ---------- SEARCH RESULTS ---------- */
import { esc } from '../core/utils.js';
import { ic } from '../core/icons.js';
import { D, S, allTasks, pColor, proj, visibleProjects } from '../core/store.js';
import { empty, fileInfo, hl, pIcon, pStatus, stIcon } from '../ui/helpers.js';
import { t } from '../i18n/index.js';

export function searchAll(q, includeArchived = S.ui.searchArchived) {
  q = (q || '').trim().toLowerCase();
  if (!q) return { tasks: [], projects: [], files: [] };
  const has = s => (s || '').toLowerCase().includes(q);
  const tasks = includeArchived ? D().tasks : allTasks();
  const projects = includeArchived ? D().projOrder.map(proj).filter(Boolean) : visibleProjects();
  const files = includeArchived ? D().files : D().files.filter(file => !proj(file.project)?.archived);
  return {
    tasks: tasks.filter(item => has(item.title) || has(item.key) || has(item.desc.replace(/<[^>]+>/g, ''))).slice(0, 30),
    projects: projects.filter(p => has(p.name) || has(p.desc)),
    files: files.filter(f => has(f.name)),
  };
}
export function pageSearch() {
  const q = S.ui.searchQ;
  const includeArchived = !!S.ui.searchArchived;
  const r = searchAll(q, includeArchived);
  const cat = S.ui.searchCat;
  const cats = [
    ['all', t('search.categories.all')],
    ['tasks', t('search.categories.tasks')],
    ['projects', t('search.categories.projects')],
    ['files', t('search.categories.files')],
  ];
  const total = Object.values(r).reduce((a, b) => a + b.length, 0);
  const sec = (k, title, html) =>
    (cat === 'all' || cat === k) && r[k].length
      ? `<section style="margin-bottom:22px"><div class="eyebrow" style="margin-bottom:6px">${title} · ${r[k].length}</div><div class="panel" style="overflow:hidden">${html}</div></section>`
      : '';
  let body = `<div class="panel">${empty('search-x', t('common.noResults'), t('search.nothingMatches', { query: q }), `<button class="btn btn-secondary btn-sm" data-a="setSearch" data-q="">${t('search.clearSearch')}</button>`)}</div>`;
  if (!q) {
    body = `<div class="row" style="gap:6px;flex-wrap:wrap"><span class="faint" style="font-size:12.5px">${t('search.recent')}</span>${D()
      .recentSearches.map(s => `<button class="badge" data-a="setSearch" data-q="${esc(s)}">${ic('history', 11)}${esc(s)}</button>`)
      .join('')}</div>`;
  } else if (total) {
    body =
      sec(
        'tasks',
        t('search.categories.tasks'),
        r.tasks
          .map(item => {
            const project = proj(item.project);
            return `<div class="mini" data-a="openTask" data-id="${esc(item.id)}">${stIcon(item.status)}<span class="mono faint" style="font-size:11px">${esc(item.key)}</span><span class="tt">${hl(item.title, q)}</span><span class="pj"><span class="pdot" style="--c:${pColor(project)}"></span>${esc(project?.name ?? '')}</span></div>`;
          })
          .join(''),
      ) +
      sec(
        'projects',
        t('search.categories.projects'),
        r.projects
          .map(
            project =>
              `<div class="mini" data-a="go" data-r="project" data-id="${esc(project.id)}">${pIcon(project, '', 13)}<span class="tt">${hl(project.name, q)} <span class="faint" style="font-size:12px">— ${esc(project.desc.slice(0, 70))}…</span></span>${pStatus(project.status)}</div>`,
          )
          .join(''),
      ) +
      sec(
        'files',
        t('search.categories.files'),
        r.files
          .map(
            file =>
              `<div class="mini" data-a="go" data-r="project" data-id="${esc(file.project)}" data-tab="files"><span class="ftype" style="--c:${fileInfo(file.type).c}">${ic(fileInfo(file.type).i, 14)}</span><span class="tt">${hl(file.name, q)}</span><span class="faint" style="font-size:12px">${esc(file.size)} · ${esc(proj(file.project)?.name ?? '')}</span></div>`,
          )
          .join(''),
      );
  }
  return `<div class="page" style="max-width:860px">
    <div class="inwrap" style="margin-bottom:14px">${ic('search', 16)}<input class="input input-lg" id="search-page-q" data-in="searchQ" placeholder="${t('search.placeholder')}" value="${esc(q)}" style="padding-left:34px;font-size:15px" aria-label="${t('common.search')}"></div>
    <div class="row" style="align-items:center;gap:12px;flex-wrap:wrap;margin-bottom:18px">
      <div class="tabs" style="flex:1;margin-bottom:0">${cats.map(([k, n]) => `<button class="tab ${cat === k ? 'on' : ''}" data-a="set" data-k="searchCat" data-v="${k}">${n}<span class="cnt">${k === 'all' ? total : r[k].length}</span></button>`).join('')}</div>
      <label class="row" style="gap:7px;font-size:12.5px;color:var(--text-2);cursor:pointer"><input type="checkbox" class="toggle" data-in="searchArchived" ${includeArchived ? 'checked' : ''}>${t('search.includeArchived')}</label>
    </div>
    ${body}
  </div>`;
}
