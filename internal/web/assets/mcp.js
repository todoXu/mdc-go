import { api, escapeHTML as h } from './api.js';

const nav = `<nav class="settings-nav"><a href="#/settings/common">整理</a><a href="#/settings/watch-dir">监控</a><a href="#/settings/download">下载</a><a href="#/settings/naming">命名</a><a href="#/settings/watermark">系统水印</a><a href="#/settings/custom">自定义规则</a><a href="#/settings/metadata">元数据</a><a href="#/settings/nfo">NFO</a><a href="#/settings/emby">头像</a><a href="#/settings/system">系统</a><a class="active" href="#/settings/mcp">MCP</a><a href="#/settings/user">用户</a></nav>`;

const statusState = (enabled, token) => {
  if (!enabled) return { text: '未启用', className: 'is-off' };
  if (token.length < 16) return { text: 'Token 无效', className: 'is-error' };
  return { text: '运行中', className: '' };
};

const clientConfig = (endpoint, token, reveal) => {
  const value = reveal && token ? token : '<token>';
  return JSON.stringify(
    {
      mcpServers: {
        'mdc-go': {
          url: endpoint,
          headers: { Authorization: 'Bearer ' + value },
        },
      },
    },
    null,
    2,
  );
};

const randomToken = () => {
  const bytes = new Uint8Array(32);
  if (window.crypto && window.crypto.getRandomValues) window.crypto.getRandomValues(bytes);
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256);
  return 'mdc_' + Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
};

const copyText = (text, successMessage, toast) => {
  const fallback = () => {
    try {
      const area = document.createElement('textarea');
      area.value = text;
      area.setAttribute('readonly', '');
      area.style.position = 'fixed';
      area.style.top = '-1000px';
      area.style.opacity = '0';
      document.body.appendChild(area);
      area.select();
      const ok = document.execCommand('copy');
      area.remove();
      if (ok) toast(successMessage);
      else toast('复制失败，请手动选择复制', true);
    } catch (error) {
      toast('复制失败，请手动选择复制', true);
    }
  };
  if (navigator.clipboard && window.isSecureContext) {
    navigator.clipboard.writeText(text).then(
      () => toast(successMessage),
      fallback,
    );
    return;
  }
  fallback();
};

export async function mcpSettings({ heading, toast, markDirty, clearDirty, reload }) {
  const config = await api('/api/config/mcp');
  const enabledInitial = Boolean(config.enabled);
  const allowWriteInitial = Boolean(config.allow_write);
  const tokenInitial = config.token || '';
  const endpoint = location.origin + '/mcp';
  const initialStatus = statusState(enabledInitial, tokenInitial);
  const initialStatusClass = ['mcp-status-pill', initialStatus.className].filter(Boolean).join(' ');
  const initialModeClass = ['mcp-mode-pill', allowWriteInitial ? 'is-write' : ''].filter(Boolean).join(' ');
  return {
    html:
      heading('设置', '配置 MCP 接入，让 AI 通过 MCP 查询日志、诊断任务并修改刮削数据。') +
      `<div class="settings-layout mcp-settings">
      ${nav}
      <div class="panel mcp-hero-panel">
        <div class="mcp-hero">
          <div class="mcp-hero-main">
            <div class="mcp-hero-logo">MCP</div>
            <div class="mcp-hero-copy">
              <div class="mcp-title-row">
                <h2>MCP 服务</h2>
                <span class="${initialStatusClass}" id="mcp-status-pill" aria-live="polite"><i></i>${h(initialStatus.text)}</span>
                <span class="${initialModeClass}" id="mcp-mode-pill">${allowWriteInitial ? '可修改' : '只读'}</span>
              </div>
              <p>AI 客户端通过 Streamable HTTP 连接本机 mdc-go，查看日志、排查任务并修改刮削数据。</p>
            </div>
          </div>
          <div class="mcp-hero-endpoint">
            <span>服务端点 · 跟随当前访问地址</span>
            <div class="mcp-endpoint-box" id="mcp-endpoint-box">
              <code id="mcp-hero-endpoint">${h(endpoint)}</code>
              <button class="button small" type="button" id="mcp-endpoint-copy">复制</button>
            </div>
          </div>
        </div>
      </div>
      <form id="mcp-form" class="panel">
        <div class="download-section-title">
          <h2>服务设置</h2>
          <p>保存后立即生效，不需要重启程序；修改 Token 后已连接的客户端需要重新连接。</p>
        </div>
        <div class="field">
          <label class="field-label" for="mcp-enabled">
            启用 MCP 服务
            <small>关闭后 /mcp 不再接受客户端请求。</small>
          </label>
          <input id="mcp-enabled" class="switch" type="checkbox" ${enabledInitial ? 'checked' : ''} />
        </div>
        <div class="field">
          <label class="field-label" for="mcp-token">
            访问 Token
            <small>客户端请求头：<code>Authorization: Bearer &lt;token&gt;</code></small>
          </label>
          <div class="mcp-token-row">
            <input id="mcp-token" type="password" value="${h(tokenInitial)}" spellcheck="false" autocomplete="off" aria-label="访问 Token" />
            <button class="button small" type="button" id="mcp-token-toggle">显示</button>
            <button class="button small" type="button" id="mcp-token-generate">重新生成</button>
            <button class="button small" type="button" id="mcp-token-copy">复制</button>
          </div>
        </div>

        <div class="download-section-title">
          <h2>AI 权限</h2>
          <p>控制 AI 是否可以修改或删除配置、刮削数据和数据源。关闭时只开放只读工具。</p>
        </div>
        <div class="field">
          <label class="field-label" for="mcp-allow-write">
            允许 AI 修改和删除
            <small>关闭时 AI 只能使用只读工具；开启后无需重启服务。</small>
          </label>
          <input id="mcp-allow-write" class="switch" type="checkbox" ${allowWriteInitial ? 'checked' : ''} />
        </div>
        <div class="mcp-scope" id="mcp-scope">
          <div class="mcp-scope-label">开启后可用</div>
          <div class="mcp-scope-tags">
            <span>修改配置与刮削数据</span>
            <span>重试 / 停止 / 触发扫描</span>
            <span>批量删除记录与媒体文件</span>
            <span>安装 / 删除数据源插件</span>
            <span>修改数据源 Cookies</span>
            <span>测试数据源连接</span>
          </div>
        </div>

        <div class="download-section-title">
          <h2>客户端接入</h2>
          <p>将下面的配置粘贴到支持 Streamable HTTP 的 MCP 客户端中。</p>
        </div>
        <div class="mcp-snippet-wrap">
          <div class="mcp-snippet-head">
            <span>客户端配置示例</span>
            <button class="button small" type="button" id="mcp-snippet-copy">复制配置</button>
          </div>
          <pre class="mcp-code" id="mcp-snippet"></pre>
        </div>
        <div class="mcp-footnote">
          端点根据当前浏览器地址生成，Docker 部署时会使用宿主机的访问地址和端口。不同客户端的配置字段略有不同，填写 <code>url</code> 和 <code>Authorization</code> 请求头即可；复制按钮会复制包含实际 Token 的配置。
        </div>

        <div class="savebar">
          <span id="mcp-save-status">修改后请保存</span>
          <div>
            <button class="button" type="button" id="mcp-reset">撤销修改</button>
            <button class="button primary" type="submit">保存修改</button>
          </div>
        </div>
      </form>
    </div>`,
    bind() {
      const form = document.querySelector('#mcp-form');
      const enabled = document.querySelector('#mcp-enabled');
      const allowWrite = document.querySelector('#mcp-allow-write');
      const token = document.querySelector('#mcp-token');
      const tokenToggle = document.querySelector('#mcp-token-toggle');
      const statusPill = document.querySelector('#mcp-status-pill');
      const modePill = document.querySelector('#mcp-mode-pill');
      const endpointBox = document.querySelector('#mcp-endpoint-box');
      const snippet = document.querySelector('#mcp-snippet');
      const scope = document.querySelector('#mcp-scope');
      const saveStatus = document.querySelector('#mcp-save-status');
      let tokenVisible = false;

      const syncPreview = () => {
        const state = statusState(enabled.checked, token.value);
        statusPill.className = ('mcp-status-pill ' + state.className).trim();
        statusPill.innerHTML = '<i></i>' + h(state.text);
        modePill.textContent = allowWrite.checked ? '可修改' : '只读';
        modePill.classList.toggle('is-write', allowWrite.checked);
        endpointBox.classList.toggle('is-off', !enabled.checked);
        snippet.textContent = clientConfig(endpoint, token.value, tokenVisible);
        scope.classList.toggle('is-enabled', allowWrite.checked);
      };
      const markChanged = () => {
        syncPreview();
        markDirty();
        saveStatus.textContent = '有尚未保存的修改';
      };

      form.oninput = markChanged;
      form.onchange = markChanged;
      tokenToggle.onclick = () => {
        tokenVisible = !tokenVisible;
        token.type = tokenVisible ? 'text' : 'password';
        tokenToggle.textContent = tokenVisible ? '隐藏' : '显示';
        syncPreview();
      };
      document.querySelector('#mcp-token-generate').onclick = () => {
        token.value = randomToken();
        tokenVisible = true;
        token.type = 'text';
        tokenToggle.textContent = '隐藏';
        syncPreview();
        markDirty();
        saveStatus.textContent = '有尚未保存的修改';
        toast('已生成新的 Token，保存后生效');
      };
      document.querySelector('#mcp-token-copy').onclick = () => {
        if (!token.value) {
          toast('还没有 Token', true);
          return;
        }
        copyText(token.value, 'Token 已复制', toast);
      };
      document.querySelector('#mcp-endpoint-copy').onclick = () => copyText(endpoint, '服务端点已复制', toast);
      document.querySelector('#mcp-snippet-copy').onclick = () => copyText(clientConfig(endpoint, token.value, true), '客户端配置已复制', toast);
      document.querySelector('#mcp-reset').onclick = () => {
        clearDirty();
        reload();
        toast('已撤销未保存的修改');
      };
      form.onsubmit = async (event) => {
        event.preventDefault();
        const rawToken = token.value;
        if (rawToken && /\s/.test(rawToken)) {
          toast('Token 不能包含空格或换行', true);
          return;
        }
        const tokenValue = rawToken.trim();
        if (enabled.checked && !tokenValue) {
          toast('启用 MCP 前请先设置 Token', true);
          return;
        }
        if (tokenValue && (tokenValue.length < 16 || tokenValue.length > 512)) {
          toast('Token 长度须为 16～512 个字符，请重新生成', true);
          return;
        }
        try {
          await api('/api/config/mcp', {
            method: 'PUT',
            body: { enabled: enabled.checked, token: tokenValue, allow_write: allowWrite.checked },
          });
          token.value = tokenValue;
          syncPreview();
          clearDirty();
          saveStatus.textContent = 'MCP 设置已保存';
          toast('MCP 设置已保存');
        } catch (error) {
          toast(error.message, true);
        }
      };

      syncPreview();
    },
  };
}
