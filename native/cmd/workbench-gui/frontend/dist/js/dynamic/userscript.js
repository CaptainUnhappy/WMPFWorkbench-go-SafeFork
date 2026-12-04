(() => {
  const d = window.WMPFDynamic;
  const c = d.common;
  const esc = c.esc;
  let editingId = '';

  function setEditing(id) {
    editingId = id || '';
    const save = document.querySelector('[data-act="script-add"]');
    const cancel = document.querySelector('[data-act="script-cancel"]');
    if (save) save.textContent = editingId ? '保存修改' : '保存脚本';
    if (cancel) cancel.style.display = editingId ? '' : 'none';
  }
  function fillForm(script, source) {
    document.getElementById('dynScriptName').value = script.name || '';
    document.getElementById('dynScriptMatch').value = (script.match || []).join(',');
    document.getElementById('dynScriptRunAt').value = script.runAt || 'document_start';
    document.getElementById('dynScriptSource').value = source || '';
  }
  function clearForm() {
    fillForm({}, '');
    setEditing('');
  }
  function renderList(result) {
    const box = document.getElementById('dynScriptList');
    if (!box) return;
    const rows = (result && result.scripts) || [];
    if (!rows.length) { box.innerHTML = c.empty('还没有 Userscript。'); return; }
    box.innerHTML = rows.map(s => `<div class="dynamic-item"><div class="dynamic-item-head"><strong>${esc(s.name)}</strong><span class="dynamic-badge ${s.enabled ? 'on' : ''}">${s.enabled ? '已启用' : '已停用'}</span></div><div class="meta">${esc((s.match || []).join(', ') || '*')} · ${esc(s.runAt || 'document_start')} · ${esc(s.id)}</div><div class="dynamic-actions"><button data-script-edit="${esc(s.id)}">修改</button><button data-script-toggle="${esc(s.id)}" data-enabled="${!s.enabled}">${s.enabled ? '停用' : '启用'}</button><button data-script-remove="${esc(s.id)}">删除</button></div></div>`).join('');
    box.querySelectorAll('[data-script-edit]').forEach(btn => btn.addEventListener('click', async () => {
      const result = await c.invoke('userscript.get', {id: btn.dataset.scriptEdit}, null);
      if (!result || !result.script) { c.out('dynScriptOut', result && (result.message || result.reason) || '读取脚本失败'); return; }
      fillForm(result.script, result.source);
      setEditing(result.script.id);
      c.out('dynScriptOut', '已载入「' + result.script.name + '」，修改后点「保存修改」');
      const name = document.getElementById('dynScriptName');
      if (name && name.scrollIntoView) name.scrollIntoView({block: 'nearest'});
    }));
    box.querySelectorAll('[data-script-toggle]').forEach(btn => btn.addEventListener('click', async () => { await c.invoke('userscript.' + (btn.dataset.enabled === 'true' ? 'enable' : 'disable'), {id: btn.dataset.scriptToggle}); refresh(); }));
    box.querySelectorAll('[data-script-remove]').forEach(btn => btn.addEventListener('click', async () => {
      await c.invoke('userscript.remove', {id: btn.dataset.scriptRemove});
      if (btn.dataset.scriptRemove === editingId) clearForm();
      refresh();
    }));
  }
  async function refresh() { renderList(await c.invoke('userscript.list', {}, null)); }
  d.register({
    key: 'userscript', title: 'Userscript',
    html: `<div class="dynamic-grid"><div class="card"><h2>新增脚本</h2><label class="dynamic-label">名称</label><input class="dynamic-input" id="dynScriptName" placeholder="例如：页面探针"><label class="dynamic-label">匹配 AppID（逗号分隔，空为 *）</label><input class="dynamic-input" id="dynScriptMatch" placeholder="wx123...,*"><label class="dynamic-label">运行时机</label><select class="dynamic-input" id="dynScriptRunAt"><option value="document_start">document_start</option><option value="document_end">document_end</option><option value="document_idle">document_idle</option></select><label class="dynamic-label">脚本源码</label><textarea class="dynamic-textarea" id="dynScriptSource" placeholder="// 在这里编写 JavaScript"></textarea><div class="dynamic-actions"><button data-act="script-add">保存脚本</button><button data-act="script-cancel" style="display:none">取消修改</button><button data-act="script-reload">应用到当前目标</button></div><div class="dynamic-detail" id="dynScriptOut">—</div></div><div class="card"><h2>已保存脚本</h2><p class="muted small">脚本持久化保存；目标 setup 后由后端重新注入。点「修改」把脚本载入左侧编辑。</p><div class="dynamic-list" id="dynScriptList"></div></div></div>`,
    init(root) {
      root.querySelector('[data-act="script-add"]').addEventListener('click', async e => {
        const name = document.getElementById('dynScriptName').value.trim();
        const source = document.getElementById('dynScriptSource').value;
        if (!name || !source.trim()) { c.out('dynScriptOut', '名称和源码不能为空'); return; }
        const match = document.getElementById('dynScriptMatch').value.split(',').map(x => x.trim()).filter(Boolean);
        const args = {name, source, match, runAt: document.getElementById('dynScriptRunAt').value};
        const tool = editingId ? 'userscript.update' : 'userscript.add';
        if (editingId) args.id = editingId;
        const result = await c.invoke(tool, args, 'dynScriptOut', e.currentTarget);
        if (result && !result.error) setEditing('');
        refresh();
      });
      root.querySelector('[data-act="script-cancel"]').addEventListener('click', () => {
        clearForm();
        c.out('dynScriptOut', '已取消修改');
      });
      root.querySelector('[data-act="script-reload"]').addEventListener('click', async e => { await c.invoke('userscript.reload', {}, 'dynScriptOut', e.currentTarget); refresh(); });
    },
    refresh
  });
})();
