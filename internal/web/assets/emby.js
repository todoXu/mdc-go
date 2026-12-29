import { api, escapeHTML as h } from './api.js';

const nav = `<nav class="settings-nav"><a href="#/settings/common">整理</a><a href="#/settings/watch-dir">监控</a><a href="#/settings/download">下载</a><a href="#/settings/naming">命名</a><a href="#/settings/watermark">系统水印</a><a href="#/settings/custom">自定义规则</a><a href="#/settings/metadata">元数据</a><a href="#/settings/nfo">NFO</a><a class="active" href="#/settings/emby">头像</a><a href="#/settings/system">系统</a><a href="#/settings/mcp">MCP</a><a href="#/settings/user">用户</a></nav>`;
const field = (id, label, note, value, extra = '') => `<div class="field"><label class="field-label" for="emby-${id}">${label}<small>${note}</small></label><input id="emby-${id}" type="text" value="${h(value ?? '')}" ${extra}></div>`;

export async function embySettings({ heading, toast, markDirty, clearDirty, reload }) {
  const config = await api('/api/config/actress');
  const emby = config.emby_config;
  const selectedLibraries = new Set(String(emby.library_ids || '').split(',').map((id) => id.trim()).filter(Boolean));
  return {
    html: heading('设置', '连接 Emby，配置新演员入库后的刮削。') + `<div class="settings-layout emby-settings">${nav}<form id="emby-form" class="panel">
      <div class="download-section-title"><h2>Emby 连接</h2></div>
      ${field('server', 'Emby 服务器地址', '以 http:// 或 https:// 开头，例如 http://192.168.1.10:8096/', emby.server_address, 'placeholder="http://192.168.1.10:8096/" spellcheck="false"')}
      <div class="field"><label class="field-label" for="emby-key">Emby API Key<small>在 Emby 管理后台的 API 密钥页面创建。</small></label><div class="system-secret"><input id="emby-key" type="password" value="${h(emby.api_key)}" autocomplete="off" spellcheck="false"><button id="emby-key-toggle" class="button small" type="button">显示</button></div></div>
      ${field('user', 'Emby User ID', '可选；填写后仅处理该用户可访问的演员。', emby.user_id, 'spellcheck="false"')}
      <div class="field"><div class="field-label">选择媒体库<small>先保存 Emby 连接信息，再读取可用媒体库；不选择表示全部媒体库。</small></div><div class="emby-library-picker"><div class="emby-library-actions"><button id="emby-load-libraries" class="button" type="button">读取媒体库</button><button id="emby-all-libraries" class="button" type="button" hidden>设为全部</button><span id="emby-library-status">${selectedLibraries.size ? `已选择 ${selectedLibraries.size} 个媒体库` : '全部媒体库'}</span></div><div id="emby-library-list" class="emby-library-list" role="group" aria-label="选择媒体库"></div></div></div>
      <div class="field"><label class="field-label" for="emby-refresh">刮削完成后自动扫描媒体库<small>刮削、重新整理或编辑元数据完成后，让 Emby 扫描上面选择的媒体库（不选则扫描全部）。批量刮削时等整批结束后只扫描一次。</small></label><input id="emby-refresh" class="switch" type="checkbox" ${emby.refresh_after_scrape ? 'checked' : ''}></div>
      <div class="download-section-title"><h2>自动刮削</h2></div>
      <div class="field"><label class="field-label" for="emby-auto">新演员入库时自动刮削<small>按检查周期读取 Emby 演员，没有记录的演员按下面的配置从 Gfriends 刮一次头像并记录下来，之后不再处理。第一次开启时会把 Emby 里现有的演员全部处理一遍。</small></label><input id="emby-auto" class="switch" type="checkbox" ${emby.auto_scrape_new_actors ? 'checked' : ''}></div>
      <div class="field"><label class="field-label" for="emby-interval">检查周期（分钟）<small>每隔多久检查一次新演员；范围 1～1440 分钟。保存设置后会立即检查一次。</small></label><input id="emby-interval" type="number" min="1" max="1440" step="1" value="${h(emby.new_actor_check_interval ?? 10)}" required></div>
      <div class="field"><div class="field-label">检查情况<small>当前 Emby 服务器上的累计结果。</small></div><div id="emby-new-actor-status" class="emby-new-actor-status">正在读取…</div></div>
      <div class="download-section-title"><h2>刮削内容</h2></div>
      <div class="field"><label class="field-label" for="emby-pics">演员图片<small>为新演员刮削头像。关闭后新演员只记录，不刮削。</small></label><input id="emby-pics" class="switch" type="checkbox" ${config.scrape_pics ? 'checked' : ''}></div>
      <div class="field"><label class="field-label" for="emby-overwrite">元数据覆盖模式<small>新演员在 Emby 里已有头像时：选「覆盖图片」或「覆盖全部」会替换为 Gfriends 头像，其他选项保留原头像。</small></label><select id="emby-overwrite"><option value="0" ${config.overwrite_mode === 0 ? 'selected' : ''}>仅刮削缺失的元数据</option><option value="1" ${config.overwrite_mode === 1 ? 'selected' : ''}>覆盖文本字段</option><option value="2" ${config.overwrite_mode === 2 ? 'selected' : ''}>覆盖图片</option><option value="3" ${config.overwrite_mode === 3 ? 'selected' : ''}>覆盖全部</option></select></div>
      <div class="savebar"><span id="emby-save-status">修改后请保存</span><div><button id="emby-reset" class="button" type="button">撤销修改</button> <button class="button primary" type="submit">保存修改</button></div></div>
    </form></div>`,
    bind() {
      const form = document.querySelector('#emby-form');
      const libraryList = document.querySelector('#emby-library-list');
      const libraryStatus = document.querySelector('#emby-library-status');
      const allLibraries = document.querySelector('#emby-all-libraries');
      const updateLibraryStatus = () => { libraryStatus.textContent = selectedLibraries.size ? `已选择 ${selectedLibraries.size} 个媒体库` : '全部媒体库'; };
      const statusBox = document.querySelector('#emby-new-actor-status');
      const time = (value) => (value ? new Date(value).toLocaleString() : '');
      const loadNewActorStatus = async () => {
        if (!statusBox.isConnected) return;
        try {
          const status = await api('/api/actor-tools/new-actors');
          const c = status.counts;
          const last = status.running ? '正在检查…' : status.last_check ? `上次检查 ${h(time(status.last_check))}，发现 ${status.last_new} 个新演员` : (emby.auto_scrape_new_actors ? '尚未检查' : '未开启');
          const error = status.last_error ? `<div class="emby-new-actor-error">${h(status.last_error)}</div>` : '';
          const totals = `已记录 ${Object.values(c).reduce((sum, value) => sum + value, 0)} 位 · 已刮头像 ${c.updated} · Emby 已有头像 ${c.has_image} · Gfriends 未收录 ${c.no_gfriends} · 未刮削 ${c.skipped} · 待重试 ${c.pending} · 失败 ${c.failed}`;
          const failures = status.failures.length ? `<ul class="emby-new-actor-failures">${status.failures.map((item) => `<li>${h(item.name)}：${h(item.error)}</li>`).join('')}</ul>` : '';
          statusBox.innerHTML = `<strong>${last}</strong><small>${totals}</small>${error}${failures}`;
        } catch (error) { statusBox.textContent = error.message; }
      };
      loadNewActorStatus();
      form.oninput = form.onchange = () => { markDirty(); document.querySelector('#emby-save-status').textContent = '有尚未保存的修改'; };
      document.querySelector('#emby-load-libraries').onclick = async () => {
        if (document.querySelector('#emby-server').value.trim() !== (emby.server_address || '') || document.querySelector('#emby-key').value.trim() !== (emby.api_key || '') || document.querySelector('#emby-user').value.trim() !== (emby.user_id || '')) {
          toast('请先保存 Emby 连接信息，再读取媒体库', true); return;
        }
        const button = document.querySelector('#emby-load-libraries');
        button.disabled = true; libraryStatus.textContent = '正在读取媒体库…';
        try {
          const result = await api('/api/emby/libraries', { timeout: 12000 });
          libraryList.innerHTML = result.data.map((item) => `<label class="emby-library-option"><input type="checkbox" value="${h(item.id)}" ${selectedLibraries.has(item.id) ? 'checked' : ''}><span>${h(item.name)}${item.type ? `<small>${h(item.type)}</small>` : ''}</span></label>`).join('');
          allLibraries.hidden = !result.data.length;
          updateLibraryStatus();
          if (!result.data.length) libraryStatus.textContent = '没有找到可用媒体库';
        } catch (error) { libraryStatus.textContent = error.message; toast(error.message, true); }
        finally { button.disabled = false; }
      };
      libraryList.onchange = (event) => {
        const checkbox = event.target.closest('input[type="checkbox"]');
        if (!checkbox) return;
        if (checkbox.checked) selectedLibraries.add(checkbox.value); else selectedLibraries.delete(checkbox.value);
        updateLibraryStatus();
      };
      allLibraries.onclick = () => {
        selectedLibraries.clear();
        libraryList.querySelectorAll('input[type="checkbox"]').forEach((checkbox) => { checkbox.checked = false; });
        updateLibraryStatus(); markDirty(); document.querySelector('#emby-save-status').textContent = '有尚未保存的修改';
      };
      document.querySelector('#emby-key-toggle').onclick = () => {
        const input = document.querySelector('#emby-key');
        input.type = input.type === 'password' ? 'text' : 'password';
        document.querySelector('#emby-key-toggle').textContent = input.type === 'password' ? '显示' : '隐藏';
      };
      document.querySelector('#emby-reset').onclick = () => { clearDirty(); reload(); toast('已撤销未保存的修改'); };
      form.onsubmit = async (event) => {
        event.preventDefault();
        const server = document.querySelector('#emby-server').value.trim();
        const key = document.querySelector('#emby-key').value.trim();
        const auto = document.querySelector('#emby-auto').checked;
        if (server && !/^https?:\/\//i.test(server)) { toast('Emby 服务器地址须以 http:// 或 https:// 开头', true); return; }
        if (auto && (!server || !key)) { toast('启用自动刮削前请填写 Emby 服务器地址和 API Key', true); return; }
        const refresh = document.querySelector('#emby-refresh').checked;
        if (refresh && (!server || !key)) { toast('启用自动扫描媒体库前请填写 Emby 服务器地址和 API Key', true); return; }
        const interval = Number(document.querySelector('#emby-interval').value);
        if (!Number.isInteger(interval) || interval < 1 || interval > 1440) { toast('检查周期须为 1～1440 分钟的整数', true); return; }
        const body = {
          enabled: auto,
          scrape_info: config.scrape_info,
          scrape_pics: document.querySelector('#emby-pics').checked,
          overwrite_mode: Number(document.querySelector('#emby-overwrite').value),
          emby_config: {
            server_address: server,
            api_key: key,
            user_id: document.querySelector('#emby-user').value.trim() || null,
            library_ids: [...selectedLibraries].join(','),
            auto_scrape_new_actors: auto,
            new_actor_check_interval: interval,
            refresh_after_scrape: refresh,
          },
        };
        try { await api('/api/config/actress', { method: 'PUT', body }); Object.assign(emby, body.emby_config); clearDirty(); document.querySelector('#emby-save-status').textContent = '头像设置已保存'; toast('头像设置已保存'); if (auto) setTimeout(loadNewActorStatus, 3000); }
        catch (error) { toast(error.message, true); }
      };
    },
  };
}
