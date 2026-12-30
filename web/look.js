// Applies the chosen look before the page is drawn. The choices stay in this browser.
'use strict';
(() => {
  const root = document.documentElement;
  const dark = matchMedia('(prefers-color-scheme: dark)'), more = matchMedia('(prefers-contrast: more)');
  const names = ['text-size', 'look', 'contrast'];
  const get = name => { try { return localStorage.getItem('dunneturnstile.' + name); } catch { return null; } };
  const set = (name, value) => { try { localStorage.setItem('dunneturnstile.' + name, value); } catch { /* private window */ } };
  const chosen = {'text-size': get('text-size') || 'standard', look: get('look') || 'system', contrast: get('contrast') || 'system'};
  const apply = () => {
    root.dataset.theme = chosen.look === 'system' ? (dark.matches ? 'night' : 'day') : chosen.look;
    root.dataset.contrast = chosen.contrast === 'system' ? (more.matches ? 'more' : 'standard') : chosen.contrast;
    root.dataset.textSize = chosen['text-size'];
  };
  dark.addEventListener('change', apply);
  more.addEventListener('change', apply);
  apply();
  addEventListener('DOMContentLoaded', () => { // the menus in the band, on every page
    for (const name of names) {
      const menu = document.getElementById(name);
      menu.value = chosen[name];
      menu.addEventListener('change', () => { chosen[name] = menu.value; set(name, menu.value); apply(); });
    }
  });
})();
