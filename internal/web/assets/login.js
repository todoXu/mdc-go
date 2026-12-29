'use strict';

const brandCopy = {
  loading: {
    headline: '正在打开工作台',
    subtitle: '正在确认登录状态，请稍候',
  },
  unavailable: {
    headline: '暂时无法进入工作台',
    subtitle: '读取登录状态失败，请确认服务正在运行后重试',
  },
  setup: {
    headline: '开始之前，先创建管理员账户',
    subtitle:
      '这是本机唯一的管理员账户。创建完成后会直接进入工作台，原有的配置、插件和刮削数据都会保留',
  },
  login: {
    headline: '欢迎回来，继续整理你的媒体库',
    subtitle: '媒体刮削、整理与 Emby 刷新，都在一个本地工作台里完成',
  },
};

let statusLoading = false;

function setText(id, value) {
  const element = document.getElementById(id);
  if (element) element.textContent = value;
}

function showState(state) {
  const key = brandCopy[state] ? state : 'login';
  document.querySelectorAll('[data-state-card]').forEach(function (card) {
    card.hidden = card.getAttribute('data-state-card') !== key;
  });
  document.querySelectorAll('[data-state-card] .form-alert[id]').forEach(function (alert) {
    alert.hidden = true;
  });
  const copy = brandCopy[key];
  setText('brand-headline', copy.headline);
  setText('brand-subtitle', copy.subtitle);
  document.title = key === 'setup' ? '创建账户 · MDC Go' : '登录 · MDC Go';
  const activeCard = document.querySelector('[data-state-card="' + key + '"]');
  if (activeCard && (key === 'setup' || key === 'login')) {
    const firstInput = activeCard.querySelector('.form-field input');
    if (firstInput) firstInput.focus({ preventScroll: true });
  }
}

function setAlert(which, message) {
  const alert = document.getElementById(which + '-alert');
  const text = document.getElementById(which + '-alert-text');
  if (!alert || !text) return;
  text.textContent = message || '';
  alert.hidden = !message;
}

function showUnavailable(message) {
  showState('unavailable');
  setText('unavailable-message', message || '请稍后重试');
}

async function request(path, options) {
  const opts = options || {};
  const headers = { Accept: 'application/json' };
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  const response = await fetch(path, {
    method: opts.method || 'GET',
    headers,
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
    credentials: 'same-origin',
    cache: 'no-store',
  });
  let data = null;
  try {
    data = await response.json();
  } catch (error) {
    data = null;
  }
  return { response, data };
}

function clearFieldError(input) {
  const field = input.closest('.form-field');
  if (!field) return;
  field.classList.remove('has-error');
  const error = field.querySelector('.field-error');
  if (error) error.textContent = '';
  input.removeAttribute('aria-invalid');
}

function setFieldError(inputId, message) {
  const input = document.getElementById(inputId);
  if (!input) return null;
  const field = input.closest('.form-field');
  if (!field) return input;
  field.classList.add('has-error');
  const error = field.querySelector('.field-error');
  if (error) error.textContent = message;
  input.setAttribute('aria-invalid', 'true');
  return input;
}

function clearFormErrors(form) {
  form.querySelectorAll('.form-field').forEach(function (field) {
    field.classList.remove('has-error');
    const error = field.querySelector('.field-error');
    if (error) error.textContent = '';
    const input = field.querySelector('input');
    if (input) input.removeAttribute('aria-invalid');
  });
}

function setBusy(button, busy, label) {
  if (!button) return;
  if (busy) {
    button.dataset.idleHtml = button.innerHTML;
    button.textContent = label;
    button.disabled = true;
    button.setAttribute('aria-busy', 'true');
    return;
  }
  if (button.dataset.idleHtml) button.innerHTML = button.dataset.idleHtml;
  button.disabled = false;
  button.removeAttribute('aria-busy');
}

function characterKinds(value) {
  const kinds = { letter: false, digit: false, symbol: false };
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if ((code >= 65 && code <= 90) || (code >= 97 && code <= 122)) kinds.letter = true;
    else if (code >= 48 && code <= 57) kinds.digit = true;
    else kinds.symbol = true;
  }
  return kinds;
}

function updateStrength() {
  const input = document.getElementById('setup-password');
  const wrap = document.getElementById('setup-strength');
  const text = document.getElementById('setup-strength-text');
  if (!input || !wrap || !text) return;
  const value = input.value;
  if (!value) {
    wrap.setAttribute('data-score', '0');
    text.textContent = '至少 8 个字符';
    return;
  }
  const kinds = characterKinds(value);
  const variety = (kinds.letter ? 1 : 0) + (kinds.digit ? 1 : 0) + (kinds.symbol ? 1 : 0);
  if (value.length < 8) {
    wrap.setAttribute('data-score', '1');
    text.textContent = '太短，至少 8 个字符';
    return;
  }
  let score = 1;
  if (value.length >= 12) score += 1;
  if (kinds.letter && kinds.digit) score += 1;
  if (variety === 3) score += 1;
  if (score > 4) score = 4;
  wrap.setAttribute('data-score', String(score));
  text.textContent = score === 1 ? '较弱' : score === 2 ? '一般' : score === 3 ? '不错' : '很强';
}

async function loadAuthStatus() {
  if (statusLoading) return;
  statusLoading = true;
  showState('loading');
  try {
    const result = await request('/api/auth/status');
    if (!result.response.ok) {
      showUnavailable((result.data && result.data.message) || '读取登录状态失败');
      return;
    }
    const status = result.data || {};
    if (status.version) setText('login-version', 'v' + status.version);
    if (status.authenticated) {
      window.location.replace('/');
      return;
    }
    if (status.has_account) showState('login');
    else showState('setup');
  } catch (error) {
    showUnavailable('无法连接服务，请确认 mdc-go 正在运行');
  } finally {
    statusLoading = false;
  }
}

document.querySelectorAll('[data-reveal]').forEach(function (button) {
  button.addEventListener('click', function () {
    const input = document.getElementById(button.getAttribute('data-reveal'));
    if (!input) return;
    const revealing = input.type === 'password';
    input.type = revealing ? 'text' : 'password';
    button.textContent = revealing ? '隐藏' : '显示';
    button.setAttribute('aria-label', revealing ? '隐藏密码' : '显示密码');
  });
});

document.querySelectorAll('.form-field input').forEach(function (input) {
  input.addEventListener('input', function () {
    clearFieldError(input);
  });
});

const setupPassword = document.getElementById('setup-password');
if (setupPassword) setupPassword.addEventListener('input', updateStrength);

document.getElementById('setup-form').addEventListener('submit', async function (event) {
  event.preventDefault();
  const form = event.currentTarget;
  const button = form.querySelector('.submit-button');
  if (button.disabled) return;
  clearFormErrors(form);
  setAlert('setup', '');
  const username = document.getElementById('setup-username');
  const password = document.getElementById('setup-password');
  const confirm = document.getElementById('setup-confirm');
  const name = username.value.trim();
  let firstInvalid = null;
  if (!name) {
    setFieldError('setup-username', '请输入用户名');
    firstInvalid = firstInvalid || username;
  } else if (name.length > 32) {
    setFieldError('setup-username', '用户名不能超过 32 个字符');
    firstInvalid = firstInvalid || username;
  }
  if (password.value.length < 8) {
    setFieldError('setup-password', '密码至少需要 8 个字符');
    firstInvalid = firstInvalid || password;
  }
  if (!confirm.value) {
    setFieldError('setup-confirm', '请再次输入密码');
    firstInvalid = firstInvalid || confirm;
  } else if (confirm.value !== password.value) {
    setFieldError('setup-confirm', '两次输入的密码不一致');
    firstInvalid = firstInvalid || confirm;
  }
  if (firstInvalid) {
    firstInvalid.focus();
    return;
  }
  setBusy(button, true, '正在创建账户');
  try {
    const result = await request('/api/auth/setup', {
      method: 'POST',
      body: { username: name, password: password.value },
    });
    if (result.response.ok) {
      window.location.replace('/');
      return;
    }
    if (result.response.status === 409 && result.data && result.data.error === 'account_exists') {
      showState('login');
      setAlert('login', '管理员账户已存在，请直接登录');
      return;
    }
    setAlert('setup', (result.data && result.data.message) || '创建账户失败，请稍后重试');
  } catch (error) {
    setAlert('setup', '无法连接服务，请稍后重试');
  } finally {
    setBusy(button, false);
  }
});

document.getElementById('login-form').addEventListener('submit', async function (event) {
  event.preventDefault();
  const form = event.currentTarget;
  const button = form.querySelector('.submit-button');
  if (button.disabled) return;
  clearFormErrors(form);
  setAlert('login', '');
  const username = document.getElementById('login-username');
  const password = document.getElementById('login-password');
  let firstInvalid = null;
  if (!username.value.trim()) {
    setFieldError('login-username', '请输入用户名');
    firstInvalid = firstInvalid || username;
  }
  if (!password.value) {
    setFieldError('login-password', '请输入密码');
    firstInvalid = firstInvalid || password;
  }
  if (firstInvalid) {
    firstInvalid.focus();
    return;
  }
  const remember = document.getElementById('login-remember');
  setBusy(button, true, '正在登录');
  try {
    const result = await request('/api/auth/login', {
      method: 'POST',
      body: { username: username.value.trim(), password: password.value, remember: remember.checked },
    });
    if (result.response.ok) {
      window.location.replace('/');
      return;
    }
    if (result.data && result.data.error === 'setup_required') {
      await loadAuthStatus();
      return;
    }
    if (result.response.status === 401) {
      setAlert('login', (result.data && result.data.message) || '用户名或密码不正确，请重试');
      password.focus();
      password.select();
      return;
    }
    setAlert('login', (result.data && result.data.message) || '登录失败，请稍后重试');
  } catch (error) {
    setAlert('login', '无法连接服务，请稍后重试');
  } finally {
    setBusy(button, false);
  }
});

const retryButton = document.getElementById('retry-auth');
if (retryButton) retryButton.addEventListener('click', loadAuthStatus);

window.addEventListener('pageshow', function (event) {
  if (event.persisted) loadAuthStatus();
});

updateStrength();
loadAuthStatus();
