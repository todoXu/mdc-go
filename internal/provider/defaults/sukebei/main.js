// SUKEBEI.CV（sukebei.cv）是 Vite + React 的单页应用：页面 HTML 里没有任何作品数据，
// 全部走它自己的 JSON 接口 https://api.sukebei.cv，所以插件直接调接口而不是抓 HTML。
//   作品页  https://www.sukebei.cv/works/<id>   对应 GET /v1/ui/c/<id>
//   按番号  GET /v1/ui/c?code=ABP-100         返回 {count, items}，同一个番号可能有多个版本
//   搜索    GET /v1/ui/q?q=ABP-100&limit=24
// 两种用法：
//   - 登录（推荐）：在插件扩展配置里填 {"username":"...","password":"..."}，插件自动登录拿
//     fanza_sess Cookie，之后搜索不会被验证拦住，也不容易触发 IP 频控。
//   - 不登录：搜索接口返回 428 POW_REQUIRED 时，用 host.pow() 算完挑战再 POST 提交，和站点前端一致。
var DEFAULT_API = "https://api.sukebei.cv";
// 登录后拿到、或过验证后服务端下发的 Cookie，本次调用内的后续请求都带上。
var sessionCookie = "";
var loggedIn = false;

function fail(code, message) { throw {code: code, message: message}; }
function api() {
  var value = String((config && config.BaseURL) || manifest.BaseURL || DEFAULT_API).replace(/\/+$/, "");
  // 用户可能把站点地址填成 www.sukebei.cv，接口不在那个主机上，这里纠正一下。
  return value.replace(/^https?:\/\/(www\.)?sukebei\.cv$/i, DEFAULT_API);
}
function options() { return (config && config.Options) || {}; }
function credentials() {
  var value = options();
  var username = String(value.username || "").trim();
  var password = String(value.password || "");
  return username && password ? {username: username, password: password} : null;
}
function configuredCookie() {
  var parts = [];
  var fromConfig = String((config && config.Cookies) || "").trim();
  if (fromConfig) parts.push(fromConfig);
  var fromOptions = String(options().cookie || "").trim();
  if (fromOptions && fromOptions !== fromConfig) parts.push(fromOptions);
  return parts.join("; ");
}
function cookieHeader() {
  var parts = [];
  var configured = configuredCookie();
  if (configured) parts.push(configured);
  if (sessionCookie) parts.push(sessionCookie);
  return parts.join("; ");
}
function cookieHint() {
  return "可以在插件扩展配置里填 {\"username\":\"账号\",\"password\":\"密码\"} 让插件自动登录，或把浏览器里 api.sukebei.cv 的 Cookie 填到数据源配置";
}
function buildURL(path, query) {
  var url = api() + path, parts = [];
  if (query) {
    for (var key in query) {
      var value = query[key];
      if (value === undefined || value === null || value === "") continue;
      parts.push(encodeURIComponent(key) + "=" + encodeURIComponent(String(value)));
    }
    if (parts.length) url += "?" + parts.join("&");
  }
  return url;
}
// 只发请求，不做状态判断；opts 里可以带 method/body/headers。
function call(path, query, opts) {
  var request = {accept_language: "zh-CN,zh;q=0.9,ja;q=0.8", headers: {accept: "application/json"}};
  if (opts) for (var key in opts) request[key] = opts[key];
  var cookie = cookieHeader();
  if (cookie) request.cookie = cookie;
  return host.request(buildURL(path, query), request);
}
function codeOf(page) {
  try {
    var payload = JSON.parse(page.body || "");
    return payload ? String(payload.code || "") : "";
  } catch (e) {
    return "";
  }
}
function messageOf(page) {
  try {
    var payload = JSON.parse(page.body || "");
    return payload ? String(payload.error || payload.message || "") : "";
  } catch (e) {
    return "";
  }
}
function keepCookies(page) {
  var cookies = page.set_cookie || [], kept = [];
  for (var i = 0; i < cookies.length; i++) {
    var pair = String(cookies[i]).split(";")[0].trim();
    if (pair && pair.indexOf("=") > 0) kept.push(pair);
  }
  if (kept.length) sessionCookie = kept.join("; ");
  return kept.length > 0;
}
// 用账号密码登录，拿 fanza_sess Cookie。
function login() {
  var creds = credentials();
  if (!creds) return false;
  var page = call("/v1/auth/login", null, {
    method: "POST",
    headers: {accept: "application/json", "content-type": "application/json"},
    body: JSON.stringify(creds)
  });
  if (page.status === 400 || page.status === 401) {
    fail("login_failed", "登录失败：账号或密码不正确，请检查插件扩展配置里的 username/password");
  }
  if (page.status !== 200) {
    fail("login_failed", "登录失败（HTTP " + page.status + "）：" + (messageOf(page) || "站点没有返回正常结果"));
  }
  if (!keepCookies(page)) fail("login_failed", "登录成功但站点没有下发 Cookie，无法保持登录状态");
  loggedIn = true;
  return true;
}
// 有账号就登录；已经给了 Cookie 的先直接用，失效后再登录。
function ensureLogin() {
  if (loggedIn || !credentials()) return;
  if (configuredCookie()) return;
  login();
}
// 挑战：GET tick/a 拿 salt/bits，host.pow() 求 nonce，POST tick/b 提交。
function solveChallenge() {
  var page = call("/v1/ui/tick/a", null, null);
  if (page.status !== 200) {
    fail("verification_blocked", "站点拒绝发放验证挑战，通常是当前 IP 请求太频繁。请稍后再试；" + cookieHint());
  }
  var data;
  try {
    data = JSON.parse(page.body);
  } catch (e) {
    fail("verification_failed", "验证挑战不是 JSON，站点结构可能变了");
  }
  var salt = String(data.salt || "");
  var bits = Number(data.bits || 0);
  if (!salt || !(bits > 0 && bits <= 32)) fail("verification_failed", "验证挑战缺少 salt/bits");
  var nonce = host.pow(salt, bits);
  var verify = call("/v1/ui/tick/b", null, {
    method: "POST",
    headers: {accept: "application/json", "content-type": "application/json"},
    body: JSON.stringify({challenge: data.challenge, salt: data.salt, bits: data.bits, exp: data.exp, sig: data.sig, nonce: nonce})
  });
  if (verify.status !== 200) {
    fail("verification_failed", "验证提交失败（HTTP " + verify.status + "）：" + (messageOf(verify) || "站点没有通过验证"));
  }
  keepCookies(verify);
}
// 带自动处理的请求：401 先登录、428 先过验证，然后重试一次。
function requestJSON(path, query) {
  var page = call(path, query, null);
  if (page.status === 401 && credentials() && !loggedIn) {
    login();
    page = call(path, query, null);
  } else if (page.status === 428 || codeOf(page) === "POW_REQUIRED") {
    solveChallenge();
    page = call(path, query, null);
  }
  check(page);
  try {
    return JSON.parse(page.body);
  } catch (e) {
    fail("parse_error", "数据源返回的不是 JSON；通常是接口地址变了");
  }
}
function check(page) {
  if (page.status === 200) return;
  var code = codeOf(page), message = messageOf(page);
  if (code === "POW_REQUIRED" || page.status === 428) {
    fail("verification_required", "站点要求完成验证，插件没能通过。" + cookieHint());
  }
  if (code === "IP_LOGIN_REQUIRED" || code === "LOGIN_REQUIRED" || page.status === 401) {
    fail("login_required", (message || "当前网络请求较频繁，站点要求登录后继续访问") + "。" + cookieHint());
  }
  if (page.status === 403) fail("blocked", "站点拒绝访问（IP 可能被限制）：" + (message || "HTTP 403"));
  if (page.status === 404) fail("not_found", "数据源没有收录这个番号");
  if (page.status === 429) fail("rate_limited", "站点限流，请在数据源配置里把「请求冷却」调大一些");
  fail("upstream_error", "数据源返回 HTTP " + page.status + (message ? "：" + message : ""));
}
// 番号统一成 ABP-100 这种形式；FC2 保留 FC2-PPV-xxxxxx。
function normalizeCode(input) {
  var value = String(input || "").trim().toUpperCase().replace(/[_\s]+/g, "-");
  var normalized = host.normalize(value);
  return normalized || value;
}
function workIDFromURL(input) {
  var match = String(input || "").match(/\/works\/(\d+)(?:[/?#]|$)/i);
  return match ? match[1] : "";
}
function locate(input) {
  var text = String(input || "").trim();
  if (/^https?:\/\//i.test(text)) {
    var id = workIDFromURL(text);
    if (!id) fail("invalid_number", "作品链接必须指向 sukebei 的 /works/<id> 页面");
    return {id: id, code: ""};
  }
  var code = normalizeCode(text);
  if (!code) fail("invalid_number", "请输入番号或 sukebei 作品链接");
  return {id: "", code: code};
}
// 作品对象可能在顶层，也可能包在 items/work/data 里，统一取出来。
function workObject(data) {
  if (!data) return null;
  var items = listItems(data);
  if (items.length) return items[0];
  if (data.work) return data.work;
  if (data.data) return data.data;
  return data;
}
function listItems(data) {
  if (!data) return [];
  if (Array.isArray(data)) return data;
  return data.items || data.data || [];
}
// 精确匹配；同一番号的多个版本取发行日期最新的（digital / mono 常成对出现）。
function exactItem(items, code) {
  var best = null;
  for (var i = 0; i < items.length; i++) {
    var item = items[i];
    if (!item || !item.id) continue;
    if (normalizeCode(item.code) !== code) continue;
    if (!best || String(item.release_date || "") > String(best.release_date || "")) best = item;
  }
  return best;
}
function squeeze(value) { return String(value || "").toUpperCase().replace(/[^A-Z0-9]/g, ""); }
// 站点的番号偶尔带多余前缀（例如 IPZZ-034 被登记成 9IPZZ-034），给这类情况留一点余量。
function similarItem(items, code) {
  var wanted = squeeze(code);
  for (var i = 0; i < items.length; i++) {
    var item = items[i];
    if (!item || !item.id) continue;
    var got = squeeze(item.code);
    if (!got || Math.abs(got.length - wanted.length) > 2) continue;
    if (got === wanted || got.indexOf(wanted) >= 0 || wanted.indexOf(got) >= 0) return item;
  }
  return null;
}
// 拉详情；列表项里的 actresses 有时比详情更全，顺手带上给 buildContext 兜底。
function detailOf(item) {
  if (!item || !item.id) return null;
  var page = workObject(requestJSON("/v1/ui/c/" + encodeURIComponent(item.id)));
  if (page && item.actresses && item.actresses.length) page.list_actresses = item.actresses;
  return page;
}
function findByCode(code) {
  var items = listItems(requestJSON("/v1/ui/c", {code: code}));
  // 按番号查询接口只会返回相关结果，优先精确匹配，其次接受它给出的第一条。
  var best = exactItem(items, code) || items[0] || null;
  if (best && best.id) return detailOf(best);
  items = listItems(requestJSON("/v1/ui/q", {q: code, limit: 24, page: 1}));
  best = exactItem(items, code) || similarItem(items, code);
  if (best && best.id) return detailOf(best);
  fail("not_found", "数据源没有收录这个番号");
}
// 封面是 DMM 的封套 pl.jpg，竖版海报在 pics_dig 下；和 avbase 插件同一套规则。
function posterFromCover(address) {
  var match = String(address || "").match(/^https?:\/\/(?:pics\.dmm\.co\.jp|awsimgsrc\.dmm\.(?:co\.jp|com))\/(.+)pl\.jpg(?:[?#].*)?$/i);
  if (!match) return "";
  var path = match[1].replace(/^pics_dig\//i, "").replace(/^mono\/movie\/adult\//i, "mono/movie/");
  if (/^dig\//i.test(path)) return "https://awsimgsrc.dmm.co.jp/" + path + "ps.jpg";
  return "https://awsimgsrc.dmm.co.jp/pics_dig/" + path + "ps.jpg";
}
function list(page, key, field) {
  var entities = page.entities || {}, items = entities[key] || [], output = [];
  for (var i = 0; i < items.length; i++) {
    var value = String(items[i][field] || items[i].name_ja || "").trim();
    if (value && output.indexOf(value) < 0) output.push(value);
  }
  return output;
}
function firstName(page, key) {
  return list(page, key, "name_ja")[0] || "";
}
// 「朝日奈るみな（芽森しずく）」这类带别名的写法，取括号前的名字，避免文件夹名过长。
function actorName(name) {
  var value = String(name || "").trim();
  var match = value.match(/^(.+?)[（(][^）)]*[）)]$/);
  return match ? match[1].trim() : value;
}
function buildContext(page, code) {
  var number = String(page.code || code || "").trim().toUpperCase();
  var title = String(page.title || "").trim();
  if (!number) fail("parse_error", "接口没有返回番号");
  if (!title) fail("parse_error", "接口没有返回标题");
  var actors = list(page, "actress", "name_ja");
  if (!actors.length && page.list_actresses) {
    for (var i = 0; i < page.list_actresses.length; i++) {
      var name = String(page.list_actresses[i].name || "").trim();
      if (name && actors.indexOf(name) < 0) actors.push(name);
    }
  }
  actors = actors.map(actorName);
  var tags = list(page, "genre", "name_zh");
  if (!tags.length) tags = list(page, "genre", "name_ja");
  var seconds = Number(page.duration_sec || 0);
  var rating = page.comment_stats && Number(page.comment_stats.avg_rating || 0);
  var cover = String(page.cover_url || "");
  return {
    provider: manifest.ID,
    source_url: "https://www.sukebei.cv/works/" + (page.id || ""),
    number: number,
    publish_number: String(page.main_cid || ""),
    title: title,
    original_title: title,
    cover: cover,
    poster: posterFromCover(cover),
    release: String(page.release_date || ""),
    runtime: seconds > 0 ? String(Math.round(seconds / 60)) : "",
    director: firstName(page, "director"),
    studio: firstName(page, "maker"),
    publisher: firstName(page, "label"),
    series: firstName(page, "series"),
    actors: actors,
    tags: tags,
    samples: (page.sample_images || []).slice(0, 10),
    outline: String(page.description || ""),
    rating: rating > 0 ? String(rating) : ""
  };
}
var plugin = {
  test: function() {
    // 配了账号就顺手验证登录，再确认接口能正常返回结果。
    ensureLogin();
    var data = requestJSON("/v1/ui/q", {q: "ABP-100", limit: 1, page: 1});
    if (!data || (data.items || []).length === 0) fail("unexpected_page", "接口没有返回搜索结果，请检查接口地址");
    return true;
  },
  fetch: function(input) {
    ensureLogin();
    var work = locate(input);
    var page;
    if (work.id) {
      page = workObject(requestJSON("/v1/ui/c/" + encodeURIComponent(work.id)));
    } else {
      page = findByCode(work.code);
    }
    if (!page || !page.id) fail("parse_error", "接口没有返回作品详情，站点结构可能变了");
    return buildContext(page, work.code);
  },
  image: function(address, referer) {
    var page = host.request(address, {binary: true, referer: referer});
    if (page.status !== 200) fail("image_upstream", "图床拒绝访问或图片不存在（HTTP " + page.status + "）");
    return {body_base64: page.body_base64, content_type: page.content_type};
  }
};