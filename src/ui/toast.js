/* ---------- toasts ---------- */
import { $, decodeEntities } from '../core/utils.js';
import { ic } from '../core/icons.js';
import { t } from '../i18n/index.js';

export function toast(msg, opt = {}) {
  const host = $('#toasts');
  if (!host) return;
  const el = document.createElement('div');
  el.className = 'toast';
  el.setAttribute('role', 'status');
  const iconName = { err: 'circle-alert', info: 'info' }[opt.kind] ?? 'circle-check';
  let iconTone = 'ok';
  if (opt.kind === 'err') iconTone = 'bad';
  else if (opt.kind === 'info') iconTone = '';
  const icon = ic(iconName, 15, iconTone);
  el.innerHTML = `${icon}<span class="grow"></span>${opt.action ? '<button class="ta"></button>' : ''}<button class="ibtn ibtn-xs" aria-label="${t('common.dismiss')}" style="color:inherit;opacity:.6">${ic('x', 13)}</button>`;
  el.querySelector('.grow').textContent = decodeEntities(msg);
  if (opt.action) el.querySelector('.ta').textContent = decodeEntities(opt.action);
  const kill = () => {
    el.classList.add('out');
    setTimeout(() => el.remove(), 160);
  };
  if (opt.action)
    el.querySelector('.ta').onclick = () => {
      opt.onAction?.();
      kill();
    };
  el.querySelector('.ibtn').onclick = kill;
  host.appendChild(el);
  setTimeout(kill, opt.ms ?? 4200);
}
