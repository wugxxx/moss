/* ---------- HOME: work overview ---------- */
import { TODAY, dateFormatter, diffD, dOff, esc, fmtDate, parse } from '../core/utils.js';
import { ic } from '../core/icons.js';
import { allTasks, isOver, me, tasksOf, visibleProjects } from '../core/store.js';
import { empty, pIcon, progBar } from '../ui/helpers.js';
import { t } from '../i18n/index.js';

const heat = n => (n === 0 ? '' : `style="--heat:color-mix(in srgb, var(--accent) ${Math.min(10 + n * 3, 40)}%, transparent)"`);

function dueCell(date, i, count) {
  const d = parse(date);
  const label = i === 0 ? t('time.today') : `${d.getMonth() + 1}.${String(d.getDate()).padStart(2, '0')}`;
  return `<div class="due-cell ${i === 0 ? 'today' : ''}" ${heat(count)} data-a="go" data-r="calendar" role="link" tabindex="0" aria-label="${label}">
    <span class="dd">${label}</span>
    <span class="dn ${count ? '' : 'empty'}">${count || '—'}</span>
  </div>`;
}

function projectRow(p) {
  const ts = tasksOf(p.id);
  let done = 0;
  let overdue = 0;
  for (const item of ts) {
    if (item.status === 'done') done += 1;
    if (isOver(item)) overdue += 1;
  }
  const pr = ts.length ? Math.round((done / ts.length) * 100) : 0;
  return `<div class="prow" data-a="go" data-r="project" data-id="${p.id}" data-tab="overview" role="link" tabindex="0" aria-label="${esc(p.name)}">
    ${pIcon(p)}
    <span class="pname trunc">${esc(p.name)}</span>
    <span class="pprog">${progBar(pr, p.status === 'risk' ? 'red' : '')}</span>
    <span class="pct">${pr}%</span>
    <span class="pdone">${done}/${ts.length}</span>
    <span class="pdue">${p.due ? `${ic('calendar', 12)}${fmtDate(p.due)}` : ''}</span>
    <span class="pover" ${overdue ? `data-tip="${esc(t('home.overdueCount', { count: overdue }))}"` : 'aria-hidden="true"'}>${overdue ? `${ic('circle-alert', 12)}${overdue}` : ''}</span>
    <span class="pchev">${ic('chevron-right', 14)}</span>
  </div>`;
}

function greetHeading() {
  const h = new Date().getHours();
  const name = (me()?.name || '').split(' ')[0];
  if (h < 5 || h >= 23) return name ? t('home.lateNight', { name }) : t('home.night');
  let key = 'home.evening';
  if (h < 8) key = 'home.morning';
  else if (h < 11) key = 'home.forenoon';
  else if (h < 13) key = 'home.noon';
  else if (h < 18) key = 'home.afternoon';
  const greet = t(key);
  return name ? t('home.greetHeading', { greet, name }) : greet;
}

export function pageHome() {
  const all = allTasks();
  const open = all.filter(item => item.status !== 'done');
  const activeP = visibleProjects().filter(p => p.status !== 'complete');

  const todayIso = dOff(0);
  const dueByDate = new Map();
  let overdue = 0;
  let dueToday = 0;
  let upcoming = 0;
  let startsToday = 0;
  for (const item of open) {
    if (isOver(item)) overdue += 1;
    if (item.due) {
      dueByDate.set(item.due, (dueByDate.get(item.due) ?? 0) + 1);
      if (item.due === todayIso) dueToday += 1;
      else {
        const n = diffD(parse(item.due), TODAY);
        if (n >= 1 && n <= 7) upcoming += 1;
      }
    }
    if (item.start === todayIso) startsToday += 1;
  }

  const cells = [];
  let totalDue = 0;
  for (let i = 0; i < 7; i++) {
    const date = dOff(i);
    const count = dueByDate.get(date) ?? 0;
    totalDue += count;
    cells.push(dueCell(date, i, count));
  }

  const dateLine = dateFormatter({ weekday: 'long', year: 'numeric', month: 'long', day: 'numeric' }).format(TODAY);

  const stats = [
    { v: open.length, label: t('home.statPending'), f: 'open' },
    { v: overdue, label: t('home.statOverdueShort'), cls: 'red', f: 'overdue' },
    { v: dueToday, label: t('home.statDueToday'), f: 'today' },
    { v: upcoming, label: t('home.statUpcoming'), f: 'week', tip: t('home.upcomingHint') },
    { v: startsToday, label: t('home.statStartsToday'), f: 'start' },
  ];

  return `<div class="page home-cmd">
    <div class="ph home-ph">
      <div>
        <h1>${greetHeading()}</h1>
        <p class="home-greet">${dateLine}</p>
      </div>
    </div>
    <div class="home-stats">
      ${stats
        .map(s => {
          const act = s.f ? `data-a="goTasks" data-f="${s.f}"` : `data-a="go" data-r="${s.r}"`;
          return `<button type="button" class="home-stat link" ${act} aria-label="${esc(s.label)}: ${s.v}" ${s.tip ? `data-tip="${esc(s.tip)}"` : ''}><b class="num ${s.cls || ''}">${s.v}</b><span>${s.label}</span></button>`;
        })
        .join('')}
    </div>
    <section class="home-rhythm" aria-labelledby="h-rhythm">
      <div class="panel-h"><h2 id="h-rhythm">${t('home.dueDistribution')}</h2></div>
      ${totalDue ? `<div class="due-grid">${cells.join('')}</div>` : `<p class="rhythm-empty">${t('home.rhythmEmpty')}</p>`}
    </section>
    <section class="home-progress" aria-labelledby="h-progress">
      <div class="panel-h"><h2 id="h-progress">${t('home.unfinishedProjects')}</h2>
        <div class="acts"><button class="btn btn-sm btn-ghost" data-a="go" data-r="projects">${t('home.allProjects')}${ic('arrow-up-right', 14)}</button></div></div>
      ${activeP.length ? `<div class="home-projects"><div class="prows">${activeP.map(projectRow).join('')}</div></div>` : empty('folder-kanban', t('home.emptyProjects'), t('home.noProjectsText'), '', 'sm')}
    </section>
  </div>`;
}
