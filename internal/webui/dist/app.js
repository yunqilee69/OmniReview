/* OmniReview 面板 —— 无构建链的原生实现。
   三个一级页面：项目 / 日志 / 配置。后端 API 是稳定契约，
   将来换 React 只需替换这个目录。 */

const $ = (sel, root = document) => root.querySelector(sel);
const app = $('#app');

/* ==================== 基础设施 ==================== */

function token() { return localStorage.getItem('omnireview_token') || ''; }

async function api(path, opts = {}) {
  const headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
  if (token()) headers.Authorization = 'Bearer ' + token();
  const res = await fetch('/api' + path, { ...opts, headers });
  const text = await res.text();
  let body = null;
  try { body = text ? JSON.parse(text) : null; } catch { body = { error: text }; }
  if (!res.ok) throw new Error((body && body.error) || ('HTTP ' + res.status));
  return body;
}

function toast(msg, isErr = false) {
  const el = $('#toast');
  el.textContent = msg;
  el.className = 'toast' + (isErr ? ' err' : '');
  el.hidden = false;
  clearTimeout(toast._t);
  toast._t = setTimeout(() => { el.hidden = true; }, 4200);
}

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function fmtTime(s) {
  if (!s) return '—';
  const d = new Date(s);
  if (isNaN(d)) return s;
  return d.toLocaleString('zh-CN', { hour12: false,
    month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

function fmtAgo(s) {
  if (!s) return '—';
  const sec = (Date.now() - new Date(s).getTime()) / 1000;
  if (sec < 0) return '刚刚';
  if (sec < 60) return Math.floor(sec) + ' 秒前';
  if (sec < 3600) return Math.floor(sec / 60) + ' 分钟前';
  if (sec < 86400) return Math.floor(sec / 3600) + ' 小时前';
  return Math.floor(sec / 86400) + ' 天前';
}

function fmtDur(ms) {
  if (!ms) return '—';
  const s = ms / 1000;
  if (s < 60) return s.toFixed(1) + 's';
  return Math.floor(s / 60) + 'm' + Math.round(s % 60) + 's';
}

const STATUS_TEXT = { queued: '排队中', running: '执行中', completed: '已完成', failed: '失败', canceled: '已中断' };
function statusBadge(s) { return `<span class="badge ${esc(s)}">${STATUS_TEXT[s] || esc(s)}</span>`; }
function sevBadge(s) { return `<span class="badge ${esc(s)}">${esc(s)}</span>`; }

// 把本地日期（YYYY-MM-DD）转成与后端一致的 UTC 边界。
// 注意必须带小数秒：库里存的是 RFC3339Nano（2026-12-12T13:13:30.530215Z），
// 而 "2026-12-12T00:00:00Z" 的 'Z' 在字典序上大于 '.'，同一天的记录会被错误排除。
function dayStart(v) { if (!v) return ''; const [y, m, d] = v.split('-').map(Number);
  return new Date(y, m - 1, d, 0, 0, 0, 0).toISOString(); }
function dayEnd(v) { if (!v) return ''; const [y, m, d] = v.split('-').map(Number);
  return new Date(y, m - 1, d, 23, 59, 59, 999).toISOString(); }

/* ==================== 路由 ==================== */

let timers = [];
function every(ms, fn) { const t = setInterval(fn, ms); timers.push(t); return t; }
function clearTimers() { timers.forEach(clearInterval); timers = []; }

const routes = [
  [/^#\/projects$/, viewProjects],
  [/^#\/projects\/([^/]+)$/, viewProjectDetail],
  [/^#\/logs$/, viewLogs],
  [/^#\/config$/, viewConfig],
  [/^#\/tasks\/([^/]+)$/, viewTaskDetail],
];

async function route() {
  clearTimers();
  const hash = location.hash || '#/projects';
  // 任务详情是从「项目」或「日志」点进来的，没有独立一级入口；
  // 统一高亮到「日志」，避免顶栏出现"没有任何选中"的状态。
  const activeNav = hash.startsWith('#/tasks') ? 'logs' : hash.replace(/^#\//, '').split('/')[0];
  $('#nav').querySelectorAll('a').forEach(a => {
    a.classList.toggle('active', a.dataset.nav === activeNav);
  });
  for (const [re, view] of routes) {
    const m = hash.match(re);
    if (m) {
      try { await view(m[1]); } catch (e) {
        app.innerHTML = `<div class="warn">加载失败：${esc(e.message)}</div>`;
      }
      return;
    }
  }
  location.hash = '#/projects';
}

/* ==================== 一、项目列表 ==================== */

async function viewProjects() {
  const [projects, llm] = await Promise.all([api('/projects'), api('/llm-profiles')]);

  // 每个项目带上最近一条任务，卡片上直接显示「最近怎样了」
  const enriched = await Promise.all(projects.map(async p => {
    try {
      const r = await api(`/tasks?project_id=${encodeURIComponent(p.id)}&limit=1`);
      return { ...p, last: r.items[0] || null };
    } catch { return { ...p, last: null }; }
  }));

  app.innerHTML = `
    <div class="page-head">
      <h2>项目</h2>
      <span class="muted" style="font-size:13px">${projects.length} 个</span>
      <div class="spacer"></div>
      <button class="primary" id="btnNewProject">+ 新增项目</button>
    </div>
    <div class="cards">
      ${enriched.map(p => `
        <div class="pcard" data-open="${esc(p.id)}">
          <div class="top">
            <div style="min-width:0;flex:1">
              <div class="name">${esc(p.name)}</div>
              <div class="repo" title="${esc(p.repo_url)}">${esc(p.repo_full_name || p.repo_url)}</div>
            </div>
            <div class="kebab">
              <button class="ghost sm" data-edit="${esc(p.id)}" title="编辑">编辑</button>
              <button class="ghost sm danger" data-del="${esc(p.id)}" title="删除">删</button>
            </div>
          </div>
          <div class="foot">
            ${p.enabled ? '' : '<span class="badge off">已停用</span>'}
            ${p.last
              ? `${statusBadge(p.last.status)}
                 <span class="sep">·</span>
                 <span>${p.last.comments_count || 0} 条发现</span>
                 <span class="sep">·</span>
                 <span title="${esc(fmtTime(p.last.created_at))}">${esc(fmtAgo(p.last.created_at))}</span>`
              : '<span>还没有审查记录</span>'}
            <span class="sep">·</span>
            <span>${esc(llmName(llm, p.llm_profile_id))}</span>
          </div>
        </div>`).join('')}
      <div class="pcard newcard" id="btnNewProject2">
        <span class="plus">+</span><span>新增项目</span>
      </div>
    </div>`;

  const openNew = () => projectForm(null, llm, () => route());
  $('#btnNewProject').onclick = openNew;
  $('#btnNewProject2').onclick = openNew;

  app.querySelectorAll('[data-open]').forEach(el => {
    el.onclick = (ev) => {
      if (ev.target.closest('button')) return;   // 别让「编辑/删」跳页
      location.hash = '#/projects/' + el.dataset.open;
    };
  });
  app.querySelectorAll('[data-edit]').forEach(b => {
    b.onclick = () => projectForm(projects.find(x => x.id === b.dataset.edit), llm, () => route());
  });
  app.querySelectorAll('[data-del]').forEach(b => {
    b.onclick = async () => {
      const p = projects.find(x => x.id === b.dataset.del);
      if (!confirm(`删除项目「${p.name}」？\n\n它的审查历史会一并删除，不可恢复。`)) return;
      try { await api('/projects/' + encodeURIComponent(p.id), { method: 'DELETE' });
        toast('已删除'); route(); }
      catch (e) { toast(e.message, true); }
    };
  });
}

function llmName(llm, id) {
  const p = llm.find(x => x.id === id);
  return p ? p.name : '未配置模型';
}

/* ==================== 二、项目详情 ==================== */

async function viewProjectDetail(id) {
  const proj = await api('/projects/' + encodeURIComponent(id));
  const [llm, running, history] = await Promise.all([
    api('/llm-profiles'),
    api(`/tasks?project_id=${encodeURIComponent(id)}&status=queued,running&limit=20`),
    api(`/tasks?project_id=${encodeURIComponent(id)}&limit=20`),
  ]);

  app.innerHTML = `
    <div class="page-head">
      <a href="#/projects" class="breadcrumb">← 项目</a>
      <h2>${esc(proj.name)}</h2>
      ${proj.enabled ? '' : '<span class="badge off">已停用</span>'}
      <div class="spacer"></div>
      <button id="btnEdit">编辑项目</button>
    </div>

    <div class="card">
      <div style="display:flex;gap:26px;flex-wrap:wrap;font-size:12.5px" class="muted">
        <div>仓库：<span class="mono" style="color:var(--fg)">${esc(proj.repo_full_name || proj.repo_url)}</span></div>
        <div>默认分支：<span class="mono" style="color:var(--fg)">${esc(proj.default_branch)}</span></div>
        <div>模型：<span style="color:var(--fg)">${esc(llmName(llm, proj.llm_profile_id))}</span></div>
        <div>门禁：<span style="color:var(--fg)">评论 ≥${esc(proj.report_severity)} · 通知 ≥${esc(proj.notify_severity)}</span></div>
        <div>effort：<span style="color:var(--fg)">${esc(proj.effort)}</span> · 并发 <span style="color:var(--fg)">${proj.concurrency}</span></div>
        <div>项目规则：${proj.rules_json
          ? `<span style="color:var(--ok)">${(JSON.parse(proj.rules_json).rules || []).length} 条（面板配置）</span>`
          : '<span>沿用仓库 .opencodereview/rule.json</span>'}</div>
      </div>
    </div>

    <h3>发起审查</h3>
    <div class="card">
      <div class="segmented" id="modeSeg">
        <button data-mode="branch" class="on">按分支</button>
        <button data-mode="mr">按 MR</button>
      </div>
      <div id="modeBody" style="margin-top:6px"></div>

      <label>本次审查的补充信息 <span class="muted">（可选，会作为审查依据传给模型）</span></label>
      <textarea id="bg" placeholder="例如：这次改动是把租户字典和平台字典合并展示，重点看覆盖逻辑与多租户隔离；i18n 必须走词条。"></textarea>
      <div class="hint">比让模型自己从 diff 猜「这次改动想干什么」准得多，尤其适合有规范约束的仓库。</div>

      <div class="row-actions">
        <button class="primary" id="btnRun">开始审查</button>
        <span class="hint" id="runHint" style="margin:0"></span>
      </div>
    </div>

    <h3>正在审查 <span class="muted" id="runningCount" style="font-weight:400"></span></h3>
    <div id="runningBox"></div>

    <h3>最近审查</h3>
    <div id="historyBox"></div>
  `;

  $('#btnEdit').onclick = () => projectForm(proj, llm, () => route());

  renderRunning(running.items);
  renderHistory(history.items);

  // 正在审查的区域每 5 秒刷新一次：这两类任务状态变化快
  every(5000, async () => {
    if (!location.hash.startsWith('#/projects/' + id)) return;
    try {
      const r = await api(`/tasks?project_id=${encodeURIComponent(id)}&status=queued,running&limit=20`);
      renderRunning(r.items);
    } catch { /* 忽略瞬时错误 */ }
  });

  /* ---- 发起区：分支 / MR 两种形态 ---- */
  let mode = 'branch';
  let branchData = null;

  const seg = $('#modeSeg');
  seg.onclick = (ev) => {
    const b = ev.target.closest('button'); if (!b) return;
    seg.querySelectorAll('button').forEach(x => x.classList.toggle('on', x === b));
    mode = b.dataset.mode;
    renderModeBody();
  };

  async function renderModeBody() {
    const box = $('#modeBody');
    if (mode === 'branch') {
      box.innerHTML = `<div class="hint">正在读取分支……</div>`;
      try {
        branchData = await api(`/projects/${encodeURIComponent(id)}/branches`);
      } catch (e) {
        box.innerHTML = `<div class="warn" style="margin-top:10px">读取分支失败：${esc(e.message)}</div>
          <div class="hint">仍可用 MR 方式发起，或检查仓库地址 / 访问令牌。</div>`;
        return;
      }
      const opts = (sel) => branchData.branches
        .map(b => `<option ${b === sel ? 'selected' : ''}>${esc(b)}</option>`).join('');
      box.innerHTML = `
        <div class="grid2">
          <div><label>基线分支（对比起点）</label>
            <select id="baseRef">${opts(branchData.default)}</select></div>
          <div><label>目标分支（要审的内容）</label>
            <select id="headRef">${opts(branchData.default)}</select></div>
        </div>
        <div class="hint">范围会算成 merge-base(基线, 目标)..目标，所以基线分支上的无关提交不会混进来。</div>`;
    } else {
      box.innerHTML = `<div class="hint">正在读取 MR……</div>`;
      let pulls = [], note = '';
      try {
        const r = await api(`/projects/${encodeURIComponent(id)}/pulls`);
        pulls = r.pulls || []; note = r.note || '';
      } catch (e) { note = e.message; }
      box.innerHTML = `
        ${note ? `<div class="info" style="margin-top:10px">${esc(note)}</div>` : ''}
        ${pulls.length ? `
          <label>选择 MR</label>
          <select id="mrSel">
            <option value="">— 手动填写 MR 号 —</option>
            ${pulls.map(p => `<option value="${p.number}">#${p.number} ${esc(p.title)}
              (${esc(p.head_ref)} → ${esc(p.base_ref)})${p.draft ? ' [草稿]' : ''}</option>`).join('')}
          </select>` : ''}
        <label>MR 号</label>
        <input id="mrNum" type="number" min="1" placeholder="例如 42">
        <div class="hint">会向 GitHub 取这次 MR 的 base/head 提交，再按 PR 语义审查。</div>`;
      const sel = $('#mrSel');
      if (sel) sel.onchange = () => { if (sel.value) $('#mrNum').value = sel.value; };
    }
  }
  await renderModeBody();

  /* ---- 提交 ---- */
  $('#btnRun').onclick = async () => {
    const bg = $('#bg').value.trim();
    const body = { project_id: id, background: bg };
    try {
      if (mode === 'branch') {
        const b = $('#baseRef').value, h = $('#headRef').value;
        if (b === h) { toast('基线分支和目标分支不能相同——那样不会有任何差异可以审', true); return; }
        Object.assign(body, { kind: 'code_review', ref: h, base_ref: b });
      } else {
        const n = Number($('#mrNum').value);
        if (!n) { toast('请填写或选择 MR 号', true); return; }
        Object.assign(body, { kind: 'pr_review', pr_number: n });
      }
      const btn = $('#btnRun'); btn.disabled = true; btn.textContent = '提交中…';
      const r = await api('/tasks', { method: 'POST', body: JSON.stringify(body) });
      toast(r.created === false ? '该提交已审过，复用已有任务' : '已创建审查任务');
      location.hash = '#/tasks/' + r.task.id;
    } catch (e) {
      toast(e.message, true);
      const btn = $('#btnRun'); btn.disabled = false; btn.textContent = '开始审查';
    }
  };
}

function renderRunning(items) {
  const box = $('#runningBox'); const cnt = $('#runningCount');
  if (!box) return;
  cnt.textContent = items.length ? `（${items.length}）` : '';
  if (!items.length) {
    box.innerHTML = `<div class="card empty">当前没有正在跑的审查</div>`;
    return;
  }
  box.innerHTML = `
    <div class="tablecard"><table>
      <thead><tr><th>任务</th><th>范围</th><th>状态</th><th>开始</th><th></th></tr></thead>
      <tbody>${items.map(t => `
        <tr class="clickable" data-task="${esc(t.id)}">
          <td class="mono">${esc(t.id)}</td>
          <td class="muted" style="font-size:12.5px">${rangeText(t)}</td>
          <td>${statusBadge(t.status)}</td>
          <td class="muted">${esc(fmtAgo(t.started_at || t.created_at))}</td>
          <td style="text-align:right">
            <button class="sm danger" data-cancel="${esc(t.id)}">中断</button>
          </td>
        </tr>`).join('')}</tbody>
    </table></div>`;
  box.querySelectorAll('[data-task]').forEach(tr => {
    tr.onclick = (ev) => {
      if (ev.target.closest('button')) return;
      location.hash = '#/tasks/' + tr.dataset.task;
    };
  });
  box.querySelectorAll('[data-cancel]').forEach(b => {
    b.onclick = async () => {
      if (!confirm('中断这个任务？已得结果会保留，之后可以续跑。')) return;
      try { await api(`/tasks/${encodeURIComponent(b.dataset.cancel)}/cancel`, { method: 'POST' });
        toast('已置中断标记，worker 将在数秒内终止子进程'); } catch (e) { toast(e.message, true); }
    };
  });
}

function rangeText(t) {
  if (t.pr_number) return `MR #${t.pr_number}`;
  if (t.head_ref && t.base_ref) return `${esc(t.base_ref)} → ${esc(t.head_ref)}`;
  if (t.head_sha) return `提交 ${esc(t.head_sha.slice(0, 8))}`;
  return '工作区';
}

function renderHistory(items) {
  const box = $('#historyBox');
  if (!items.length) { box.innerHTML = `<div class="card empty">还没有审查记录</div>`; return; }
  box.innerHTML = `
    <div class="tablecard"><table>
      <thead><tr><th>任务</th><th>范围</th><th>状态</th><th class="num">发现</th>
        <th class="num">tokens</th><th>创建</th></tr></thead>
      <tbody>${items.map(t => `
        <tr class="clickable" data-task="${esc(t.id)}">
          <td class="mono">${esc(t.id)}</td>
          <td class="muted" style="font-size:12.5px">${rangeText(t)}</td>
          <td>${statusBadge(t.status)}</td>
          <td class="num">${t.comments_count || 0}</td>
          <td class="num">${t.total_tokens || 0}</td>
          <td class="muted" title="${esc(fmtTime(t.created_at))}">${esc(fmtAgo(t.created_at))}</td>
        </tr>`).join('')}</tbody>
    </table></div>`;
  box.querySelectorAll('[data-task]').forEach(tr => {
    tr.onclick = () => { location.hash = '#/tasks/' + tr.dataset.task; };
  });
}

/* ==================== 三、日志 ==================== */

const logFilter = { project_id: '', status: '', kind: '', from: '', to: '', offset: 0 };
const LOG_PAGE = 50;

async function viewLogs() {
  const projects = await api('/projects');
  const q = new URLSearchParams({ limit: String(LOG_PAGE), offset: String(logFilter.offset) });
  if (logFilter.project_id) q.set('project_id', logFilter.project_id);
  if (logFilter.status) q.set('status', logFilter.status);
  if (logFilter.kind) q.set('kind', logFilter.kind);
  if (logFilter.from) q.set('since', dayStart(logFilter.from));
  if (logFilter.to) q.set('until', dayEnd(logFilter.to));
  const { items, total } = await api('/tasks?' + q.toString());

  const popts = ['<option value="">全部项目</option>'].concat(
    projects.map(p => `<option value="${esc(p.id)}" ${logFilter.project_id === p.id ? 'selected' : ''}>${esc(p.name)}</option>`)
  ).join('');
  const sopts = ['<option value="">全部状态</option>'].concat(
    Object.entries(STATUS_TEXT).map(([v, t]) =>
      `<option value="${v}" ${logFilter.status === v ? 'selected' : ''}>${t}</option>`)
  ).join('');
  const kopts = ['<option value="">全部类型</option>',
    `<option value="pr_review" ${logFilter.kind === 'pr_review' ? 'selected' : ''}>MR 审查</option>`,
    `<option value="code_review" ${logFilter.kind === 'code_review' ? 'selected' : ''}>分支 / 提交审查</option>`
  ].join('');

  app.innerHTML = `
    <div class="page-head"><h2>日志</h2>
      <span class="muted" style="font-size:13px">共 ${total} 条</span></div>

    <div class="filters">
      <div class="f w190"><label>项目</label><select id="fProject">${popts}</select></div>
      <div class="f w130"><label>状态</label><select id="fStatus">${sopts}</select></div>
      <div class="f w160"><label>类型</label><select id="fKind">${kopts}</select></div>
      <div class="f w160"><label>开始日期</label><input id="fFrom" type="date" value="${esc(logFilter.from)}"></div>
      <div class="f w160"><label>结束日期</label><input id="fTo" type="date" value="${esc(logFilter.to)}"></div>
      <div class="f"><label>&nbsp;</label>
        <div style="display:flex;gap:8px">
          <button class="primary" id="fApply">查询</button>
          <button class="ghost" id="fReset">重置</button>
        </div>
      </div>
    </div>

    ${items.length === 0 ? `<div class="card empty">没有匹配的记录</div>` : `
    <div class="tablecard"><table>
      <thead><tr>
        <th>任务</th><th>项目</th><th>类型</th><th>范围</th><th>状态</th>
        <th class="num">发现</th><th class="num">tokens</th><th>耗时</th><th>创建</th>
      </tr></thead>
      <tbody>${items.map(t => `
        <tr class="clickable" data-task="${esc(t.id)}">
          <td class="mono">${esc(t.id)}</td>
          <td>${esc(projName(projects, t.project_id))}</td>
          <td class="muted" style="font-size:12.5px">${t.kind === 'pr_review' ? 'MR' : '分支/提交'}</td>
          <td class="muted" style="font-size:12.5px">${rangeText(t)}</td>
          <td>${statusBadge(t.status)}</td>
          <td class="num">${t.comments_count || 0}</td>
          <td class="num">${t.total_tokens || 0}</td>
          <td class="num">${fmtDur(t.elapsed_ms)}</td>
          <td class="muted" title="${esc(fmtTime(t.created_at))}">${esc(fmtAgo(t.created_at))}</td>
        </tr>`).join('')}</tbody>
    </table></div>

    <div class="row-actions">
      <button id="prevPage" ${logFilter.offset === 0 ? 'disabled' : ''}>← 上一页</button>
      <button id="nextPage" ${logFilter.offset + LOG_PAGE >= total ? 'disabled' : ''}>下一页 →</button>
      <span class="hint" style="margin:0">第 ${Math.floor(logFilter.offset / LOG_PAGE) + 1} 页</span>
    </div>`}`;

  const apply = () => {
    logFilter.project_id = $('#fProject').value;
    logFilter.status = $('#fStatus').value;
    logFilter.kind = $('#fKind').value;
    logFilter.from = $('#fFrom').value;
    logFilter.to = $('#fTo').value;
    logFilter.offset = 0;
    route();
  };
  $('#fApply').onclick = apply;
  $('#fReset').onclick = () => {
    Object.assign(logFilter, { project_id: '', status: '', kind: '', from: '', to: '', offset: 0 });
    route();
  };
  ['#fProject', '#fStatus', '#fKind', '#fFrom', '#fTo'].forEach(s => {
    const el = $(s); if (el) el.onchange = apply;
  });
  const prev = $('#prevPage'), next = $('#nextPage');
  if (prev) prev.onclick = () => { logFilter.offset = Math.max(0, logFilter.offset - LOG_PAGE); route(); };
  if (next) next.onclick = () => { logFilter.offset += LOG_PAGE; route(); };
  app.querySelectorAll('[data-task]').forEach(tr => {
    tr.onclick = () => { location.hash = '#/tasks/' + tr.dataset.task; };
  });
}

function projName(projects, id) {
  const p = projects.find(x => x.id === id);
  return p ? p.name : id;
}

/* ==================== 四、配置 ==================== */

async function viewConfig() {
  const [llm, settings, projects] = await Promise.all([
    api('/llm-profiles'), api('/settings'), api('/projects'),
  ]);

  app.innerHTML = `
    <div class="page-head"><h2>配置</h2></div>

    <h3>模型</h3>
    <div class="card">
      <div class="hint" style="margin-top:0;margin-bottom:12px">
        OpenCodeReview 通过 <code>OCR_LLM_URL</code> / <code>OCR_LLM_TOKEN</code> /
        <code>OCR_LLM_MODEL</code> 三个环境变量取用模型，每次调用独立注入，
        所以不同项目可以用不同模型而不串味。
      </div>
      ${llm.length === 0 ? '<div class="empty">还没有配置模型</div>' : `
      <table>
        <thead><tr><th>名称</th><th>端点</th><th>模型</th><th>协议</th><th>令牌</th><th></th></tr></thead>
        <tbody>${llm.map(x => `
          <tr>
            <td>${esc(x.name)}</td>
            <td class="mono">${esc(x.base_url)}</td>
            <td class="mono">${esc(x.model)}</td>
            <td>${esc(x.protocol)}</td>
            <td>${x.has_token ? '<span class="badge completed">已配置</span>' : '<span class="badge off">未配置</span>'}</td>
            <td style="text-align:right"><button class="sm ghost" data-llm="${esc(x.id)}">编辑</button></td>
          </tr>`).join('')}</tbody>
      </table>`}
      <div class="row-actions"><button class="primary" id="btnNewLLM">+ 新增模型</button></div>
    </div>

    <h3>Webhook</h3>
    <div class="card">
      <label>入站地址（填到仓库的 Webhook 里）</label>
      <div style="display:flex;gap:8px">
        <input id="whUrl" readonly value="${esc(settings.webhook_url)}" class="mono">
        <button id="btnCopy">复制</button>
      </div>
      <div class="hint">
        Content type 选 <code>application/json</code>，事件只勾 <code>Pull requests</code>。
        本服务只处理 opened / synchronize / reopened，其它事件一律 200 丢弃（GitHub 会对非 2xx 反复重投）。
      </div>

      <label>验签密钥（Secret）</label>
      <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
        <input id="whSecret" placeholder="${settings.webhook_secret_set
          ? '已配置：' + esc(settings.webhook_secret_hint) + '（留空不修改）'
          : '未配置——此时任何请求都会被接受，仅适合本机调试'}">
        <button id="btnGen">生成随机密钥</button>
        ${settings.webhook_secret_set ? '<button class="danger" id="btnClearSecret">清除</button>' : ''}
      </div>
      <div class="hint">填了密钥后，入站请求必须带正确的 <code>X-Hub-Signature-256</code>。密钥存在数据库里，可随时轮换。</div>

      <label>公开访问地址</label>
      <input id="whPublic" value="${esc(settings.public_base_url)}" placeholder="http://10.0.0.1:7788">
      <div class="hint">用于拼上面的 Webhook 地址，以及通知里的任务链接。</div>

      <label>GitHub API 基址</label>
      <input id="whApi" value="${esc(settings.github_api_base)}" placeholder="https://api.github.com">
      <div class="hint">GitHub Enterprise 填 <code>https://ghe.内网/api/v3</code>。</div>

      <div class="row-actions"><button class="primary" id="btnSaveWh">保存</button></div>
    </div>

    <h3>新建项目时的默认值</h3>
    <div class="card">
      <div class="grid3">
        <div><label>Effort</label><select id="defEffort">
          ${['', 'low', 'medium', 'high'].map(v => `<option value="${v}" ${(settings.default_effort || '') === v ? 'selected' : ''}>${v || '（默认 medium）'}</option>`).join('')}
        </select></div>
        <div><label>并发子任务</label><input id="defConc" value="${esc(settings.default_concurrency || '')}" placeholder="2"></div>
        <div><label>超时（分钟）</label><input id="defTimeout" value="${esc(settings.default_timeout_min || '')}" placeholder="15"></div>
      </div>
      <div class="hint">并发建议 2 —— ocr 默认 8 个子任务 × 每个 20 万 token 会直接打爆 provider 限流。</div>
      <div class="row-actions"><button class="primary" id="btnSaveDef">保存</button></div>
    </div>

    <h3>访问令牌</h3>
    <div class="card">
      <div class="hint" style="margin-top:0">
        服务端设置了 <code>OMNIREVIEW_ADMIN_TOKEN</code> 时，面板与 API 都需要令牌。
        令牌只存在浏览器本地，不上传服务端。
      </div>
      <div style="display:flex;gap:8px">
        <input id="tk" type="password" placeholder="${token() ? '已设置（留空则清除）' : '未设置'}">
        <button id="btnTk">保存</button>
      </div>
      <div class="hint">已登记项目 ${projects.length} 个。</div>
    </div>
  `;

  $('#btnNewLLM').onclick = () => llmForm(null, () => route());
  app.querySelectorAll('[data-llm]').forEach(b => {
    b.onclick = () => llmForm(llm.find(x => x.id === b.dataset.llm), () => route());
  });

  $('#btnCopy').onclick = async () => {
    try { await navigator.clipboard.writeText(settings.webhook_url); toast('已复制'); }
    catch { $('#whUrl').select(); toast('已选中，请手动复制'); }
  };
  $('#btnGen').onclick = () => {
    const a = new Uint8Array(24); crypto.getRandomValues(a);
    $('#whSecret').value = Array.from(a).map(b => b.toString(16).padStart(2, '0')).join('');
    toast('已生成，记得点保存');
  };
  const clearBtn = $('#btnClearSecret');
  if (clearBtn) clearBtn.onclick = async () => {
    if (!confirm('清除验签密钥？之后任何请求都会被接受。')) return;
    try { await api('/settings', { method: 'POST', body: JSON.stringify({ clear_webhook_secret: true }) });
      toast('已清除'); route(); } catch (e) { toast(e.message, true); }
  };
  $('#btnSaveWh').onclick = async () => {
    const body = {
      public_base_url: $('#whPublic').value.trim(),
      github_api_base: $('#whApi').value.trim(),
    };
    const sv = $('#whSecret').value.trim();
    if (sv) body.webhook_secret = sv;
    try { await api('/settings', { method: 'POST', body: JSON.stringify(body) });
      toast('已保存'); route(); } catch (e) { toast(e.message, true); }
  };
  $('#btnSaveDef').onclick = async () => {
    try {
      await api('/settings', { method: 'POST', body: JSON.stringify({
        default_effort: $('#defEffort').value,
        default_concurrency: $('#defConc').value.trim(),
        default_timeout_min: $('#defTimeout').value.trim(),
      })});
      toast('已保存'); route();
    } catch (e) { toast(e.message, true); }
  };
  $('#btnTk').onclick = () => {
    const v = $('#tk').value.trim();
    if (v) localStorage.setItem('omnireview_token', v);
    else localStorage.removeItem('omnireview_token');
    toast(v ? '已保存令牌' : '已清除令牌');
    route();
  };
}

/* ==================== 五、任务详情 ==================== */

async function viewTaskDetail(id) {
  const data = await api('/tasks/' + encodeURIComponent(id) + '/result');
  const t = data.task;
  const ocr = data.ocr || {};
  const cov = data.coverage;
  const findings = data.findings || [];
  const counts = { critical: 0, high: 0, medium: 0, low: 0 };
  findings.forEach(f => { counts[f.severity] = (counts[f.severity] || 0) + 1; });
  const actionable = counts.critical + counts.high;

  const canCancel = t.status === 'queued' || t.status === 'running';
  const canResume = (t.status === 'canceled' || t.status === 'failed') && t.session_id;

  app.innerHTML = `
    <div class="page-head">
      <a href="#/logs" class="breadcrumb">← 日志</a>
      <h2 class="mono" style="font-size:15px">${esc(t.id)}</h2>
      ${statusBadge(t.status)}
      <div class="spacer"></div>
      <button class="danger" id="btnCancel" ${canCancel ? '' : 'disabled'}>中断</button>
      <button id="btnResume" ${canResume ? '' : 'disabled'}
        title="${canResume ? '用已有 session 续跑，不重复消耗已完成的文件' : '没有可续跑的 session'}">续跑</button>
      <button id="btnRedis" ${['completed', 'failed'].includes(t.status) ? '' : 'disabled'}>重发通知</button>
      <button class="ghost" id="btnRaw">原始 JSON</button>
    </div>

    ${data.incomplete_files > 0 ? `<div class="warn">
      ⚠️ 覆盖不完整：${data.incomplete_files} 个文件没审完。下面的结论不代表全量代码。
    </div>` : ''}

    <div class="stat-row">
      <div class="stat"><div class="k">需处理 (critical/high)</div>
        <div class="v" style="color:var(--critical)">${actionable}</div></div>
      <div class="stat"><div class="k">全部发现</div><div class="v">${findings.length}</div></div>
      <div class="stat"><div class="k">文件已审</div><div class="v">${t.files_reviewed || 0}</div></div>
      <div class="stat"><div class="k">tokens</div><div class="v">${t.total_tokens || 0}</div></div>
      <div class="stat"><div class="k">耗时</div><div class="v">${fmtDur(t.elapsed_ms)}</div></div>
    </div>

    <div class="card">
      <table>
        <tr><th style="width:140px">类型</th>
          <td>${t.kind === 'pr_review' ? 'MR 审查' : '分支 / 提交审查'} · 触发 ${esc(t.trigger)}</td></tr>
        ${t.pr_number ? `<tr><th>MR</th><td>#${t.pr_number} ${esc(t.title || '')}</td></tr>` : ''}
        ${t.head_sha ? `<tr><th>范围</th>
          <td class="mono">${esc((t.merge_base_sha || t.base_sha).slice(0, 10))} .. ${esc(t.head_sha.slice(0, 10))}</td></tr>` : ''}
        ${t.background ? `<tr><th>补充信息</th><td style="white-space:pre-wrap">${esc(t.background)}</td></tr>` : ''}
        <tr><th>ocr 状态</th><td>${esc(t.ocr_status || '—')}${t.exit_code ? `（退出码 ${t.exit_code}）` : ''}</td></tr>
        <tr><th>session</th><td class="mono">${esc(t.session_id || '—')}</td></tr>
        <tr><th>创建 / 完成</th><td>${esc(fmtTime(t.created_at))} → ${esc(fmtTime(t.finished_at))}</td></tr>
        ${t.message ? `<tr><th>消息</th><td>${esc(t.message)}</td></tr>` : ''}
        ${t.error ? `<tr><th>错误</th><td style="color:var(--critical)">${esc(t.error)}</td></tr>` : ''}
        ${cov ? `<tr><th>覆盖率</th><td>选中 ${cov.selected} · 完成 ${cov.completed} ·
          复用 ${cov.reused} · 失败 ${cov.failed} · 排除 ${cov.excluded}</td></tr>` : ''}
      </table>
    </div>

    ${findings.length ? `
      <h3>审查结果（${findings.length}）</h3>
      ${findings.map(f => `
        <div class="finding">
          <div class="head">
            ${sevBadge(f.severity)}
            <span class="badge" style="background:#232a38;color:var(--fg-dim)">${esc(f.category)}</span>
            <span class="path">${esc(f.path)}:${f.start_line}${f.end_line && f.end_line !== f.start_line ? '-' + f.end_line : ''}</span>
            ${f.is_new ? '<span class="badge low" style="margin-left:auto">新增</span>' : ''}
          </div>
          <div style="white-space:pre-wrap">${esc(f.content)}</div>
          ${f.existing_code ? `<div class="label">当前代码</div><pre>${esc(f.existing_code)}</pre>` : ''}
          ${f.suggestion_code ? `<div class="label">建议修改</div><pre>${esc(f.suggestion_code)}</pre>` : ''}
          <div class="label mono">指纹 ${esc((f.fingerprint || '').slice(0, 12))}</div>
        </div>`).join('')}`
      : `<div class="card empty">没有发现记录。${t.status === 'failed' ? '审查失败，请看上面的错误。' : ''}</div>`}

    ${(data.dispatches || []).length ? `
      <h3>分发记录</h3>
      <div class="tablecard"><table>
        <thead><tr><th>渠道</th><th>目标</th><th>状态</th><th class="num">HTTP</th><th>说明</th></tr></thead>
        <tbody>${data.dispatches.map(d => `
          <tr>
            <td>${esc(d.channel)}</td>
            <td class="mono" style="max-width:280px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(d.target)}</td>
            <td>${d.status === 'ok' ? '<span class="badge completed">成功</span>'
                 : d.status === 'failed' ? '<span class="badge failed">失败</span>'
                 : '<span class="badge off">跳过</span>'}</td>
            <td class="num">${d.http_code || '—'}</td>
            <td class="muted" style="font-size:12px">${esc(d.last_error || '')}</td>
          </tr>`).join('')}</tbody>
      </table></div>` : ''}
  `;

  $('#btnCancel').onclick = async () => {
    if (!confirm('确认中断？已得结果会保留，之后可以续跑。')) return;
    try {
      const r = await api(`/tasks/${encodeURIComponent(id)}/cancel`, { method: 'POST' });
      toast(r.immediate ? '已立即中断' : '已置中断标记，worker 将在数秒内终止子进程');
      every(1500, () => route());
    } catch (e) { toast(e.message, true); }
  };
  $('#btnResume').onclick = async () => {
    try { await api(`/tasks/${encodeURIComponent(id)}/resume`, { method: 'POST' });
      toast('已重新排队，将用原 session 续跑'); every(1500, () => route()); }
    catch (e) { toast(e.message, true); }
  };
  $('#btnRedis').onclick = async () => {
    try { await api(`/tasks/${encodeURIComponent(id)}/redispatch`, { method: 'POST' });
      toast('已重发通知（不会重跑审查）'); } catch (e) { toast(e.message, true); }
  };
  $('#btnRaw').onclick = () => {
    const w = window.open('', '_blank');
    w.document.write('<pre style="white-space:pre-wrap;font:12px/1.5 monospace;'
      + 'padding:16px;background:#0f1115;color:#e6e8ee">' + esc(JSON.stringify(data, null, 2)) + '</pre>');
  };

  // 还在跑就自动刷新
  if (canCancel) every(4000, () => route());
}

/* ==================== 弹窗表单 ==================== */

function projectForm(p, llm, onDone) {
  p = p || {};
  $('#modalBody').innerHTML = `
    <h2>${p.id ? '编辑项目' : '新增项目'}</h2>
    <div class="hint">仓库地址与访问令牌是必填项；其余走默认值即可，之后还能改。</div>

    <label>名称 <span class="req">*</span></label>
    <input id="pName" value="${esc(p.name || '')}" placeholder="nebula">

    <label>Git 地址 <span class="req">*</span></label>
    <input id="pURL" value="${esc(p.repo_url || '')}"
      placeholder="https://github.com/owner/repo.git ／ git@host:owner/repo.git ／ /path/to/repo.git">

    <div class="grid2">
      <div><label>仓库全名</label>
        <input id="pFull" value="${esc(p.repo_full_name || '')}" placeholder="owner/repo（留空自动推断）"></div>
      <div><label>默认分支</label>
        <input id="pBranch" value="${esc(p.default_branch || 'main')}"></div>
    </div>

    <label>访问令牌 ${p.has_token ? '<span class="muted">（已保存，留空不修改）</span>' : ''}</label>
    <input id="pToken" type="password" placeholder="${p.has_token ? '已配置' : 'ghp_... ／ fine-grained token'}">
    <div class="hint">用于克隆仓库、回写 MR 评论、读取 MR 列表。仅在需要回写 PR 时才必须。</div>

    <div class="grid2">
      <div><label>模型配置</label>
        <select id="pLLM">${['<option value="">（未选择）</option>'].concat(
          llm.map(x => `<option value="${esc(x.id)}" ${p.llm_profile_id === x.id ? 'selected' : ''}>${esc(x.name)} · ${esc(x.model)}</option>`)
        ).join('')}</select></div>
      <div><label>Effort</label><select id="pEffort">
        ${['low', 'medium', 'high'].map(v =>
          `<option ${(p.effort || 'medium') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
    </div>

    <div class="grid3">
      <div><label>并发子任务</label><input id="pConc" type="number" value="${p.concurrency || 2}"></div>
      <div><label>超时（分钟）</label><input id="pTimeout" type="number" value="${p.timeout_min || 15}"></div>
      <div><label>token 预算（0 不限）</label>
        <input id="pBudget" type="number" value="${p.max_tokens_budget || 0}"></div>
    </div>

    <div class="grid2">
      <div><label>评论门禁（≥此级别才回写行内评论）</label><select id="pReport">
        ${['critical', 'high', 'medium', 'low'].map(v =>
          `<option ${(p.report_severity || 'high') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
      <div><label>通知门禁（≥此级别才发 IM）</label><select id="pNotify">
        ${['critical', 'high', 'medium', 'low'].map(v =>
          `<option ${(p.notify_severity || 'high') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
    </div>

    <label>排除规则（gitignore 风格，逗号分隔）</label>
    <input id="pExclude" value="${esc(p.exclude || '')}" placeholder="**/generated/*,**/node_modules/*,**/*.min.js">

    <label style="margin-top:20px">项目级审查规则（rule.json）</label>
    <div class="hint" style="margin:0 0 8px">
      内置的 70 份语言规则会按文件路径自动匹配（<code>*.java</code> 走 java 规则、
      <code>*.py</code> 走 python 规则），<strong>不需要在这里配</strong>。
      这里只写本项目的特殊规范。留空则沿用仓库里的 <code>.opencodereview/rule.json</code>。
    </div>
    <textarea id="pRules" style="min-height:132px" placeholder='{
  "rules": [
    {
      "path": "**/*.java",
      "rule": "#### 团队强制规范\n- 数据访问一律走 MyBatis Mapper，禁止在 Service 里拼 SQL\n- DTO 禁止直接返回实体类",
      "merge_system_rule": true
    }
  ]
}'>${esc(p.rules_json || '')}</textarea>
    <div class="hint" id="pRulesSummary"></div>
    <div style="display:flex;gap:8px;margin-top:8px;flex-wrap:wrap;align-items:center">
      <input id="pRuleFiles" placeholder="校验用文件路径，逗号分隔，例如 src/A.java,src/b.py"
             style="flex:1;min-width:220px">
      <button class="sm" id="pRuleCheck" type="button">校验规则命中</button>
    </div>
    <div id="pRuleResult"></div>

    <details style="margin-top:16px">
      <summary>高级：分发渠道与自动修复</summary>
      <label>分发渠道（JSON）</label>
      <textarea id="pDispatch">${esc(p.dispatch_json || '[]')}</textarea>
      <div class="hint">例：<code>[{"channel":"pr_summary","enabled":true},{"channel":"pr_line_comment","enabled":true},{"channel":"wecom","url":"https://qyapi.weixin.qq.com/...","enabled":true}]</code></div>
      <div class="grid2">
        <div><label>自动修复</label><select id="pAutoFix">
          <option value="0" ${p.auto_fix ? '' : 'selected'}>关闭</option>
          <option value="1" ${p.auto_fix ? 'selected' : ''}>开启（第二期能力）</option>
        </select></div>
        <div><label>每个 MR 最多自动修复轮次</label>
          <input id="pMaxRounds" type="number" value="${p.max_fix_rounds || 2}"></div>
      </div>
    </details>

    <div class="row-actions">
      <button class="primary" id="pSave">保存</button>
      <button class="ghost" id="pClose">取消</button>
    </div>`;

  $('#modal').hidden = false;
  $('#pClose').onclick = () => { $('#modal').hidden = true; };

  const rulesSummary = () => {
    const box = $('#pRulesSummary');
    const raw = $('#pRules').value.trim();
    if (!raw) { box.textContent = '未配置 —— 沿用仓库内 .opencodereview/rule.json（如果你放了的话）'; return; }
    try {
      const rf = JSON.parse(raw);
      const arr = rf.rules || [];
      const paths = arr.map(x => x.path).filter(Boolean);
      const replaces = arr.some(x => x.merge_system_rule === false);
      box.innerHTML = `${arr.length} 条规则，覆盖：<span class="mono">${esc(paths.join(' / ') || '（无 path）')}</span>`
        + (replaces
            ? ' <span style="color:var(--critical)">· 含 merge_system_rule=false，会替换内置规则</span>'
            : ' · 与内置规则叠加');
    } catch (e) {
      box.innerHTML = `<span style="color:var(--critical)">JSON 解析失败：${esc(e.message)}</span>`;
    }
  };
  $('#pRules').addEventListener('input', rulesSummary);
  rulesSummary();

  $('#pRuleCheck').onclick = async () => {
    const box = $('#pRuleResult');
    const files = $('#pRuleFiles').value.split(',').map(x => x.trim()).filter(Boolean);
    if (!files.length) { toast('先填几个文件路径才能校验', true); return; }
    if (!p.id) { toast('先保存项目，再校验规则', true); return; }
    box.innerHTML = '<div class="hint">校验中……</div>';
    try {
      const r = await api(`/projects/${encodeURIComponent(p.id)}/rules/check`, {
        method: 'POST',
        body: JSON.stringify({ rules_json: $('#pRules').value.trim(), files }),
      });
      box.innerHTML = `
        <table style="margin-top:8px;font-size:12.5px">
          <thead><tr><th>文件</th><th>命中来源</th><th>pattern</th></tr></thead>
          <tbody>${r.matches.map(m => `
            <tr>
              <td class="mono">${esc(m.file)}</td>
              <td>${m.error
                    ? `<span style="color:var(--critical)">${esc(m.error.slice(0, 120))}</span>`
                    : (m.source && m.source.indexOf('built-in') >= 0
                        ? `<span style="color:var(--medium)">${esc(m.source)}</span>`
                        : `<span style="color:var(--ok)">${esc(m.source)}</span>`)}</td>
              <td class="mono">${esc(m.pattern || '—')}</td>
            </tr>`).join('')}</tbody>
        </table>
        <div class="hint">${esc(r.note)}</div>`;
    } catch (e) {
      box.innerHTML = `<div class="warn" style="margin-top:8px">${esc(e.message)}</div>`;
    }
  };

  $('#pSave').onclick = async () => {
    const name = $('#pName').value.trim();
    const url = $('#pURL').value.trim();
    if (!name || !url) { toast('名称和 Git 地址是必填的', true); return; }
    const body = {
      id: p.id || '', name, repo_url: url,
      repo_full_name: $('#pFull').value.trim(),
      default_branch: $('#pBranch').value.trim() || 'main',
      access_token: $('#pToken').value,
      llm_profile_id: $('#pLLM').value,
      effort: $('#pEffort').value,
      concurrency: Number($('#pConc').value) || 2,
      timeout_min: Number($('#pTimeout').value) || 15,
      max_tokens_budget: Number($('#pBudget').value) || 0,
      report_severity: $('#pReport').value,
      notify_severity: $('#pNotify').value,
      exclude: $('#pExclude').value.trim(),
      rules_json: $('#pRules').value.trim(),
      dispatch_json: $('#pDispatch').value.trim() || '[]',
      auto_fix: $('#pAutoFix').value === '1',
      max_fix_rounds: Number($('#pMaxRounds').value) || 2,
      enabled: p.enabled !== false,
    };
    try {
      await api('/projects', { method: 'POST', body: JSON.stringify(body) });
      $('#modal').hidden = true;
      toast('已保存');
      onDone && onDone();
    } catch (e) { toast(e.message, true); }
  };
}

function llmForm(p, onDone) {
  p = p || {};
  $('#modalBody').innerHTML = `
    <h2>${p.id ? '编辑' : '新增'}模型配置</h2>
    <div class="info">协议必须选 <code>openai</code> 才能对接 OpenAI 兼容网关；
      <code>base_url</code> 要带上 <code>/v1</code>（OCR 会自行拼 <code>/chat/completions</code>）。
      协议留空会默认打 <code>/v1/messages</code>，表现为 404，很容易被误读成「API key 无效」。</div>
    <label>名称 <span class="req">*</span></label>
    <input id="lName" value="${esc(p.name || '')}" placeholder="omnigate-glm">
    <label>Base URL <span class="req">*</span></label>
    <input id="lURL" value="${esc(p.base_url || '')}" placeholder="http://10.0.0.2:17777/v1">
    <label>模型 <span class="req">*</span></label>
    <input id="lModel" value="${esc(p.model || '')}" placeholder="glm-5.3">
    <label>协议</label>
    <select id="lProto">${['openai', 'anthropic'].map(v =>
      `<option ${(p.protocol || 'openai') === v ? 'selected' : ''}>${v}</option>`).join('')}</select>
    <label>API Token ${p.has_token ? '<span class="muted">（已保存，留空不修改）</span>' : ''}</label>
    <input id="lToken" type="password" placeholder="${p.has_token ? '已配置' : 'sk-... ／ vk-...'}">
    <div class="row-actions">
      <button class="primary" id="lSave">保存</button>
      <button class="ghost" id="lClose">取消</button>
    </div>`;
  $('#modal').hidden = false;
  $('#lClose').onclick = () => { $('#modal').hidden = true; };
  $('#lSave').onclick = async () => {
    const body = {
      id: p.id || '', name: $('#lName').value.trim(),
      base_url: $('#lURL').value.trim(), model: $('#lModel').value.trim(),
      protocol: $('#lProto').value, token: $('#lToken').value,
    };
    if (!body.name || !body.base_url || !body.model) {
      toast('名称、Base URL、模型都是必填的', true); return;
    }
    try {
      await api('/llm-profiles', { method: 'POST', body: JSON.stringify(body) });
      $('#modal').hidden = true;
      toast('已保存');
      onDone && onDone();
    } catch (e) { toast(e.message, true); }
  };
}

/* ==================== 启动 ==================== */

window.addEventListener('hashchange', route);
route();
