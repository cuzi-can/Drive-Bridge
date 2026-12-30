'use strict';
// Phones that have not updated their WebView lack these.
if (!Element.prototype.replaceChildren) Element.prototype.replaceChildren = function (...n) { while (this.lastChild) this.lastChild.remove(); this.append(...n); };
{
  const t = document.createElement('div');
  t.style.cssText = 'position:absolute;display:flex;flex-direction:column;row-gap:1px';
  t.append(document.createElement('i'), document.createElement('i'));
  document.body.append(t);
  if (t.scrollHeight !== 1) document.documentElement.className = 'nogap';
  t.remove();
}
const $ = s => document.querySelector(s);
function el(tag, props = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) k in e ? e[k] = v : e.setAttribute(k, v);
  e.append(...kids.filter(k => k != null));
  return e;
}
const ICONS = {
  drive: 'M4 5h16v14H4zM4 14h16M8 17h.01',
  dir: 'M3 6h6l2 2h10v11H3z', image: 'M4 5h16v14H4zM4 16l5-5 4 4 2-2 5 5M15.5 9h.01', video: 'M4 5h16v14H4zM10 9l5 3-5 3z',
  audio: 'M9 18V6l10-2v12M9 18a2.5 2.5 0 1 1-2.5-2.5A2.5 2.5 0 0 1 9 18zM19 16a2.5 2.5 0 1 1-2.5-2.5A2.5 2.5 0 0 1 19 16z', file: 'M6 3h8l4 4v14H6zM14 3v4h4',
};
function icon(k) {
  const NS = 'http://www.w3.org/2000/svg', s = document.createElementNS(NS, 'svg'), p = document.createElementNS(NS, 'path');
  s.setAttribute('viewBox', '0 0 24 24'); s.setAttribute('aria-hidden', 'true'); s.setAttribute('class', k === 'dir' ? 'f' : '');
  for (const [a, v] of Object.entries({ d: ICONS[k], fill: 'none', stroke: 'currentColor', 'stroke-width': '1.7', 'stroke-linejoin': 'round', 'stroke-linecap': 'round' })) p.setAttribute(a, v);
  s.append(p); return s;
}
const TYPES = {
  image: 'jpg jpeg jfif png gif webp bmp avif ico svg heic heif', video: 'mp4 m4v mov webm mkv 3gp ogv avi wmv mpg mpeg ts', audio: 'mp3 m4a aac wav ogg oga opus flac wma',
  pdf: 'pdf', text: 'txt log md csv tsv json xml html htm css js ts ini cfg conf yml yaml srt vtt sh py java c h cpp go rs sql',
};
function kind(name) {
  const x = name.includes('.') ? name.split('.').pop().toLowerCase() : '';
  return Object.keys(TYPES).find(k => TYPES[k].split(' ').includes(x)) || 'file';
}
function size(n) {
  if (n < 1000) return n + ' B';
  let i = -1; do { n /= 1000; i++; } while (n >= 999.5 && i < 4);
  return (n < 10 ? n.toFixed(1) : Math.round(n)) + ' ' + ['kB', 'MB', 'GB', 'TB', 'PB'][i];
}
const when = ms => new Date(ms).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;

async function api(path, body) {
  const r = await fetch('/api/' + path, body === undefined ? {} : { method: 'POST', headers: { 'X-DriveBridge': '1' }, body: JSON.stringify(body) });
  const j = await r.json().catch(() => ({ error: 'DriveBridge is not running.' }));
  if (!r.ok) throw Error(j.error || 'Something went wrong');
  return j;
}
const q = o => new URLSearchParams(o).toString();
const rawURL = (side, path) => '/api/raw?' + q({ side, path });

// ---- dialogs
let dlgDone = null;
function ask({ title, text = '', input, yes = 'OK', no = 'Cancel', danger, code }) {
  const d = $('#dlg'), i = d.querySelector('input'), y = d.querySelector('.yes'), n = d.querySelector('.no');
  if (dlgDone) dlgDone(null);
  d.querySelector('h2').textContent = title;
  d.querySelector('p').textContent = text; d.querySelector('p').className = code ? 'code' : '';
  i.hidden = input === undefined; i.value = input || '';
  y.textContent = yes; y.className = 'yes ' + (danger ? 'danger' : 'main'); y.hidden = !yes;
  n.textContent = no; n.hidden = !no;
  return new Promise(res => {
    const finish = v => { if (dlgDone !== finish) return; dlgDone = null; if (d.open) d.close(); res(v); };
    dlgDone = finish;
    n.onclick = () => finish(null);
    d.querySelector('form').onsubmit = e => { e.preventDefault(); finish(input === undefined ? true : i.value.trim() || null); };
    d.oncancel = e => { e.preventDefault(); finish(null); };
    if (!d.open) d.showModal();
    if (input !== undefined) { i.focus(); const dot = i.value.lastIndexOf('.'); i.setSelectionRange(0, dot > 0 ? dot : i.value.length); }
    else (danger ? n : y).focus();
  });
}
const oops = e => { if (awaydlg.open) awaydlg.close(); return ask({ title: 'That did not work', text: e.message || String(e), no: '' }); };
const act = f => async (...a) => { try { await f(...a); } catch (e) { oops(e); } };

// ---- panes
let state = null, clip = null, cur = 'remote';
const other = s => s === 'local' ? 'remote' : 'local';
const devName = s => s === 'local' ? (state.self.platform === 'android' ? 'This phone' : 'This PC') : state.link ? state.link.name : 'Other device';

const toName = s => devName(s).replace(/^This/, 'this');

class Pane {
  constructor(side) {
    this.side = side; this.path = null; this.data = null; this.sel = new Set(); this.sort = 'name'; this.seq = 0;
    this.title = el('h2');
    this.crumbs = el('nav', { className: 'crumbs', 'aria-label': 'Folder path' });
    this.find = el('input', { type: 'search', placeholder: 'Filter this folder', 'aria-label': 'Filter this folder', oninput: () => this.draw() });
    this.order = el('select', { 'aria-label': 'Sort by', onchange: () => { this.sort = this.order.value; this.draw(); } },
      ...[['name', 'Name'], ['new', 'Newest'], ['big', 'Largest']].map(([value, t]) => el('option', { value }, t)));
    this.mk = el('button', { title: 'New folder', onclick: act(() => this.newFolder()) }, '+ Folder');
    this.tools = el('div', { className: 'tools' }, this.find, this.order, this.mk);
    this.list = el('div', { className: 'list' });
    this.act = el('div', { className: 'act', hidden: true });
    this.root = el('section', { className: 'pane' }, this.title, this.crumbs, this.tools, this.list, this.act);
    this.root.ondragover = e => { if (drag && drag.side !== side && this.data) { e.preventDefault(); this.root.classList.add('drop'); } };
    this.root.ondragleave = e => { if (!this.root.contains(e.relatedTarget)) this.root.classList.remove('drop'); };
    this.root.ondrop = act(async e => { e.preventDefault(); this.root.classList.remove('drop'); const d = drag; drag = null; if (d) await send(d.side, d.paths, side, false); });
    this.more = new IntersectionObserver(es => { if (es.some(e => e.isIntersecting)) this.chunk(); }, { root: this.list, rootMargin: '600px' });
  }
  async go(path, keep) {
    const seq = ++this.seq;
    if (!keep) { this.sel.clear(); this.find.value = ''; this.list.replaceChildren(el('div', { className: 'msg' }, 'Loading…')); }
    try {
      const d = path ? await api('list?' + q({ side: this.side, path })) : await api('roots?' + q({ side: this.side }));
      if (seq !== this.seq) return;
      this.path = path;
      if (path) {
        this.data = d; this.roots = null;
        const have = new Set(d.entries.map(e => e.path));
        for (const p of this.sel) if (!have.has(p)) this.sel.delete(p);
      } else { this.data = null; this.roots = d || []; this.sel.clear(); }
      this.draw(keep);
    } catch (e) {
      if (seq !== this.seq) return;
      if (keep && this.path) return this.go(null);
      this.path = path; this.data = null; this.roots = null; this.draw();
      this.list.replaceChildren(el('div', { className: 'msg' }, e.message), el('div', { className: 'msg' }, el('button', { onclick: () => this.go(null) }, 'Back to drives')));
    }
  }
  refresh() { return this.go(this.path, true); }
  up() {
    if (!this.path) return false;
    const c = this.data ? this.data.crumbs : [];
    this.go(c.length > 1 ? c[c.length - 2].path : null); return true;
  }
  draw(keep) {
    const top = keep ? this.list.scrollTop : 0, shown = keep ? this.shown : 0;
    this.title.textContent = devName(this.side);
    this.crumbs.replaceChildren(el('button', { onclick: () => this.go(null) }, 'Drives'),
      ...(this.data ? this.data.crumbs : []).map(c => el('button', { onclick: () => this.go(c.path) }, c.name)));
    this.crumbs.scrollLeft = 1e6;
    this.tools.hidden = !this.data;
    this.more.disconnect(); this.list.replaceChildren();
    if (this.roots) {
      this.rows = [];
      this.list.append(...this.roots.map(r => {
        const used = r.total ? 100 * (r.total - r.free) / r.total : 0, bar = el('i'); bar.style.width = used + '%';
        return el('div', { className: 'item' }, el('button', { className: 'go', onclick: () => this.go(r.path) }, icon('drive'),
          el('span', { className: 'nm' }, r.name, el('small', {}, r.total ? `${size(r.free)} free of ${size(r.total)}` : r.path), r.total ? el('div', { className: 'bar' }, bar) : null)));
      }));
      if (!this.roots.length) this.list.append(el('div', { className: 'msg' }, 'No storage drives are available on this device.'));
    } else if (this.data) {
      const f = this.find.value.toLowerCase();
      const cmp = { name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }), new: (a, b) => b.mod - a.mod, big: (a, b) => b.size - a.size }[this.sort];
      this.rows = this.data.entries.filter(e => e.name.toLowerCase().includes(f)).sort((a, b) => b.dir - a.dir || cmp(a, b));
      this.shown = 0;
      if (!this.rows.length) this.list.append(el('div', { className: 'msg' }, f ? 'Nothing here matches that filter.' : 'This folder is empty.'));
      do this.chunk(); while (this.shown < Math.min(shown, this.rows.length));
      this.list.scrollTop = top;
    }
    this.drawAct();
  }
  chunk() {
    if (this.tail) { this.more.unobserve(this.tail); this.tail.remove(); this.tail = null; }
    const part = this.rows.slice(this.shown, this.shown + 200);
    this.shown += part.length;
    this.list.append(...part.map(e => this.row(e)));
    if (this.shown < this.rows.length) { this.tail = el('div'); this.tail.style.height = '1px'; this.list.append(this.tail); this.more.observe(this.tail); }
  }
  pic(e) {
    const k = e.dir ? 'dir' : ICONS[kind(e.name)] ? kind(e.name) : 'file';
    if (e.dir || !/\.(jpe?g|jfif|png|gif|webp)$/i.test(e.name)) return el('span', { className: 'pic' }, icon(k));
    const box = el('span', { className: 'pic' }), i = new Image();
    i.loading = 'lazy'; i.alt = ''; i.onerror = () => box.replaceChildren(icon(k));
    i.src = '/api/thumb?' + q({ side: this.side, path: e.path, v: e.mod });
    box.append(i); return box;
  }
  row(e) {
    const box = el('input', { type: 'checkbox', checked: this.sel.has(e.path), 'aria-label': 'Select ' + e.name });
    const row = el('div', { className: 'item' + (box.checked ? ' sel' : ''), draggable: matchMedia('(pointer:fine)').matches }, el('label', {}, box),
      el('button', { className: 'go', title: e.path, onclick: () => e.dir ? this.go(e.path) : view(this, e) }, this.pic(e),
        el('span', { className: 'nm' }, e.name, el('small', {}, when(e.mod))), el('span', { className: 'sz' }, e.dir ? '' : size(e.size))));
    box.onchange = () => { box.checked ? this.sel.add(e.path) : this.sel.delete(e.path); row.classList.toggle('sel', box.checked); this.drawAct(); };
    row.ondragstart = () => { drag = { side: this.side, paths: this.sel.has(e.path) ? [...this.sel] : [e.path] }; };
    row.ondragend = () => { drag = null; };
    return row;
  }
  drawAct() {
    const paths = [...this.sel], n = paths.length, o = other(this.side), kids = [];
    const b = (t, f, cls = '') => el('button', { className: cls, onclick: act(f) }, t);
    if (n) {
      const bytes = this.data.entries.filter(e => this.sel.has(e.path) && !e.dir).reduce((a, e) => a + e.size, 0);
      kids.push(el('span', {}, `${n} selected${bytes ? ', ' + size(bytes) + ' in files' : ''}`),
        b(`Copy to ${toName(o)}`, () => send(this.side, paths, o, false), 'main'), b(`Move to ${toName(o)}`, () => send(this.side, paths, o, true)),
        b('Copy', () => hold(this, paths, false)), b('Cut', () => hold(this, paths, true)));
      if (n === 1) kids.push(b('Rename', () => this.rename(paths[0])));
      kids.push(b('Delete', () => this.del(paths), 'danger'), b('Clear', () => { this.sel.clear(); this.draw(true); }, 'quiet'));
    } else if (clip && this.data) {
      kids.push(el('span', {}, `${plural(clip.paths.length, 'item')} from ${toName(clip.side)} ready to ${clip.move ? 'move' : 'copy'}`),
        b('Paste here', async () => { const c = clip; await api('transfer', { side: c.side, to: this.side, paths: c.paths, dir: this.path, move: c.move }); clip = null; drawActs(); }, 'main'),
        b('Cancel', () => { clip = null; drawActs(); }));
    }
    this.act.replaceChildren(...kids); this.act.hidden = !kids.length;
  }
  async newFolder() {
    const name = await ask({ title: 'New folder', input: '', yes: 'Create' });
    if (name) { await api('op', { side: this.side, op: { op: 'mkdir', path: this.path, name } }); this.refresh(); }
  }
  async rename(p) {
    const e = this.data.entries.find(e => e.path === p), name = await ask({ title: 'Rename', input: e.name, yes: 'Rename' });
    if (name && name !== e.name) { await api('op', { side: this.side, op: { op: 'rename', path: p, name } }); this.sel.clear(); this.refresh(); }
  }
  async del(paths) {
    const pf = this.side === 'local' ? state.self.platform : state.link.platform, dev = toName(this.side);
    const what = paths.length === 1 ? `“${this.data.entries.find(e => e.path === paths[0]).name}”` : plural(paths.length, 'item');
    const ok = await ask({ title: `Delete ${what}?`, danger: true, yes: 'Delete', no: 'Keep',
      text: pf === 'linux' ? `This will be moved to the Trash on ${dev}.` : pf === 'windows' ? `This will be deleted from ${dev} and put in its Recycle Bin. Network and removable drives have no Recycle Bin, so items there are gone for good.` : `This will be permanently deleted from ${dev}. It cannot be undone.` });
    if (ok) { await api('delete', { side: this.side, paths }); this.sel.clear(); this.drawAct(); }
  }
}
let drag = null;
const panes = { local: new Pane('local'), remote: new Pane('remote') };
const drawActs = () => { panes.local.drawAct(); panes.remote.drawAct(); };
$('#panes').append(panes.local.root, panes.remote.root);
function hold(pane, paths, move) { clip = { side: pane.side, paths, move }; pane.sel.clear(); pane.draw(true); drawActs(); }
async function send(side, paths, to, move) {
  const t = panes[to], word = move ? 'Move' : 'Copy';
  if (!t.data) {
    await ask({ title: 'Choose where it should go', text: `Open the destination folder on ${toName(to)} first, then press ${word} again.`, no: '' });
    return show(to);
  }
  const ok = await ask({ title: `${word} ${plural(paths.length, 'item')} to ${toName(to)}?`, yes: word,
    text: `Destination: ${t.path}` + (move ? '\nEach original is deleted after its copy has been checked.' : '') });
  if (ok) { await api('transfer', { side, to, paths, dir: t.path, move }); panes[side].sel.clear(); panes[side].draw(true); }
}
function show(side) {
  cur = side;
  for (const s of ['local', 'remote']) panes[s].root.classList.toggle('cur', s === side);
  $('#tabs').replaceChildren(...['local', 'remote'].map(s => el('button', { className: s === side ? 'cur' : '', 'aria-current': s === side, onclick: () => show(s) }, devName(s))));
}

// ---- viewer
let viewing = null;
function view(pane, e) {
  viewing = { pane, e };
  const box = $('#vbody'), k = kind(e.name), src = rawURL(pane.side, e.path);
  stopMedia();
  $('#viewer').hidden = false; $('#vname').textContent = e.name;
  const fail = t => box.replaceChildren(el('div', { className: 'msg' }, t || 'This format cannot be shown here.', el('br'), el('br'),
    `Press “Open in app” to ${pane.side === 'remote' ? 'fetch a temporary copy and ' : ''}open it with another app on this device.`));
  if (k === 'image') box.replaceChildren(el('img', { alt: e.name, onerror: () => fail(), src }));
  else if (k === 'video' || k === 'audio') {
    const m = el(k, { controls: true, autoplay: true, onerror: () => fail() });
    m.setAttribute('playsinline', ''); m.src = src; box.replaceChildren(m);
    // A video whose picture format is unknown would otherwise play as sound only.
    if (k === 'video') m.onloadedmetadata = () => { if (!m.videoWidth) { m.removeAttribute('src'); m.load(); fail(); } };
  } else if (k === 'pdf' && navigator.pdfViewerEnabled) box.replaceChildren(el('iframe', { src, title: e.name }));
  else if (k === 'text') {
    box.replaceChildren(el('div', { className: 'msg' }, 'Loading…'));
    (e.size ? fetch(src, { headers: { Range: 'bytes=0-499999' } }).then(async r => { if (!r.ok) throw 0; return r.text(); }) : Promise.resolve('')).then(t => {
      if (viewing && viewing.e === e) box.replaceChildren(el('pre', {}, t + (e.size > 500000 ? '\n\n… only the beginning is shown' : '')));
    }).catch(() => fail('This file could not be read.'));
  } else fail('There is no built-in preview for this type of file.');
  const l = pane.rows.filter(x => !x.dir), i = l.findIndex(x => x.path === e.path);
  $('#vprev').disabled = i <= 0; $('#vnext').disabled = i < 0 || i >= l.length - 1;
  $('#vprev').onclick = () => view(pane, l[i - 1]); $('#vnext').onclick = () => view(pane, l[i + 1]);
}
function stopMedia() { const m = $('#vbody video,#vbody audio'); if (m) { m.onerror = null; m.pause(); m.removeAttribute('src'); m.load(); } $('#vbody').replaceChildren(); }
function closeView() { stopMedia(); viewing = null; $('#viewer').hidden = true; }
$('#vclose').onclick = closeView;
const opening = new Set();
$('#vopen').onclick = act(async () => { const { pane, e } = viewing; const id = await api('open', { side: pane.side, path: e.path }); opening.add(id); closeView(); jobsChanged(); });
addEventListener('keydown', e => {
  if (!viewing || $('#dlg').open) return;
  if (e.key === 'Escape') closeView();
  else if (e.key === 'ArrowLeft' && !$('#vbody video,#vbody audio') && !$('#vprev').disabled) $('#vprev').click();
  else if (e.key === 'ArrowRight' && !$('#vbody video,#vbody audio') && !$('#vnext').disabled) $('#vnext').click();
});

// ---- activity
const seenDone = new Set(), rate = new Map();
function jobsChanged() {
  if (!state) return;
  let reload = false;
  for (const j of state.jobs) {
    if (j.state === 'running') { const r = rate.get(j.id) || { t: Date.now(), d: j.done, v: 0 }; const dt = Date.now() - r.t; if (dt > 900) { r.v = (j.done - r.d) / dt * 1000; r.t = Date.now(); r.d = j.done; } rate.set(j.id, r); continue; }
    if (opening.has(j.id)) {
      opening.delete(j.id);
      if (j.state === 'done' && window.Android) { const err = Android.open(j.result); if (err) oops(Error(err)); }
    }
    if (!seenDone.has(j.id)) { seenDone.add(j.id); if (j.kind !== 'open') reload = true; }
  }
  if (reload && state.link) { panes.local.refresh(); panes.remote.refresh(); }
  const words = { copy: ['Copying', 'Copied'], move: ['Moving', 'Moved'], delete: ['Deleting', 'Deleted'], open: ['Fetching', 'Opened'] };
  const all = state.jobs.filter(j => j.kind !== 'open' || j.state !== 'done').reverse(), keep = innerWidth > 760 ? 3 : 1;
  const jobs = all.filter(j => j.state === 'running').concat(all.filter(j => j.state !== 'running').slice(0, keep));
  $('#jobs').hidden = !jobs.length;
  $('#jobs').replaceChildren(...jobs.map((j, i) => {
    const run = j.state === 'running', pct = j.total ? 100 * j.done / j.total : 0, bar = el('i'); bar.style.width = Math.min(100, pct) + '%';
    const v = (rate.get(j.id) || {}).v;
    const info = run ? [j.total ? `${size(j.done)} of ${size(j.total)}` : '', j.files > 1 ? `${j.filesDone} of ${j.files} ${j.kind === 'delete' ? 'items' : 'files'}` : '', v > 0 ? size(v) + '/s' : ''].filter(Boolean).join(', ') : '';
    return el('div', { className: 'job' }, el('div', {}, `${words[j.kind][run || j.state !== 'done' ? 0 : 1]} ${j.label}${j.state === 'canceled' ? ' was stopped' : j.state === 'failed' ? ' had a problem' : ''} `,
      el('small', { className: j.err ? 'err' : '' }, j.err || info), run && j.total ? el('div', { className: 'bar' }, bar) : null),
    run ? el('button', { onclick: act(() => api('cancel', { job: j.id })) }, 'Stop') : i === 0 || jobs.slice(0, i).every(x => x.state === 'running') ? el('button', { className: 'quiet', onclick: act(() => api('clear', {})) }, 'Clear') : null);
  }));
}

// ---- PC screen on the phone
const ctl = { on: false, run: 0, m: 0, mons: 1, seq: 0, w: 0, h: 0, z: 1, x: 0, y: 0, q: [], busy: false, mods: new Set() };
const cview = $('#cview'), cscreen = $('#cscreen'), ctext = $('#ctext'), cdraw = cscreen.getContext('2d');
const pause = ms => new Promise(r => setTimeout(r, ms));
const cmsg = t => { if ($('#cmsg').textContent !== t) $('#cmsg').textContent = t; };

function renderControl(s) {
  const l = s.link, name = l ? l.name : '';
  $('#ctlopen').hidden = !(l && s.self.platform === 'android' && l.platform !== 'android' && !l.away);
  const a = $('#ctlallow');
  a.hidden = !(l && s.self.screen && l.platform === 'android');
  a.textContent = l && l.control ? 'Phone control: on' : 'Phone control: off';
  a.setAttribute('aria-pressed', !!(l && l.control));
  $('#viewed').hidden = !(l && l.viewing);
  $('#viewed span').textContent = name + ' is viewing and controlling this PC.';
  if (!l && ctl.on) closeControl();
}
$('#ctlallow').onclick = act(async () => {
  const l = state.link;
  if (l.control) return api('control', { id: l.id, ok: false });
  if (await ask({ title: `Let ${l.name} control this PC?`, yes: 'Allow', no: 'Not now',
    text: `${l.name} will be able to see everything on this screen and use the mouse and keyboard, whenever it is connected.\n\nA label stays on screen while it does. You can switch this off at any time.` })) await api('control', { id: l.id, ok: true });
});
$('#viewed button').onclick = act(() => api('control', { id: state.link.id, ok: false }));

$('#ctlopen').onclick = act(async () => {
  const i = await api('screen');
  if (!i.supported) throw Error('This PC’s desktop does not support being controlled. On Linux it works with Hyprland, Sway and similar desktops.');
  if (!i.allowed) return void await ask({ title: 'Allow this on the PC first', no: '',
    text: `On ${state.link.name}, press “Phone control: off” at the top of the DriveBridge window and choose Allow. Then press Control PC here again.` });
  Object.assign(ctl, { on: true, seq: 0, m: 0, mons: (i.monitors || []).length, w: 0, h: 0, z: 1, q: [], g: null });
  ctl.mods.clear();
  $('#control').hidden = false;
  drawBar();
  if (window.Android && Android.control) Android.control(true);
  let seen = window.Android && Android.helpSeen && Android.helpSeen();
  if (!seen) await ask({ title: 'How to control the PC', no: '', text: 'Tap to click, twice to double-click.\nHold to right-click.\nDrag to move things or select.\nTwo fingers up or down to scroll.\nPinch to zoom, three fingers to move the zoomed view.' });
  ctl.video = !!i.video && typeof VideoDecoder === 'function';
  if (ctl.on) stream();
});
function closeControl() {
  if (!ctl.on) return;
  letGo(); showKeys(false);
  ctl.on = false; ctl.run++; clearTimeout(ctl.hold);
  if (ctl.abort) ctl.abort.abort();
  $('#control').hidden = true; ctext.blur(); cmsg('');
  if (window.Android && Android.control) Android.control(false);
  api('screenstop', {}).catch(() => { });
}

// Shows the screen as video, or as separate pictures where that is not possible.
async function stream() {
  const run = ++ctl.run, live = () => ctl.on && ctl.run === run;
  if (ctl.abort) ctl.abort.abort();
  ctl.seq = 0;
  cmsg('Connecting to the screen…');
  let fails = 0;
  while (live() && ctl.video) {
    if (document.hidden) { await pause(300); continue; }
    try { await watch(live, () => { fails = 0; }); } catch (e) {
      if (!live()) return;
      if (document.hidden) continue;
      cmsg(e.message.replace(/^./, c => c.toUpperCase()) + '.');
      // Decoding that keeps failing means this phone cannot do it.
      if (e.decoder && ++fails > 2) ctl.video = false;
      await pause(e.decoder ? 100 : 1000);
    }
  }
  if (live()) frames(live);
}
async function watch(live, good) {
  const abort = ctl.abort = new AbortController();
  const hide = () => { if (document.hidden) abort.abort(); };
  document.addEventListener('visibilitychange', hide);
  let dec = null, failed = null, seen = 0, telling = false, ready = false;
  const tell = async n => {
    seen = Math.max(seen, n);
    if (telling) return;
    telling = true;
    try { for (let done = 0; done < seen && live();) { done = seen; await fetch('/api/seen?n=' + done); } } catch (e) { }
    telling = false;
  };
  const show = f => {
    if (live()) {
      const w = f.displayWidth, h = f.displayHeight;
      if (w !== ctl.w || h !== ctl.h) { cscreen.width = ctl.w = w; cscreen.height = ctl.h = h; ctl.z = 1; place(); }
      cdraw.drawImage(f, 0, 0);
      if (!ready) { ready = true; good(); }
      cmsg('');
      ctl.shown = (ctl.shown || 0) + 1;
    }
    const n = f.timestamp / 1000;
    f.close();
    tell(n);
  };
  try {
    const r = await fetch('/api/video?m=' + ctl.m, { signal: abort.signal });
    if (!r.ok) throw Error((await r.json()).error);
    const rd = r.body.getReader();
    let buf = new Uint8Array(1 << 20), have = 0;
    for (;;) {
      const { value, done } = await rd.read();
      if (failed) throw failed;
      if (done) throw Error(live() ? 'the PC stopped sending its screen' : '');
      if (have + value.length > buf.length) { const b = new Uint8Array((have + value.length) * 2); b.set(buf.subarray(0, have)); buf = b; }
      buf.set(value, have); have += value.length;
      let at = 0;
      while (have - at >= 4) {
        const v = new DataView(buf.buffer, at), len = v.getUint32(0);
        if (have - at < 4 + len) break;
        const n = v.getUint32(4), kind = v.getUint8(8), data = buf.slice(at + 13, at + 4 + len);
        if (kind === 3) tell(n);
        else if (kind === 2) { const t = new TextDecoder().decode(data); cmsg(t.replace(/^./, c => c.toUpperCase()) + '.'); tell(n); } else {
          if (kind === 1) {
            if (dec) dec.close();
            dec = new VideoDecoder({ output: show, error: () => { failed = Object.assign(Error('the video was interrupted'), { decoder: true }); abort.abort(); } });
            const hex = i => data[i].toString(16).padStart(2, '0');
            let s = 0; while (s < 200 && !(data[s] === 0 && data[s + 1] === 0 && data[s + 2] === 1 && (data[s + 3] & 31) === 7)) s++;
            dec.configure({ codec: 'avc1.' + hex(s + 4) + hex(s + 5) + hex(s + 6), codedWidth: v.getUint16(9), codedHeight: v.getUint16(11), optimizeForLatency: true, hardwareAcceleration: ctl.accel || 'no-preference',
              colorSpace: { primaries: 'bt709', transfer: 'bt709', matrix: 'bt709', fullRange: false } });
          }
          if (dec) dec.decode(new EncodedVideoChunk({ type: kind === 1 ? 'key' : 'delta', timestamp: n * 1000, data }));
        }
        at += 4 + len;
      }
      if (at) { buf.copyWithin(0, at, have); have -= at; }
    }
  } catch (e) { throw failed || e; } finally {
    abort.abort();
    document.removeEventListener('visibilitychange', hide);
    if (dec && dec.state !== 'closed') dec.close();
  }
}


async function frames(live) {
  let drawing = Promise.resolve();
  cmsg('Connecting to the screen…');
  while (live()) {
    if (document.hidden) { await pause(300); continue; }
    try {
      const r = await fetch('/api/frame?' + q({ m: ctl.m, seq: ctl.seq }));
      if (!r.ok) throw Error((await r.json()).error);
      const b = await r.arrayBuffer();
      await drawing;
      if (!live()) return;
      ctl.seq = new DataView(b).getUint32(0);
      drawing = drawFrame(b, live).then(() => { if (live()) cmsg(''); }, () => { ctl.seq = 0; });
    } catch (e) {
      if (!live()) return;
      cmsg(e.message.replace(/^./, c => c.toUpperCase()) + '.'); ctl.seq = 0;
      await pause(1000);
    }
  }
}
async function drawFrame(b, live) {
  const d = new DataView(b), w = d.getUint16(4), h = d.getUint16(6), parts = [];
  for (let n = d.getUint16(8), p = 10; n > 0; n--) {
    const len = d.getUint32(p + 8);
    parts.push([d.getUint16(p), d.getUint16(p + 2), createImageBitmap(new Blob([new Uint8Array(b, p + 12, len)], { type: 'image/jpeg' }))]);
    p += 12 + len;
  }
  const pics = await Promise.all(parts.map(x => x[2]));
  if (!live()) return;
  if (w !== ctl.w || h !== ctl.h) { cscreen.width = ctl.w = w; cscreen.height = ctl.h = h; ctl.z = 1; place(); }
  pics.forEach((p, i) => { cdraw.drawImage(p, parts[i][0], parts[i][1]); p.close(); });
}

const scale = () => ctl.w ? Math.min(cview.clientWidth / ctl.w, cview.clientHeight / ctl.h) * ctl.z : 1;
function place() {
  const s = scale(), fit = (at, size, room) => size <= room ? (room - size) / 2 : Math.min(0, Math.max(room - size, at));
  ctl.x = fit(ctl.x, ctl.w * s, cview.clientWidth); ctl.y = fit(ctl.y, ctl.h * s, cview.clientHeight);
  cscreen.style.transform = `translate(${ctl.x}px,${ctl.y}px) scale(${s})`;
}
addEventListener('resize', () => { if (ctl.on) place(); });

// Events go out one batch at a time, so they always arrive in order.
function put(e) {
  const last = ctl.q[ctl.q.length - 1];
  if (last && last.t === 'move' && e.t === 'move') ctl.q.pop();
  if (last && last.t === 'wheel' && e.t === 'wheel') { last.dx += e.dx; last.dy += e.dy; } else ctl.q.push(e);
  flush();
}
async function flush() {
  if (ctl.busy) return;
  ctl.busy = true;
  while (ctl.on && ctl.q.length) {
    try { await api('input', { m: ctl.m, ev: ctl.q.splice(0) }); } catch (e) { ctl.q = []; }
  }
  ctl.busy = false;
}
const useMods = () => { const m = [...ctl.mods]; if (m.length) { ctl.mods.clear(); drawBar(); } return m; };

// ---- touch
const box = () => cview.getBoundingClientRect();
const spot = (x, y) => { const s = scale(); return { x: Math.min(1, Math.max(0, (x - ctl.x) / (ctl.w * s))), y: Math.min(1, Math.max(0, (y - ctl.y) / (ctl.h * s))) }; };
function fingers(e) {
  const b = box(), t = [...e.targetTouches].map(f => [f.clientX - b.left, f.clientY - b.top]);
  const x = t.reduce((a, f) => a + f[0], 0) / t.length, y = t.reduce((a, f) => a + f[1], 0) / t.length;
  return { n: t.length, x, y, d: t.length > 1 ? Math.hypot(t[0][0] - t[1][0], t[0][1] - t[1][1]) : 0 };
}
cview.addEventListener('touchstart', e => {
  e.preventDefault();
  if (!ctl.w) return;
  const f = fingers(e), old = ctl.g;
  clearTimeout(ctl.hold);
  if (f.n === 1) {
    const g = ctl.g = { k: 'tap', x: f.x, y: f.y };
    ctl.hold = setTimeout(() => {
      if (ctl.g !== g || g.k !== 'tap') return;
      g.k = 'done'; put({ t: 'click', b: 1, ...spot(g.x, g.y), m: useMods() });
      if (window.Android && Android.bump) Android.bump();
    }, 550);
    return;
  }
  if (old && old.k === 'drag') put({ t: 'up' });
  if (old && old.k === 'done') return;
  ctl.g = { k: f.n > 2 ? 'pan' : 'two', x: f.x, y: f.y, lx: f.x, ly: f.y, d: f.d, z: ctl.z, cx: (f.x - ctl.x) / scale(), cy: (f.y - ctl.y) / scale(), ax: 0, ay: 0 };
}, { passive: false });
cview.addEventListener('touchmove', e => {
  e.preventDefault();
  const g = ctl.g;
  if (!g || !e.targetTouches.length) return;
  const f = fingers(e);
  if (g.k === 'tap' && Math.hypot(f.x - g.x, f.y - g.y) > 10) { clearTimeout(ctl.hold); g.k = 'drag'; put({ t: 'down', ...spot(g.x, g.y) }); }
  if (g.k === 'drag') return put({ t: 'move', ...spot(f.x, f.y) });
  if (f.n < 2) return;
  if (g.k === 'two') {
    if (Math.abs(f.d - g.d) > 24) g.k = 'pinch';
    else if (Math.hypot(f.x - g.x, f.y - g.y) > 12) { g.k = 'scroll'; put({ t: 'move', ...spot(g.x, g.y) }); }
  }
  if (g.k === 'pinch' || g.k === 'pan') {
    if (g.k === 'pinch') ctl.z = Math.min(8, Math.max(1, g.z * f.d / g.d));
    ctl.x = f.x - g.cx * scale(); ctl.y = f.y - g.cy * scale(); place();
  } else if (g.k === 'scroll') {
    g.ax += (g.lx - f.x) * 2; g.ay += (f.y - g.ly) * 2;
    const dx = Math.trunc(g.ax / 40) * 40, dy = Math.trunc(g.ay / 40) * 40;
    g.ax -= dx; g.ay -= dy;
    if (dx || dy) put({ t: 'wheel', dx, dy });
  }
  g.lx = f.x; g.ly = f.y;
}, { passive: false });
function lift(e) {
  e.preventDefault();
  const g = ctl.g;
  clearTimeout(ctl.hold);
  if (!g) return;
  if (g.k === 'drag') put({ t: 'up' });
  if (g.k === 'tap' && e.type === 'touchend') {
    // The second tap of a pair lands where the first did, or Windows would see two single clicks.
    const p = ctl.tap, now = Date.now(), at = p && now - p.t < 450 && Math.hypot(p.x - g.x, p.y - g.y) < 32 ? p : g;
    ctl.tap = { x: at.x, y: at.y, t: now };
    put({ t: 'click', ...spot(at.x, at.y), m: useMods() });
  }
  if (e.targetTouches.length) g.k = 'done'; else ctl.g = null;
}
cview.addEventListener('touchend', lift, { passive: false });
cview.addEventListener('touchcancel', lift, { passive: false });

// ---- keyboard. Android keyboards change text instead of sending keys, so what
// is typed into a hidden box is compared with what was there before. The empty
// lines at its start give Backspace something to remove.
const PAD = '\n'.repeat(30);
let typed = PAD;
function resetText() { ctext.value = typed = PAD; ctext.setSelectionRange(PAD.length, PAD.length); }
ctext.addEventListener('input', e => {
  const now = ctext.value;
  let i = 0;
  while (i < now.length && i < typed.length && now[i] === typed[i]) i++;
  if (i && /[\ud800-\udbff]/.test(now[i - 1] || '')) i--;
  const gone = [...typed.slice(Math.max(i, PAD.length))].length + (i < PAD.length ? 1 : 0);
  const added = now.slice(i);
  const padHit = i < PAD.length;
  typed = now;
  for (let n = 0; n < gone; n++) put({ t: 'key', s: 'Backspace' });
  if (added && !(padHit && !added.trim())) put({ t: 'text', s: added, m: useMods() });
  if (padHit || now.length > 2000 && !e.isComposing) resetText();
});
function drawBar() {
  const b = (label, f, name, pressed) => {
    const x = el('button', { onclick: f, 'aria-label': name || label }, label);
    if (pressed !== undefined) x.setAttribute('aria-pressed', pressed);
    x.onpointerdown = e => { if (document.activeElement === ctext) e.preventDefault(); }; // keep the keyboard open
    x.onmousedown = e => e.preventDefault();
    return x;
  };
  const k = (label, s, name) => b(label, () => put({ t: 'key', s, m: useMods() }), name || s);
  const mod = m => b(m, () => { ctl.mods.has(m) ? ctl.mods.delete(m) : ctl.mods.add(m); drawBar(); }, m, ctl.mods.has(m));
  const bar = $('#cbar'), at = bar.scrollLeft;
  bar.replaceChildren(...[b('✕', closeControl, 'Stop controlling'),
    b('⌨', () => { showKeys(false); ctext.blur(); resetText(); ctext.focus(); }, 'Keyboard'),
    b('PC keys', () => showKeys($('#ckeys').hidden), 'PC keys that can be held down', !$('#ckeys').hidden),
    ctl.mons > 1 ? b(`Screen ${ctl.m + 1}`, () => { letGo(); ctl.m = (ctl.m + 1) % ctl.mons; ctl.q = []; drawBar(); stream(); }, 'Next screen') : null,
    ...($('#ckeys').hidden ? [mod('Ctrl'), mod('Alt')] : []), k('Win', 'Win', 'Windows key'), ...($('#ckeys').hidden ? [k('Tab', 'Tab'), k('Esc', 'Esc'),
      k('←', 'Left'), k('↑', 'Up'), k('↓', 'Down'), k('→', 'Right')] : [])].filter(Boolean));
  bar.scrollLeft = at;
}


// ---- PC keys. Phone keyboards only say what was typed, never that a key is
// still held, so this one is drawn here: a key is down on the PC for exactly as
// long as a finger is on it.
const F = (s, label, w) => ({ s, label: label || s, w: w || 10 }), T = c => F(c);
const letters = r => [...r].map(c => F(c.toUpperCase(), c));
const PAGES = [[
  [F('Esc', 'Esc', 12), ...letters('1234567890')],
  [F('Tab', 'Tab', 12), ...letters('qwertyuiop')],
  [{ gap: 1, w: 5 }, ...letters('asdfghjkl'), F('Enter', '↵', 16)],
  [F('Shift', '⇧', 15), ...letters('zxcvbnm'), F('Up', '↑'), F('Backspace', '⌫', 14)],
  [F('Ctrl', 'Ctrl', 13), F('Alt', 'Alt', 11), { page: 1, label: '!#1', w: 12 }, F('Space', ' ', 40), F(','), F('.'), F('Left', '←'), F('Down', '↓'), F('Right', '→')],
], [
  [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12].map(i => F('F' + i)),
  [...'!@#$%^&*()'].map(T),
  [...'-_=+[]{}\\|'].map(T),
  [F('Shift', '⇧', 15), ...[...';:\'"/?~`'].map(T), F('Backspace', '⌫', 14)],
  [F('Ctrl', 'Ctrl', 13), F('Alt', 'Alt', 11), { page: 0, label: 'abc', w: 12 }, F('Space', ' ', 34), T('<'), T('>'), F('Del', 'Del', 12), F('Enter', '↵', 14)],
]];
const ckeys = $('#ckeys'), fingersOn = new Map(), keyInfo = new WeakMap();
let shiftOnce = false, shiftAt = 0, beat = 0;
function drawKeys(page) {
  ckeys.replaceChildren(...PAGES[page].map(row => el('div', { className: 'krow' }, ...row.map(k => {
    const fn = k.gap ? ' gap' : k.label.length === 1 && k.s !== 'Shift' && k.s !== 'Enter' && k.s !== 'Backspace' || k.s === 'Space' ? '' : ' fn';
    const e = el('div', { className: 'key' + fn }, k.label || '');
    e.style.flexGrow = k.w; if (!k.gap) keyInfo.set(e, k);
    return e;
  }))));
}
function showKeys(on) {
  if (on === !ckeys.hidden) return;
  letGo();
  if (on) { ctext.blur(); ctl.mods.clear(); drawKeys(0); }
  ckeys.hidden = !on; $('#control').classList.toggle('keys', on);
  if (ctl.on) { drawBar(); place(); }
}
function letGo() {
  for (const [id, h] of fingersOn) { fingersOn.delete(id); liftKey(h); }
  if (shiftOnce) markShift(false);
}
function markShift(on) {
  shiftOnce = on;
  for (const e of ckeys.querySelectorAll('.key')) if ((keyInfo.get(e) || {}).s === 'Shift') e.classList.toggle('on', on);
}
function liftKey(h) { h.e.classList.remove('on'); put({ t: 'lift', s: h.k.s }); if (h.shift) put({ t: 'lift', s: 'Shift' }); }
ckeys.addEventListener('touchstart', e => {
  e.preventDefault();
  for (const f of e.changedTouches) {
    const t = f.target.closest('.key'), k = t && keyInfo.get(t);
    if (!k) continue;
    if (k.page !== undefined) { letGo(); drawKeys(k.page); return; }
    t.classList.add('on');
    const h = { e: t, k };
    if (k.s === 'Shift') shiftAt = Date.now(); else shiftAt = 0;
    // Shift tapped by itself applies to the next key, as on the phone's keyboard.
    if (shiftOnce && k.s !== 'Shift') { markShift(false); h.shift = true; put({ t: 'press', s: 'Shift' }); }
    put({ t: 'press', s: k.s });
    fingersOn.set(f.identifier, h);
  }
  if (!beat) beat = setInterval(() => { if (fingersOn.size) put({ t: 'hold' }); else { clearInterval(beat); beat = 0; } }, 400);
}, { passive: false });
function keysUp(e) {
  e.preventDefault();
  for (const f of e.changedTouches) {
    const h = fingersOn.get(f.identifier);
    if (!h) continue;
    fingersOn.delete(f.identifier); liftKey(h);
    if (h.k.s === 'Shift') markShift(!shiftOnce && shiftAt > 0 && Date.now() - shiftAt < 300 && e.type === 'touchend');
  }
}
ckeys.addEventListener('touchend', keysUp, { passive: false });
ckeys.addEventListener('touchcancel', keysUp, { passive: false });
ckeys.addEventListener('touchmove', e => e.preventDefault(), { passive: false });
document.addEventListener('visibilitychange', () => { if (document.hidden && ctl.on) letGo(); });

// ---- away from home
const awaydlg = $('#awaydlg');
function renderAway(s) {
  const a = s.away, go = $('#awaygo');
  $('#awaybtn').setAttribute('aria-pressed', a.on && a.status === 'on');
  const known = s.peers.filter(p => p.paired), yes = known.filter(p => p.away).map(p => p.name), no = known.filter(p => !p.away).map(p => p.name);
  const text = {
    '': 'Share files with your paired device from anywhere, not only on the same network. Your files stay encrypted between the two devices. Controlling the PC still needs the same network.\n\nThis uses a free Tailscale account to connect them. Turn it on and sign in on both devices, with the same account.',
    starting: 'Starting…', 'sign-in': a.url ? 'Sign in to Tailscale to finish. Use the same account on both devices.' : 'Getting the sign-in page…',
    approval: 'This device is waiting to be approved in your Tailscale account.', error: 'This could not be started: ' + a.err,
    on: 'This is on. Switch it on for your other device too, then connect the two once on the same network.',
  }[a.status];
  $('#awaytext').textContent = a.status === 'on' && yes.length ? 'This is on. The devices find each other by themselves while DriveBridge is open on both.' : text;
  $('#awaylist').textContent = a.status === 'on' ? [yes.length ? 'Can be reached from anywhere: ' + yes.join(', ') : '', no.length ? 'Not set up yet: ' + no.join(', ') : ''].filter(Boolean).join('\n') : '';
  const sign = a.status === 'sign-in' && a.url;
  go.textContent = !a.on ? 'Turn on' : sign ? 'Sign in' : 'Turn off';
  go.className = !a.on || sign ? 'main' : 'danger';
  go.onclick = act(async () => {
    if (!sign) return api('away', { ok: !a.on });
    if (window.Android && Android.signIn) Android.signIn(a.url); else await api('awaysignin', {});
  });
}
$('#awaybtn').onclick = () => { if (!awaydlg.open) awaydlg.showModal(); };
$('#awayclose').onclick = () => awaydlg.close();

// ---- connection
let linkId = null, pairCode = null;
function render(s) {
  state = s;
  const on = !!s.link, id = on ? s.link.id : null;
  $('#status').textContent = on ? (s.link.away ? 'Away, connected to ' : 'Connected to ') + s.link.name : s.dialing ? 'Connecting…' : 'Not connected';
  $('#status').className = on ? 'on' : '';
  $('#disconnect').hidden = !on;
  document.body.classList.toggle('linked', on);
  renderControl(s);
  renderAway(s);
  $('#notice').hidden = !s.notice; $('#notice').textContent = s.notice;
  $('#connect').hidden = on; $('#files').hidden = !on;
  if (id !== linkId) {
    linkId = id; clip = null;
    if (viewing && viewing.pane.side === 'remote') closeView();
    if (on) { show(cur); panes.remote.go(null); panes.local.go(panes.local.path); }
  }
  if (!on) {
    const near = s.peers.filter(p => p.addr).length;
    $('#hint').textContent = near ? 'Choose the device you want to share files with.' : 'Open DriveBridge on your other device, on the same Wi-Fi. It will appear here.';
    $('#addrs').textContent = s.self.addrs.length ? s.self.addrs.map(a => s.self.port === 47810 ? a : a + ':' + s.self.port).join(' or ') : 'not on a network';
    $('#peers').replaceChildren(...s.peers.sort((a, b) => a.name.localeCompare(b.name)).map(p => el('li', {},
      el('div', {}, p.name, el('small', {}, [p.platform === 'android' ? 'Android' : p.platform === 'linux' ? 'Linux PC' : 'PC', p.paired ? 'paired' : 'new', p.addr ? '' : 'not visible right now'].filter(Boolean).join(', '))),
      p.paired ? el('button', { className: 'quiet', onclick: act(async () => { if (await ask({ title: `Forget ${p.name}?`, text: 'It will have to be paired again before it can see your files.', yes: 'Forget' })) await api('forget', { id: p.id }); }) }, 'Forget') : null,
      el('button', { className: 'main', disabled: s.dialing, onclick: act(() => api('connect', { id: p.id })) }, p.paired ? 'Connect' : 'Pair'))));
  }
  const code = s.pairing ? s.pairing.code : null;
  if (code !== pairCode) {
    const was = pairCode; pairCode = code;
    if (code) ask({ title: `Same code on ${s.pairing.name}?`, text: code, code: true, yes: 'Yes, they match', no: 'No' }).then(ok => {
      if (pairCode !== code) return;
      api('decide', { ok: !!ok }).catch(oops);
      if (ok) ask({ title: 'Almost done', text: `Now press “Yes, they match” on ${s.pairing.name}.`, yes: '', no: 'Hide' });
    });
    else if (was && dlgDone) dlgDone(null);
  }
  jobsChanged();
}
$('#disconnect').onclick = act(() => api('disconnect', {}));
$('#byaddr').onsubmit = act(async e => { e.preventDefault(); const a = $('#addr').value.trim(); if (a) await api('connect', { addr: a }); });
const es = new EventSource('/api/events');
es.onmessage = e => render(JSON.parse(e.data));
es.onerror = () => { $('#status').className = ''; $('#status').textContent = 'DriveBridge has stopped. Close this window and open it again.'; };

// The Android back button; returns true if there was something to go back from.
window.goBack = () => {
  if (awaydlg.open) { awaydlg.close(); return true; }
  if ($('#dlg').open) { if (dlgDone) dlgDone(null); return true; }
  if (ctl.on) { closeControl(); return true; }
  if (viewing) { closeView(); return true; }
  return !!(state && state.link && panes[cur].up());
};
