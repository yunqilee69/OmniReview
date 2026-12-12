/* OmniReview 面板 —— 无构建链的原生实现。
   后端 API 是稳定契约，将来换 React 只需替换这个目录。 */

const $ = (sel, root = document) => root.querySelector(sel);
const app = $('#app');

/* ---------- 基础设施 ---------- */

function token() { return localStorage.getItem('omnireview_token') || ''; }

async function api(path, opts = {}) {
  const headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
  if (token()) headers.Authorization = 'Bearer ' + token();
  const res = await fetch('/api' + path, { ...opts, headers });
  const text = await res.text();
  let body = null;
  try { body = text ? JSON.parse(text) : null; } catch { body = { error: text }; }
  if (!res.ok) {
    throw new Error((body && body.error) || ('HTTP ' + res.status));
  }
  return body;
}

function toast(msg, isErr = false) {
  const el = $('#toast');
  el.textContent = msg;
  el.className = 'toast' + (isErr ? ' err' : '');
  el.hidden = false;
  clearTimeout(toast._t);
  toast._t = setTimeout(() => { el.hidden = true; }, 3800);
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
  return d.toLocaleString('zh-CN', { hour12: false });
}

function fmtAgo(s) {
  if (!s) return '—';
  const d = new Date(s);
  const sec = (Date.now() - d.getTime()) / 1000;
  if (sec < 60) return '刚刚';
  if (sec < 3600) return Math.floor(sec / 60) + ' 分钟前';
  if (sec < 86400) return Math.floor(sec / 3600) + ' 小时前';
  return Math.floor(sec / 86400) + ' 天前';
}

function statusBadge(s) {
  const map = { queued: '排队中', running: '执行中', completed: '已完成', failed: '失败', canceled: '已中断' };
  return `<span class="badge ${esc(s)}">${map[s] || esc(s)}</span>`;
}

function sevBadge(s) { return `<span class="badge ${esc(s)}">${esc(s)}</span>`; }

/* ---------- 路由 ---------- */

const routes = [
  [/^#\/tasks$/, viewTasks],
  [/^#\/tasks\/(.+)$/, viewTaskDetail],
  [/^#\/projects$/, viewProjects],
  [/^#\/llm$/, viewLLM],
];

async function route() {
  const hash = location.hash || '#/tasks';
  document.querySelectorAll('#nav a').forEach(a => {
    a.classList.toggle('active', hash.indexOf(a.dataset.nav) >= 0);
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
  location.hash = '#/tasks';
}

/* ---------- 审查历史 ---------- */

let taskFilter = { status: '', project_id: '' };

async function viewTasks() {
  const [{ items, total }, projects] = await Promise.all([
    api('/tasks?' + new URLSearchParams({
      limit: '80',
      ...(taskFilter.status ? { status: taskFilter.status } : {}),
      ...(taskFilter.project_id ? { project_id: taskFilter.project_id } : {}),
    }).toString()),
    api('/projects'),
  ]);

  const opts = ['', 'queued', 'running', 'completed', 'failed', 'canceled']
    .map(s => `<option value="${s}" ${taskFilter.status === s ? 'selected' : ''}>${s || '全部状态'}</option>`).join('');
  const popts = ['<option value="">全部项目</option>'].concat(
    projects.map(p => `<option value="${esc(p.id)}" ${taskFilter.project_id === p.id ? 'selected' : ''}>${esc(p.name)}</option>`)
  ).join('');

  app.innerHTML = `
    <h2>审查历史 <span class="muted" style="font-size:13px;font-weight:400">共 ${total} 条</span></h2>
    <div class="card">
      <div style="display:flex;gap:10px;flex-wrap:wrap;align-items:center">
        <select id="fStatus" style="width:150px">${opts}</select>
        <select id="fProject" style="width:200px">${popts}</select>
        <button id="refresh" class="ghost">刷新</button>
        <span class="muted" style="margin-left:auto;font-size:12.5px">每 5 秒自动刷新</span>
      </div>
    </div>
    ${items.length === 0 ? `<div class="card muted">还没有审查任务。配置好项目后，向 <code>/webhook/github</code> 推送 PR 事件即可，或在项目页点「立即审查」。</div>` : `
    <div class="card" style="padding:0">
      <table>
        <thead><tr>
          <th>任务</th><th>项目</th><th>PR</th><th>状态</th>
          <th class="num">发现</th><th class="num">tokens</th><th>创建</th>
        </tr></thead>
        <tbody>
        ${items.map(t => `
          <tr style="cursor:pointer" onclick="location.hash='#/tasks/${esc(t.id)}'">
            <td class="mono">${esc(t.id)}</td>
            <td>${esc(projectName(projects, t.project_id))}</td>
            <td>${t.pr_number ? '#' + t.pr_number : '<span class="muted">—</span>'}</td>
            <td>${statusBadge(t.status)}</td>
            <td class="num">${t.comments_count || 0}</td>
            <td class="num">${t.total_tokens || 0}</td>
            <td class="muted" title="${esc(fmtTime(t.created_at))}">${esc(fmtAgo(t.created_at))}</td>
          </tr>`).join('')}
        </tbody>
      </table>
    </div>`}`;

  $('#fStatus').onchange = e => { taskFilter.status = e.target.value; route(); };
  $('#fProject').onchange = e => { taskFilter.project_id = e.target.value; route(); };
  $('#refresh').onclick = () => route();
  clearInterval(viewTasks._timer);
  viewTasks._timer = setTimeout(() => {
    if (location.hash.match(/^#\/tasks$/)) route();
  }, 5000);
}

function projectName(projects, id) {
  const p = projects.find(x => x.id === id);
  return p ? p.name : id;
}

/* ---------- 任务详情 ---------- */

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
    <h2>
      <a href="#/tasks" class="muted" style="font-size:13px">← 历史</a>
      任务 <span class="mono" style="font-size:14px">${esc(t.id)}</span>
      ${statusBadge(t.status)}
    </h2>

    ${data.incomplete_files > 0 ? `<div class="warn">
      ⚠️ 覆盖不完整：${data.incomplete_files} 个文件没审完。下面的结论不代表全量代码。
    </div>` : ''}

    <div class="stat-row">
      <div class="stat"><div class="k">需处理 (critical/high)</div><div class="v" style="color:var(--critical)">${actionable}</div></div>
      <div class="stat"><div class="k">全部发现</div><div class="v">${findings.length}</div></div>
      <div class="stat"><div class="k">文件已审</div><div class="v">${t.files_reviewed || 0}</div></div>
      <div class="stat"><div class="k">tokens</div><div class="v">${t.total_tokens || 0}</div></div>
      <div class="stat"><div class="k">耗时</div><div class="v">${((t.elapsed_ms || 0) / 1000).toFixed(1)}s</div></div>
    </div>

    <div class="card">
      <h3 style="margin-top:0">任务信息</h3>
      <table>
        <tr><th style="width:130px">类型</th><td>${esc(t.kind)} · 触发 ${esc(t.trigger)}</td></tr>
        ${t.pr_number ? `<tr><th>PR</th><td>#${t.pr_number} ${esc(t.title || '')}</td></tr>` : ''}
        ${t.head_sha ? `<tr><th>范围</th><td class="mono">${esc((t.merge_base_sha || t.base_sha).slice(0, 10))} .. ${esc(t.head_sha.slice(0, 10))}</td></tr>` : ''}
        <tr><th>ocr 状态</th><td>${esc(t.ocr_status || '—')} ${t.exit_code ? `（退出码 ${t.exit_code}）` : ''}</td></tr>
        <tr><th>session</th><td class="mono">${esc(t.session_id || '—')}</td></tr>
        <tr><th>创建 / 完成</th><td>${esc(fmtTime(t.created_at))} → ${esc(fmtTime(t.finished_at))}</td></tr>
        ${t.message ? `<tr><th>消息</th><td>${esc(t.message)}</td></tr>` : ''}
        ${t.error ? `<tr><th>错误</th><td style="color:var(--critical)">${esc(t.error)}</td></tr>` : ''}
        ${cov ? `<tr><th>覆盖率</th><td>选中 ${cov.selected} · 完成 ${cov.completed} · 复用 ${cov.reused} · 失败 ${cov.failed} · 排除 ${cov.excluded}</td></tr>` : ''}
      </table>
      <div class="row-actions">
        <button class="danger" id="btnCancel" ${canCancel ? '' : 'disabled'}>中断</button>
        <button id="btnResume" ${canResume ? '' : 'disabled'} title="${canResume ? '用已有 session 续跑，不重复消耗已完成的文件' : '没有可续跑的 session'}">续跑</button>
        <button id="btnRedis" ${t.status === 'completed' || t.status === 'failed' ? '' : 'disabled'}>重发通知</button>
        <button class="ghost" id="btnRaw">查看原始 JSON</button>
      </div>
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
        <div>${esc(f.content)}</div>
        ${f.existing_code ? `<div class="label">当前代码</div><pre>${esc(f.existing_code)}</pre>` : ''}
        ${f.suggestion_code ? `<div class="label">建议修改</div><pre>${esc(f.suggestion_code)}</pre>` : ''}
        <div class="label mono">指纹 ${esc((f.fingerprint || '').slice(0, 12))}</div>
      </div>`).join('')}` : `<div class="card muted">没有发现记录。${t.status === 'failed' ? '审查失败，请查看任务信息里的错误。' : ''}</div>`}

    ${(data.dispatches || []).length ? `
    <h3>分发记录</h3>
    <div class="card" style="padding:0">
      <table>
        <thead><tr><th>渠道</th><th>目标</th><th>状态</th><th>HTTP</th><th>错误</th></tr></thead>
        <tbody>${data.dispatches.map(d => `
          <tr>
            <td>${esc(d.channel)}</td>
            <td class="mono" style="max-width:280px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(d.target)}</td>
            <td>${d.status === 'ok' ? '<span class="badge completed">成功</span>' : d.status === 'failed' ? '<span class="badge failed">失败</span>' : '<span class="badge queued">跳过</span>'}</td>
            <td class="num">${d.http_code || '—'}</td>
            <td class="muted" style="font-size:12px">${esc(d.last_error || '')}</td>
          </tr>`).join('')}</tbody>
      </table>
    </div>` : ''}
  `;

  $('#btnCancel').onclick = async () => {
    if (!confirm('确认中断这个任务？已得结果会保留，之后可以续跑。')) return;
    try {
      const r = await api(`/tasks/${encodeURIComponent(id)}/cancel`, { method: 'POST' });
      toast(r.immediate ? '已立即中断' : '已置中断标记，worker 将在数秒内终止子进程');
      setTimeout(route, 1500);
    } catch (e) { toast(e.message, true); }
  };
  $('#btnResume').onclick = async () => {
    try {
      await api(`/tasks/${encodeURIComponent(id)}/resume`, { method: 'POST' });
      toast('已重新排队，将用原 session 续跑');
      setTimeout(route, 1200);
    } catch (e) { toast(e.message, true); }
  };
  $('#btnRedis').onclick = async () => {
    try {
      await api(`/tasks/${encodeURIComponent(id)}/redispatch`, { method: 'POST' });
      toast('已重发通知（不会重跑审查）');
      setTimeout(route, 1000);
    } catch (e) { toast(e.message, true); }
  };
  $('#btnRaw').onclick = () => {
    const raw = JSON.stringify(data, null, 2);
    const w = window.open('', '_blank');
    w.document.write('<pre style="white-space:pre-wrap;font:12px/1.5 monospace;padding:16px">' + esc(raw) + '</pre>');
  };
}

/* ---------- 项目配置 ---------- */

async function viewProjects() {
  const [projects, profiles] = await Promise.all([api('/projects'), api('/llm-profiles')]);
  app.innerHTML = `
    <h2>项目配置</h2>
    <div class="card">
      <p class="muted" style="margin-top:0">一个项目 = 一个被审查的仓库 + 它的全部配置。审查规则请放仓库内的
        <code>.opencodereview/rule.json</code>（可 review、可版本化），这里只放运维配置。</p>
      ${projects.length === 0 ? '<p class="muted">还没有项目，点下面的按钮添加。</p>' : `
      <table>
        <thead><tr><th>名称</th><th>仓库</th><th>模型</th><th>门禁</th><th>状态</th><th></th></tr></thead>
        <tbody>${projects.map(p => `
          <tr>
            <td>${esc(p.name)}</td>
            <td class="mono">${esc(p.repo_full_name || p.repo_url)}</td>
            <td>${esc(profileName(profiles, p.llm_profile_id))}</td>
            <td class="muted">评论 ≥${esc(p.report_severity)} · 通知 ≥${esc(p.notify_severity)}</td>
            <td>${p.enabled ? '<span class="badge completed">启用</span>' : '<span class="badge queued">停用</span>'}</td>
            <td style="text-align:right">
              <button class="sm ghost" data-edit="${esc(p.id)}">编辑</button>
              <button class="sm ghost" data-run="${esc(p.id)}">立即审查</button>
            </td>
          </tr>`).join('')}</tbody>
      </table>`}
      <div class="row-actions"><button class="primary" id="btnNew">+ 新增项目</button></div>
    </div>`;

  $('#btnNew').onclick = () => projectForm(null, profiles);
  app.querySelectorAll('[data-edit]').forEach(b => {
    b.onclick = () => projectForm(projects.find(p => p.id === b.dataset.edit), profiles);
  });
  app.querySelectorAll('[data-run]').forEach(b => {
    b.onclick = () => runNow(b.dataset.run);
  });
}

function profileName(profiles, id) {
  const p = profiles.find(x => x.id === id);
  return p ? p.name : '<span class="muted">未配置</span>';
}

function projectForm(p, profiles) {
  p = p || {};
  const dispatch = p.dispatch_json ? p.dispatch_json : '[]';
  $('#modalBody').innerHTML = `
    <h2 style="margin-top:0">${p.id ? '编辑项目' : '新增项目'}</h2>
    <label>名称</label>
    <input id="pName" value="${esc(p.name || '')}" placeholder="nebula">
    <div class="grid2">
      <div><label>仓库全名</label><input id="pFull" value="${esc(p.repo_full_name || '')}" placeholder="owner/repo"></div>
      <div><label>默认分支</label><input id="pBranch" value="${esc(p.default_branch || 'main')}"></div>
    </div>
    <label>克隆地址</label>
    <input id="pURL" value="${esc(p.repo_url || '')}" placeholder="git@github.com:owner/repo.git 或 https://...">
    <label>访问令牌 ${p.has_token ? '<span class="muted">（已保存，留空则不修改）</span>' : ''}</label>
    <input id="pToken" type="password" placeholder="${p.has_token ? '已配置' : 'ghp_... 或 fine-grained token'}">
    <label>LLM 配置</label>
    <select id="pLLM">${['<option value="">（未选择）</option>'].concat(
      profiles.map(x => `<option value="${esc(x.id)}" ${p.llm_profile_id === x.id ? 'selected' : ''}>${esc(x.name)} · ${esc(x.model)}</option>`)
    ).join('')}</select>
    <div class="grid3">
      <div><label>Effort</label><select id="pEffort">
        ${['low', 'medium', 'high'].map(v => `<option ${(p.effort || 'medium') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
      <div><label>并发子任务</label><input id="pConc" type="number" value="${p.concurrency || 2}"></div>
      <div><label>超时(分钟)</label><input id="pTimeout" type="number" value="${p.timeout_min || 15}"></div>
    </div>
    <div class="grid2">
      <div><label>评论门禁（≥此级别回写行内评论）</label><select id="pReport">
        ${['critical', 'high', 'medium', 'low'].map(v => `<option ${(p.report_severity || 'high') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
      <div><label>通知门禁（≥此级别发 IM）</label><select id="pNotify">
        ${['critical', 'high', 'medium', 'low'].map(v => `<option ${(p.notify_severity || 'high') === v ? 'selected' : ''}>${v}</option>`).join('')}
      </select></div>
    </div>
    <div class="grid2">
      <div><label>排除规则（gitignore 风格，逗号分隔）</label><input id="pExclude" value="${esc(p.exclude || '')}" placeholder="**/generated/*,**/*.min.js"></div>
      <div><label>token 预算（0 = 不限）</label><input id="pBudget" type="number" value="${p.max_tokens_budget || 0}"></div>
    </div>
    <label>分发渠道（JSON）</label>
    <textarea id="pDispatch">${esc(dispatch)}</textarea>
    <div class="hint">例：<code>[{"channel":"pr_summary","enabled":true},{"channel":"pr_line_comment","enabled":true},{"channel":"wecom","url":"https://qyapi.weixin.qq.com/...","enabled":true}]</code></div>
    <div class="row-actions">
      <button class="primary" id="pSave">保存</button>
      <button class="ghost" id="pClose">取消</button>
    </div>`;
  $('#modal').hidden = false;
  $('#pClose').onclick = () => { $('#modal').hidden = true; };
  $('#pSave').onclick = async () => {
    const body = {
      id: p.id || '',
      name: $('#pName').value.trim(),
      repo_full_name: $('#pFull').value.trim(),
      repo_url: $('#pURL').value.trim(),
      default_branch: $('#pBranch').value.trim() || 'main',
      access_token: $('#pToken').value,
      llm_profile_id: $('#pLLM').value,
      effort: $('#pEffort').value,
      concurrency: Number($('#pConc').value) || 2,
      timeout_min: Number($('#pTimeout').value) || 15,
      report_severity: $('#pReport').value,
      notify_severity: $('#pNotify').value,
      exclude: $('#pExclude').value.trim(),
      max_tokens_budget: Number($('#pBudget').value) || 0,
      dispatch_json: $('#pDispatch').value.trim() || '[]',
      enabled: p.enabled !== false,
    };
    try {
      const saved = await api('/projects', { method: 'POST', body: JSON.stringify(body) });
      $('#modal').hidden = true;
      toast('已保存');
      // 保留当前表单值以便立即发起一次审查
      sessionStorage.setItem('omnireview_last_project', saved.id);
      route();
    } catch (e) { toast(e.message, true); }
  };
}

async function runNow(projectId) {
  const ref = prompt('审查哪个分支/提交？（留空 = 审工作区；填 master 则审 origin/master 相对 HEAD）', '');
  if (ref === null) return;
  try {
    const r = await api('/tasks', {
      method: 'POST',
      body: JSON.stringify({ project_id: projectId, kind: 'code_review', ref: ref.trim(), dedupe: false }),
    });
    toast('已创建任务 ' + r.task.id);
    location.hash = '#/tasks/' + r.task.id;
  } catch (e) { toast(e.message, true); }
}

/* ---------- LLM 配置 ---------- */

async function viewLLM() {
  const profiles = await api('/llm-profiles');
  app.innerHTML = `
    <h2>LLM 配置</h2>
    <div class="card">
      <p class="muted" style="margin-top:0">OpenCodeReview 通过 <code>OCR_LLM_URL</code> /
        <code>OCR_LLM_TOKEN</code> / <code>OCR_LLM_MODEL</code> 三个环境变量取用模型，
        每次调用独立注入，所以不同项目可以用不同模型而不串味。</p>
      <div class="warn" style="background:#1f2a3a;border-color:#2f4460;color:#a8c7f0">
        协议必须选 <code>openai</code> 才能对接 OpenAI 兼容网关；<code>base_url</code> 要带上
        <code>/v1</code>（OCR 会自行拼 <code>/chat/completions</code>）。
        协议留空会默认打 <code>/v1/messages</code>，表现为 404。
      </div>
      ${profiles.length === 0 ? '<p class="muted">还没有配置。</p>' : `
      <table>
        <thead><tr><th>名称</th><th>端点</th><th>模型</th><th>协议</th><th></th></tr></thead>
        <tbody>${profiles.map(x => `
          <tr>
            <td>${esc(x.name)}</td>
            <td class="mono">${esc(x.base_url)}</td>
            <td class="mono">${esc(x.model)}</td>
            <td>${esc(x.protocol)}</td>
            <td style="text-align:right"><button class="sm ghost" data-edit="${esc(x.id)}">编辑</button></td>
          </tr>`).join('')}</tbody>
      </table>`}
      <div class="row-actions"><button class="primary" id="btnNewLLM">+ 新增</button></div>
    </div>`;

  $('#btnNewLLM').onclick = () => llmForm(null);
  app.querySelectorAll('[data-edit]').forEach(b => {
    b.onclick = () => llmForm(profiles.find(x => x.id === b.dataset.edit));
  });
}

function llmForm(p) {
  p = p || {};
  $('#modalBody').innerHTML = `
    <h2 style="margin-top:0">${p.id ? '编辑' : '新增'} LLM 配置</h2>
    <label>名称</label><input id="lName" value="${esc(p.name || '')}" placeholder="omnigate-glm">
    <label>Base URL</label><input id="lURL" value="${esc(p.base_url || '')}" placeholder="http://127.0.0.1:17777/v1">
    <label>模型</label><input id="lModel" value="${esc(p.model || '')}" placeholder="glm-5.3">
    <label>协议</label><select id="lProto">
      ${['openai', 'anthropic'].map(v => `<option ${(p.protocol || 'openai') === v ? 'selected' : ''}>${v}</option>`).join('')}
    </select>
    <label>API Token ${p.has_token ? '<span class="muted">（已保存，留空则不修改）</span>' : ''}</label>
    <input id="lToken" type="password" placeholder="${p.has_token ? '已配置' : 'sk-... / vk-...'}">
    <div class="row-actions">
      <button class="primary" id="lSave">保存</button>
      <button class="ghost" id="lClose">取消</button>
    </div>`;
  $('#modal').hidden = false;
  $('#lClose').onclick = () => { $('#modal').hidden = true; };
  $('#lSave').onclick = async () => {
    try {
      await api('/llm-profiles', {
        method: 'POST',
        body: JSON.stringify({
          id: p.id || '', name: $('#lName').value.trim(),
          base_url: $('#lURL').value.trim(), model: $('#lModel').value.trim(),
          protocol: $('#lProto').value, token: $('#lToken').value,
        }),
      });
      $('#modal').hidden = true;
      toast('已保存');
      route();
    } catch (e) { toast(e.message, true); }
  };
}

/* ---------- 启动 ---------- */

$('#tokenBtn').onclick = () => {
  const t = prompt('访问令牌（服务端配置了 OMNIREVIEW_ADMIN_TOKEN 时需要）', token());
  if (t === null) return;
  if (t) localStorage.setItem('omnireview_token', t);
  else localStorage.removeItem('omnireview_token');
  toast('已更新令牌');
  route();
};

window.addEventListener('hashchange', route);
route();
