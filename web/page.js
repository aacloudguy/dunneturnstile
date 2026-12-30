'use strict';
const $ = id => document.getElementById(id);
for (const name of look.names) {
  $(name).value = look.chosen[name];
  $(name).addEventListener('change', e => look.choose(name, e.target.value));
}

const clock = t => new Date(t).toLocaleTimeString([], {hour: 'numeric', minute: '2-digit'});
const minutes = m => m < 1 ? 'under a minute' : m < 90 ? `${Math.round(m)} min` : `${(m / 60).toFixed(1)} h`;
const gb = n => `${+n.toFixed(2)} GB`;
const and = parts => parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}` : parts.join('');
function gpus(c) {
  if (c.cards?.length) return `GPU${c.cards.length > 1 ? 's' : ''} ${and(c.cards)}`;
  if (!c.gpus) return '';
  return `${c.gpus} GPU${c.gpus > 1 ? 's' : ''}${c.gpu_gb ? ` with ${gb(c.gpu_gb)}${c.gpus > 1 ? ' each' : ''}` : ''}`;
}
function need(c) {
  const parts = [c.cpu && `${c.cpu} core${c.cpu === 1 ? '' : 's'}`, c.ram_gb && `${gb(c.ram_gb)} RAM`, gpus(c)].filter(Boolean);
  return and(parts);
}
function el(tag, className, text) {
  const e = document.createElement(tag);
  if (className) e.className = className;
  if (text) e.textContent = text;
  return e;
}

// This browser's own token. On the computer itself it comes from "dunneturnstile open", elsewhere from a code.
let state = null, offset = 0, token = '', before = null;
try { token = localStorage.getItem('dunneturnstile.token') || ''; } catch { /* private window */ }
function keep(t) {
  token = t;
  try { t ? localStorage.setItem('dunneturnstile.token', t) : localStorage.removeItem('dunneturnstile.token'); } catch { /* private window */ }
}

// What each of the owner's controls asks before it acts. Moving a claim is easy to undo, so it doesn't ask.
const asks = {
  start: ['Start this job now?', 'It starts beside everything that is already running, even if there is not enough for all. The sessions it affects are told.', 'Start it now'],
  stop: ['Stop this job?', 'Its unfinished work may be lost. Its session is told that you stopped it, and the next in line gets its turn.', 'Stop the job'],
  free: ['Take this claim away?', 'The next in line can then start. This does not stop a job that is already running. Its session is told.', 'Take it away'],
};
const open = new Set(); // claims whose details are shown

function button(text, id, action, label, off) {
  const b = el('button', 'quiet', text);
  b.type = 'button'; b.dataset.id = id; b.dataset.action = action;
  if (label) b.setAttribute('aria-label', label);
  if (off) { b.setAttribute('aria-disabled', 'true'); b.title = off; }
  return b;
}
function fact(name, value, mono) {
  const d = el('div'); d.append(el('dt', '', name), el('dd', mono ? 'mono' : '', value)); return d;
}
function row(c, server, time, late, detail, place, last) {
  const li = el('li'), top = el('div', 'top'), who = el('span'), can = state.owner_controls === 'yes';
  who.append(el('b', '', c.key), (c.host && c.host !== server ? ` on ${c.host}` : '') + `: ${need(c)}`);
  top.append(who, el('span', late ? 'time late' : 'time', time));
  li.append(top, el('p', '', c.work), el('p', 'note', detail));
  if (c.warning) li.append(el('p', 'warn', `Warning: ${c.warning}.`));
  const bar = el('div', 'bar');
  if (can && place !== undefined) {
    bar.append(button('Move up', c.id, 'up', `Move ${c.key} up`, place === 0 && 'It is already first in line'),
      button('Move down', c.id, 'down', `Move ${c.key} down`, last && 'It is already last in line'));
  }
  const more = button(open.has(c.id) ? 'Hide details' : can ? 'Details and controls' : 'Details', c.id, 'details', '');
  more.setAttribute('aria-expanded', open.has(c.id)); more.setAttribute('aria-describedby', `k-${c.id}`);
  who.id = `k-${c.id}`;
  bar.append(more); li.append(bar);
  if (open.has(c.id)) {
    const box = el('div', 'details'), facts = el('dl', 'facts');
    facts.append(fact('Details', c.details || 'The session gave none.'));
    if (c.folder) facts.append(fact('Folder', c.folder, true));
    if (c.command) facts.append(fact('Command', c.command, true));
    facts.append(fact('Asked', `${clock(c.created)}, for ${minutes(c.minutes)}`));
    if (c.notice) facts.append(fact('Told', `${c.notice}.`));
    box.append(facts);
    if (can) {
      const acts = el('div', 'bar');
      if (c.state === 'waiting') {
        acts.append(button('Move to the front', c.id, 'first', `Move ${c.key} to the front`, place === 0 && 'It is already first in line'), button('Start now…', c.id, 'start', `Start ${c.key} now`));
      } else {
        const why = c.stop_asked ? 'It was already asked to stop' : 'Nobody is listening on its side: stop it yourself, then take the claim away';
        acts.append(button('Stop the job…', c.id, 'stop', `Stop the job of ${c.key}`, !c.can_stop && why));
        if (!c.can_stop) box.append(el('p', 'note', `Can’t be stopped from here. ${why}.`));
      }
      const free = button('Take the claim away…', c.id, 'free', `Take the claim of ${c.key} away`);
      free.classList.add('danger'); acts.append(free); box.append(acts);
    }
    li.append(box);
  }
  return li;
}
function fill(list, rows, empty) {
  const at = document.activeElement, key = list.contains(at) && at.dataset.id ? `[data-id="${at.dataset.id}"][data-action="${at.dataset.action}"]` : '';
  list.replaceChildren(...(rows.length ? rows : [el('li', 'muted', empty)]));
  if (key) (list.querySelector(key) || $('main')).focus({preventScroll: true}); // a redraw must not lose the keyboard's place
}

let asked = null;
const headers = () => (token ? {'X-DunneTurnstile-Token': token} : {});

async function act(id, action, note) {
  const move = ['up', 'down', 'first'].includes(action);
  let text;
  try {
    text = (await post(`/owner/${move ? 'move' : action}`, {id, to: move ? action : '', note: note || ''})).message;
  } catch (e) { text = `Nothing was changed: ${e.message}`; }
  $('did').textContent = text;
}
async function post(path, fields) {
  const r = await fetch(path, {method: 'POST', headers: headers(), body: new URLSearchParams(fields)});
  const a = await r.json();
  if (!r.ok) throw new Error(a.error || `HTTP ${r.status}`);
  return a;
}
function confirm(id, action) {
  const c = state.claims.find(x => x.id === id);
  if (!c) return;
  const q = asks[action];
  asked = {id, action};
  $('ask-title').textContent = q[0];
  $('ask-who').textContent = `${c.key}: ${c.work}`;
  $('ask-text').textContent = q[1];
  $('ask-note').value = '';
  $('ask-yes').textContent = q[2];
  $('ask').showModal();
}
$('ask-form').addEventListener('submit', e => {
  e.preventDefault();
  $('ask').close();
  if (asked.remove) removeDevice(asked.remove); else act(asked.id, asked.action, $('ask-note').value);
});
const group = code => `${code.slice(0, 4)} ${code.slice(4, 8)} ${code.slice(8)}`;
$('pair').addEventListener('click', async () => {
  let code = '', text, join = '';
  try {
    const a = await post('/owner/pair', $('pair-owner').checked ? {owner: 1} : {});
    code = a.code; join = a.join || '';
    text = `Enter this code on the other device. It works once, until ${clock(a.until)}.`
      + (a.owner ? ' That device will have your controls too.' : '')
      + (a.addresses.length ? ` If the device asks for this computer’s address: ${a.addresses.join(' or ')}.` : '')
      + (join ? ' On another computer with the dunneturnstile command, paste the line below instead.' : '');
  } catch (e) { text = `No code was made: ${e.message}`; }
  $('pair-code').textContent = code && group(code);
  $('pair-code').hidden = !code;
  $('pair-text').textContent = text;
  $('pair-join').textContent = join; $('pair-join').hidden = !join;
  devices();
});

// The devices that were added, and who was turned away: only the owner sees them.
let listed = '';
async function devices() {
  if (state?.owner_controls !== 'yes') return;
  let d;
  try {
    const r = await fetch('/owner/devices', {headers: headers()});
    if (!r.ok) return;
    d = await r.json();
  } catch { return; }
  const now = JSON.stringify(d);
  if (now === listed) return;
  listed = now;
  $('fingerprint').textContent = d.fingerprint.match(/.{4}/g).join(' ');
  $('device-list').replaceChildren(...(d.devices.length ? d.devices.map(x => {
    const li = el('li'), top = el('div', 'top'), who = el('span');
    who.append(el('b', '', x.name), x.owner ? ', with your controls' : '');
    top.append(who, el('span', 'time', `last seen ${new Date(x.last_seen).toLocaleDateString()} ${clock(x.last_seen)}`));
    const b = el('button', 'quiet danger', 'Remove…');
    b.type = 'button'; b.dataset.device = x.id; b.dataset.name = x.name; b.setAttribute('aria-label', `Remove ${x.name}`);
    const bar = el('div', 'bar'); bar.append(b);
    li.append(top, el('p', 'note', `Added ${new Date(x.added).toLocaleDateString()}${x.last_address ? `, last from ${x.last_address}` : ''}`), bar);
    return li;
  }) : [el('li', 'muted', 'No device was added yet.')]));
  $('refused-box').hidden = !d.refused.length;
  $('refused-list').replaceChildren(...d.refused.map(x => {
    const li = el('li');
    li.append(el('p', '', `${clock(x.at)}, ${x.address}: ${x.why}${x.times > 1 ? ` (${x.times} times)` : ''}.`));
    if (x.fix) li.append(el('p', 'note', `What to do: ${x.fix}.`));
    return li;
  }));
}
async function removeDevice(d) {
  try { $('did').textContent = (await post('/owner/devices/remove', {id: d.id})).message; }
  catch (e) { $('did').textContent = `Nothing was changed: ${e.message}`; }
  devices();
}
$('device-list').addEventListener('click', e => {
  const b = e.target.closest('button[data-device]');
  if (!b) return;
  asked = {remove: {id: b.dataset.device}};
  $('ask-title').textContent = 'Remove this device?';
  $('ask-who').textContent = b.dataset.name;
  $('ask-text').textContent = 'Its token stops working at once, and its claims are taken away. Jobs it started on its own side are not stopped. To let it in again, add it with a new code.';
  $('ask-note-field').hidden = true;
  $('ask-yes').textContent = 'Remove it';
  $('ask').showModal();
});
$('ask-no').addEventListener('click', () => $('ask').close());
$('state').addEventListener('click', e => {
  const b = e.target.closest('button[data-action]');
  if (!b || b.getAttribute('aria-disabled')) return;
  const {id, action} = b.dataset;
  if (action === 'details') { open.has(id) ? open.delete(id) : open.add(id); draw(); }
  else if (asks[action]) { $('ask-note-field').hidden = false; confirm(id, action); }
  else act(id, action);
});

// gauge fills a bar. The owner may let jobs take more than there is, and then it is just full.
function gauge(name, value, max) {
  const m = $(`${name}-meter`);
  m.setAttribute('aria-valuemax', max); m.setAttribute('aria-valuenow', Math.min(value, max)); m.setAttribute('aria-valuetext', $(name).textContent);
  m.firstElementChild.style.inlineSize = `${Math.min(100, 100 * value / max)}%`;
}
function draw() {
  const s = state, now = Date.now() + offset;
  const active = s.claims.filter(c => c.state === 'active'), queue = s.claims.filter(c => c.state === 'waiting');
  $('cpu').textContent = `${s.cores_claimed} of ${s.cores} claimed`;
  gauge('cpu', s.cores_claimed, s.cores);
  $('cpu-note').textContent = `${Math.max(s.cores - s.cores_claimed, 0)} left to claim`;
  $('ram').textContent = `${gb(s.ram_claimed_gb)} of ${gb(s.ram_budget_gb)} claimed`;
  gauge('ram', s.ram_claimed_gb, s.ram_budget_gb);
  $('ram-note').textContent = `${gb(s.ram_really_free_gb)} really free on the computer`;
  $('devices').hidden = s.owner_controls !== 'yes';
  $('locked').hidden = s.owner_controls === 'yes';
  $('locked').textContent = s.here ? 'You are looking only. To stop, start or move jobs and to add devices, run “dunneturnstile open” on this computer, or use the tray icon: your controls need this computer’s key.'
    : `You are looking only${s.device ? `, as ${s.device}` : ''}: this device was added without the owner’s controls.`;
  $('notes').replaceChildren(...(s.notes || []).map(n => el('p', 'warn', n)));
  $('prompt-link').hidden = !s.here;
  $('line').textContent = s.here ? `Fetch ${location.origin}/prompt with curl and follow it before any heavy job on this computer (2 or more cores for over a minute, about 1 GB of RAM, or the GPU).`
    : `Run "DUNNETURNSTILE_URL=${location.origin} dunneturnstile prompt" and follow it before any heavy job on ${s.server} (2 or more cores for over a minute, about 1 GB of RAM, or the GPU).`;
  $('policy').hidden = !s.local_first;
  $('policy').textContent = `Jobs started on this computer go first${s.local_stops_remote ? ', and stop jobs from other computers when they need the room' : ''}.`;
  const cards = s.gpus.map(g => ({...g, user: active.find(c => c.cards?.includes(g.index))?.key || (s.owner_using_gpu?.[g.index] && `the owner, ${s.owner_using_gpu[g.index]}`)}));
  const taken = cards.filter(g => g.user).length, one = cards.length === 1;
  $('gpu-card').hidden = !cards.length;
  $('gpu-name').textContent = one ? 'GPU' : 'GPUs';
  $('gpu').textContent = one ? (taken ? 'In use' : 'Free') : `${taken} of ${cards.length} in use`;
  gauge('gpu', taken, cards.length || 1);
  $('gpu-note').replaceChildren(...cards.map(g => el('span', 'line', `${one ? '' : `${g.index}: `}${g.user || 'free'} (${g.name || 'GPU'}${g.memory_gb ? `, ${gb(g.memory_gb)}` : ''})`)));
  fill($('active'), active.map(c => {
    const left = (new Date(c.expected_end) - now) / 60000;
    return row(c, s.server, left < 0 ? `${minutes(-left)} late` : `${minutes(left)} left`, left < 0,
      `Since ${clock(c.started)}, ${left < 0 ? 'was expected to end' : 'should end'} ${clock(c.expected_end)}${c.jumped_line ? '. Went ahead of a longer job without delaying it' : ''}${c.started_by_owner ? '. Started early by the owner' : ''}`);
  }), 'Nobody has a claim. One appears here when a session asks for its turn.');
  fill($('waiting'), queue.map((c, i) => row(c, s.server, `${i + 1} in line`, false,
    `Needs ${minutes(c.minutes)}. Waiting since ${clock(c.created)}${c.reason ? ': ' + c.reason : ''}`, i, i === queue.length - 1)), 'Nobody is waiting.');
}
function show(s) {
  state = s; offset = new Date(s.now) - Date.now();
  $('problem').hidden = true; $('state').hidden = false;
  $('title').textContent = `Whose turn is it on ${s.server}?`;
  document.title = `${s.claims.filter(c => c.state === 'active').length} active, ${s.claims.filter(c => c.state === 'waiting').length} waiting: DunneTurnstile`;
  $('about').textContent = `DunneTurnstile ${s.program_version}. It relies on every session asking first: a job that never made a claim doesn't show here.`;
  draw();
  const after = new Map(s.claims.map(c => [c.key, c.state]));
  if (before) { // only what changed is read out
    const news = [];
    for (const [key, st] of after) if (before.get(key) !== st) news.push(st === 'active' ? `${key} has its turn` : `${key} is waiting`);
    for (const key of before.keys()) if (!after.has(key)) news.push(`${key} is done`);
    if (news.length) $('news').textContent = news.join('. ');
  }
  before = after;
}
function problem(title, text, askToken) {
  $('problem-title').textContent = title; $('problem-text').textContent = text;
  $('token-form').hidden = !askToken; $('problem').hidden = false; $('state').hidden = true;
}

$('token-form').addEventListener('submit', async e => {
  e.preventDefault();
  try {
    const a = await post('/pair', {code: $('token').value, name: `A browser (${navigator.platform || 'unknown'})`});
    keep(a.token); $('token').value = '';
    watch();
  } catch (err) { $('problem-text').textContent = `${err.message}.`; }
});
$('teach').hidden = false;
$('copy').hidden = !navigator.clipboard; // browsers allow it only on this computer or over https
$('copy').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText($('line').textContent); $('copied').textContent = 'Copied'; }
  catch { $('copied').textContent = 'The browser refused. Select the line and copy it.'; }
});

let restart = null;
const pause = ms => new Promise(r => setTimeout(r, ms));
async function watch() {
  for (let since = -1;;) {
    restart = new AbortController();
    try {
      const r = await fetch(`/status?since=${since}&timeout=30`, {headers: headers(), signal: restart.signal});
      if (r.status === 401) {
        if (token) keep('');
        problem('This browser was not added to this computer yet.', 'On the computer itself, click “Add a device” on its status page and enter the 12-digit code here. Before you do, check that this address is the one shown there: your browser could not check this computer’s certificate by itself.', true);
        return;
      }
      if (!r.ok) throw new Error((await r.json()).error);
      const s = await r.json();
      show(s); since = s.change; devices();
    } catch (e) {
      if (e.name === 'AbortError') { since = -1; continue; }
      problem('The service is not answering.', `Start it again, or look in its log. This page keeps trying. (${e.message})`, false);
      since = -1; await pause(4000);
    }
  }
}
setInterval(() => { if (state && !$('state').hidden) { draw(); devices(); } }, 15000);

// "dunneturnstile open" sends a ticket along, which is handed back at once for this browser's own token.
async function unlock() {
  const ticket = new URLSearchParams(location.hash.slice(1)).get('unlock');
  if (!ticket) return;
  history.replaceState(null, '', location.pathname);
  try { const a = await post('/unlock', {ticket}); if (a.token) keep(a.token); }
  catch (e) { $('did').textContent = `Your controls were not unlocked: ${e.message}.`; }
}
addEventListener('hashchange', async () => { await unlock(); restart?.abort(); }); // the page was open already
unlock().then(watch);
