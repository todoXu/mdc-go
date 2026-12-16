// JAVDB 移动端（App）接口，对应 https://jdforrepam.com/api/v1。
// 与网页端/旧 javdbui 的接口不同：App 用「设备签名 + 登录 JWT」双鉴权。
//   - 设备：POST /api/v2/devices，用内嵌 key（zgderkluz0）算出的签名注册，拿回 device_id/device_secret；
//   - 之后每个请求带 X-JD-Device / X-JD-Ts / X-JD-Nonce / X-JD-Sign，
//     Sign = HMAC-SHA256(device_secret, canonical)；
//   - 搜番号、取演员还需要登录态：Authorization: Bearer <token>。
// 登录接口每次都要图形验证码：配置里写 username/password 后，由配置页「账号登录」拿验证码并提交，
// 登录成功后 token 会保存到 options.token，下次直接复用；也可以只填 token 跳过登录。
// 封面图床 tp.mllsh.com 是公开的，内容是「首字节异或」得到的 JPEG，下载后解一下即可。
var DEFAULT_API = "https://jdforrepam.com";
var API_KEY = "zgderkluz0";
var SIGN_BLOCK1_HEX = "5307070e02520e03530e530e04530200005355550052000f050402000453535753065350000e0300500703040e0e040404040502520706015407500e07045400";
var SIGN_BLOCK2_HEX = "396d6d6468386469396439646e39686a6a393f3f6a386a656f6e686a6e39393d396c393a6a64696a3a6d696e64646e6e6e6e6f68386d6c6b3e6d3a646d6e3e6a";

var SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
]);
var SHA256_INIT = new Uint32Array([
  0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19
]);
var B64CHARS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
var NONCE_CHARS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";

function api() { return String((config && config.BaseURL) || manifest.BaseURL || DEFAULT_API).replace(/\/+$/, ""); }
function options() { return (config && config.Options) || {}; }
function token() { var v = options().token; return typeof v === "string" ? v.trim() : ""; }
function fail(code, message) { throw {code: code, message: message}; }

// ---------- 编码工具 ----------
function utf8Bytes(text) {
  var encoded = encodeURIComponent(String(text)), out = [];
  for (var i = 0; i < encoded.length; i++) {
    if (encoded.charAt(i) === "%") {
      out.push(parseInt(encoded.substr(i + 1, 2), 16));
      i += 2;
    } else {
      out.push(encoded.charCodeAt(i));
    }
  }
  return out;
}
function hexToBytes(hex) {
  var out = [];
  for (var i = 0; i < hex.length; i += 2) out.push(parseInt(hex.substr(i, 2), 16));
  return out;
}
function bytesToHex(bytes) {
  var out = "";
  for (var i = 0; i < bytes.length; i++) out += (bytes[i] & 0xff).toString(16).padStart(2, "0");
  return out;
}
function base64ToBytes(text) {
  var clean = String(text || "").replace(/[^A-Za-z0-9+\/]/g, ""), out = [], buffer = 0, bits = 0;
  for (var i = 0; i < clean.length; i++) {
    buffer = (buffer << 6) | B64CHARS.indexOf(clean.charAt(i));
    bits += 6;
    if (bits >= 8) { bits -= 8; out.push((buffer >> bits) & 0xff); }
  }
  return out;
}
function bytesToBase64(bytes) {
  var out = "", buffer = 0, bits = 0;
  for (var i = 0; i < bytes.length; i++) {
    buffer = (buffer << 8) | bytes[i];
    bits += 8;
    while (bits >= 6) { bits -= 6; out += B64CHARS.charAt((buffer >> bits) & 0x3f); }
  }
  if (bits > 0) out += B64CHARS.charAt((buffer << (6 - bits)) & 0x3f);
  while (out.length % 4) out += "=";
  return out;
}
function concatBytes() {
  var total = 0, i;
  for (i = 0; i < arguments.length; i++) total += arguments[i].length;
  var out = new Uint8Array(total), offset = 0;
  for (i = 0; i < arguments.length; i++) { out.set(arguments[i], offset); offset += arguments[i].length; }
  return out;
}

function rotr(value, bits) { return ((value >>> bits) | (value << (32 - bits))) >>> 0; }
function sha256Bytes(data) {
  var bitLength = data.length * 8;
  var paddedLength = ((data.length + 9 + 63) >> 6) << 6;
  var padded = new Uint8Array(paddedLength);
  padded.set(data);
  padded[data.length] = 0x80;
  var view = new DataView(padded.buffer);
  view.setUint32(paddedLength - 8, Math.floor(bitLength / 0x100000000), false);
  view.setUint32(paddedLength - 4, bitLength >>> 0, false);
  var hash = new Uint32Array(SHA256_INIT);
  var words = new Uint32Array(64);
  for (var offset = 0; offset < paddedLength; offset += 64) {
    for (var i = 0; i < 16; i++) words[i] = view.getUint32(offset + i * 4, false);
    for (var j = 16; j < 64; j++) {
      var w15 = words[j - 15], w2 = words[j - 2];
      var s0 = (rotr(w15, 7) ^ rotr(w15, 18) ^ (w15 >>> 3)) >>> 0;
      var s1 = (rotr(w2, 17) ^ rotr(w2, 19) ^ (w2 >>> 10)) >>> 0;
      words[j] = (words[j - 16] + s0 + words[j - 7] + s1) >>> 0;
    }
    var a = hash[0], b = hash[1], c = hash[2], d = hash[3], e = hash[4], f = hash[5], g = hash[6], h = hash[7];
    for (var r = 0; r < 64; r++) {
      var S1 = (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) >>> 0;
      var ch = ((e & f) ^ (~e & g)) >>> 0;
      var temp1 = (h + S1 + ch + SHA256_K[r] + words[r]) >>> 0;
      var S0 = (rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) >>> 0;
      var maj = ((a & b) ^ (a & c) ^ (b & c)) >>> 0;
      var temp2 = (S0 + maj) >>> 0;
      h = g; g = f; f = e; e = (d + temp1) >>> 0;
      d = c; c = b; b = a; a = (temp1 + temp2) >>> 0;
    }
    hash[0] = (hash[0] + a) >>> 0; hash[1] = (hash[1] + b) >>> 0;
    hash[2] = (hash[2] + c) >>> 0; hash[3] = (hash[3] + d) >>> 0;
    hash[4] = (hash[4] + e) >>> 0; hash[5] = (hash[5] + f) >>> 0;
    hash[6] = (hash[6] + g) >>> 0; hash[7] = (hash[7] + h) >>> 0;
  }
  var out = new Uint8Array(32);
  var outView = new DataView(out.buffer);
  for (var k = 0; k < 8; k++) outView.setUint32(k * 4, hash[k], false);
  return out;
}
function sha256HexOf(text) { return bytesToHex(sha256Bytes(utf8Bytes(text))); }
function hmacSha256Hex(keyBytes, msgBytes) {
  var key = keyBytes.length > 64 ? sha256Bytes(keyBytes) : keyBytes;
  var innerPad = new Uint8Array(64), outerPad = new Uint8Array(64);
  for (var i = 0; i < 64; i++) {
    var b = i < key.length ? key[i] : 0;
    innerPad[i] = b ^ 0x36;
    outerPad[i] = b ^ 0x5c;
  }
  var inner = sha256Bytes(concatBytes(innerPad, msgBytes));
  return bytesToHex(sha256Bytes(concatBytes(outerPad, inner)));
}
function makeNonce() {
  var out = "";
  for (var i = 0; i < 24; i++) out += NONCE_CHARS.charAt(Math.floor(Math.random() * NONCE_CHARS.length));
  return out;
}

// ---------- 设备注册与签名 ----------
var deviceCreds = null;

function apiSignV2(message) {
  var inner = sha256Bytes(concatBytes(hexToBytes(SIGN_BLOCK1_HEX), utf8Bytes(message)));
  return bytesToHex(sha256Bytes(concatBytes(hexToBytes(SIGN_BLOCK2_HEX), inner)));
}

function parseJSON(page, what) {
  var payload = null;
  try { payload = JSON.parse(page.body || ""); } catch (e) { payload = null; }
  if (page.status !== 200) {
    if (payload && payload.message) fail("upstream_error", what + "失败：" + payload.message);
    fail("upstream_error", what + "失败：HTTP " + page.status);
  }
  if (!payload) fail("parse_error", what + "返回的不是 JSON，接口可能变了");
  return payload;
}

function registerDevice() {
  var body = JSON.stringify({platform: "android", app_version: "official", app_version_number: "1.9.44"});
  var ts = String(Math.floor(Date.now() / 1000));
  var nc = makeNonce();
  var canonical = ["JD2", "POST", "/api/v2/devices", "", sha256HexOf(body), ts, nc, API_KEY].join("\n");
  var sign = apiSignV2(canonical);
  var page = host.request(api() + "/api/v2/devices", {
    method: "POST",
    headers: {
      accept: "application/json",
      "content-type": "application/json",
      "x-jd-key": API_KEY,
      "x-jd-ts": ts,
      "x-jd-nonce": nc,
      "x-jd-sign": sign
    },
    body: body
  });
  var data = parseJSON(page, "设备注册");
  if (!data.success || !data.data || !data.data.device_id || !data.data.device_secret) {
    fail("device_register_failed", "设备注册失败：" + (data.message || data.action || "服务器没有返回 device_id/device_secret"));
  }
  return {device_id: data.data.device_id, device_secret: data.data.device_secret};
}

function device() {
  if (deviceCreds) return deviceCreds;
  var o = options();
  if (o.device_id && o.device_secret) {
    deviceCreds = {device_id: String(o.device_id), device_secret: String(o.device_secret)};
    return deviceCreds;
  }
  deviceCreds = registerDevice();
  return deviceCreds;
}

function apiSend(method, path, query, body, useToken) {
  var creds = device();
  var ts = String(Math.floor(Date.now() / 1000));
  var nc = makeNonce();
  var bodyHash = sha256HexOf(body || "");
  var canonical = ["JD2", method, path, query || "", bodyHash, ts, nc, creds.device_id].join("\n");
  var sign = hmacSha256Hex(utf8Bytes(creds.device_secret), utf8Bytes(canonical));
  var headers = {
    accept: "application/json",
    "x-jd-device": creds.device_id,
    "x-jd-ts": ts,
    "x-jd-nonce": nc,
    "x-jd-sign": sign
  };
  if (useToken !== false) {
    var t = token();
    if (t) headers.authorization = "Bearer " + t;
  }
  var opts = {headers: headers, method: method};
  if (body) { headers["content-type"] = "application/json"; opts.body = body; }
  var url = api() + path + (query ? "?" + query : "");
  return parseJSON(host.request(url, opts), "接口请求");
}

function apiRequest(method, path, query, body) {
  var data = apiSend(method, path, query, body);
  if (data && data.success === 0) {
    if (data.action === "JWTVerificationError") {
      fail("login_required", "需要登录：请点击「账号登录」输入图形验证码（或在扩展配置里填写 token）");
    }
    if (data.action === "InvalidSignature" || data.action === "DeviceExpired") {
      fail("device_expired", "设备签名失效：" + (data.message || data.action));
    }
    fail("upstream_error", (data.message || data.action || "接口返回错误"));
  }
  return data;
}

function fetchCaptcha() {
  var data = apiSend("POST", "/api/v1/auth/captcha", "", "", false);
  var d = (data && data.data) || {};
  if (!d.captcha_key || !d.image) fail("upstream_error", "获取图形验证码失败：" + ((data && (data.message || data.action)) || "服务器没有返回验证码"));
  return {key: d.captcha_key, image: "data:image/gif;base64," + d.image};
}

function joinCaptcha(message) {
  var creds = device();
  var c = fetchCaptcha();
  return {
    captcha_required: true,
    captcha_key: c.key,
    captcha_image: c.image,
    message: message || "请输入图中字母（不区分大小写）",
    // 第一次获取验证码时自动注册的设备，随后端一起保存，避免每次刷新验证码都重新注册。
    device_id: creds.device_id,
    device_secret: creds.device_secret
  };
}

function submitLogin(captchaKey, captcha) {
  var o = options();
  var creds = device();
  var body = JSON.stringify({
    username: String(o.username || "").trim(),
    password: String(o.password || ""),
    captcha_key: String(captchaKey || ""),
    captcha: String(captcha || "").trim().toUpperCase(),
    device_uuid: String(o.device_uuid || "74f4f978-495d-5269-b10c-4b144187536e"),
    device_name: String(o.device_name || "rubens"),
    device_model: String(o.device_model || "Redmi/22041211A"),
    platform: "android",
    system_version: String(o.system_version || "15"),
    app_channel: "official",
    app_version: "official",
    app_version_number: "1.9.44"
  });
  var data = apiSend("POST", "/api/v1/sessions", "", body, false);
  if (data && data.success) {
    if (!data.data || !data.data.token) fail("upstream_error", "登录成功但没有返回 token");
    return {token: data.data.token, device_id: creds.device_id, device_secret: creds.device_secret};
  }
  if (data && data.action === "InvalidCaptcha") return joinCaptcha("验证码错误，请重新输入");
  if (data && (data.action === "InvalidSignature" || data.action === "DeviceExpired")) {
    fail("device_expired", "设备签名失效：" + (data.message || data.action));
  }
  fail("upstream_error", (data && (data.message || data.action)) || "账号登录失败");
}

function locate(input) {
  var text = String(input || "").trim();
  if (/^https?:\/\//i.test(text)) {
    fail("invalid_number", "请输入番号（暂不支持作品链接）");
  }
  var normalized = host.normalize(text);
  if (!normalized) fail("invalid_number", "番号格式无效");
  return normalized;
}

function searchMovie(number) {
  var query = "q=" + encodeURIComponent(number) + "&page=1&limit=10";
  var data = apiRequest("GET", "/api/v1/advanced_search", query, "");
  var movies = (data.data && data.data.movies) || [];
  for (var i = 0; i < movies.length; i++) {
    if (host.normalize(movies[i].number) === number) return movies[i];
  }
  return null;
}

function text(value) { return value === undefined || value === null ? "" : String(value).trim(); }

function names(items) {
  var out = [];
  for (var i = 0; i < (items || []).length; i++) {
    var name = text(items[i] && items[i].name);
    if (name && out.indexOf(name) < 0) out.push(name);
  }
  return out;
}

// 图片数据是首字节异或的 JPEG（图床 tp.mllsh.com），解一下。
function isImage(bytes) {
  return bytes.length > 3 && (
    (bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) ||
    (bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47));
}
function decodeImage(bytes) {
  if (!bytes || !bytes.length) return null;
  if (isImage(bytes)) return bytes;
  var key = bytes[0], out = [];
  for (var i = 1; i < bytes.length; i++) out.push(bytes[i] ^ key);
  return isImage(out) ? out : null;
}

var plugin = {
  login: function(captchaKey, captcha) {
    var o = options();
    if (!String(o.username || "").trim() || !String(o.password || "")) {
      fail("invalid_config", "请先在扩展配置里填写 username 和 password，保存后再点击「账号登录」");
    }
    var key = String(captchaKey || "").trim(), code = String(captcha || "").trim();
    if (!key || !code) return joinCaptcha("请输入图中字母（不区分大小写）");
    return submitLogin(key, code);
  },
  test: function() {
    if (!token()) fail("login_required", "请先点击「账号登录」输入图形验证码（或在扩展配置里填写 token）");
    var data = apiRequest("GET", "/api/v1/advanced_search", "q=ABP-100&page=1&limit=1", "");
    if (!data.data || !data.data.movies || !data.data.movies.length) {
      fail("unexpected_page", "搜索没有结果，请检查 token 是否有效");
    }
    return true;
  },
  fetch: function(input) {
    var number = locate(input);
    var found = searchMovie(number);
    if (!found) fail("not_found", "数据源没有收录这个番号");
    // 搜索接口只返回基础字段；/api/v4/movies/<id> 才有评分、制作商、系列、演员、标签和简介。
    var detail = apiRequest("GET", "/api/v4/movies/" + encodeURIComponent(found.id), "", "");
    var movie = (detail && detail.data && detail.data.movie) || found;

    // 演员只取女演员（gender=1 是男演员），男演员字段不返回。
    var actors = [], cast = movie.actors || [];
    for (var c = 0; c < cast.length; c++) {
      if (!cast[c] || cast[c].gender === 1) continue;
      var actorName = text(cast[c].name);
      if (actorName && actors.indexOf(actorName) < 0) actors.push(actorName);
    }

    var samples = [], previews = movie.preview_images || [];
    for (var i = 0; i < previews.length && samples.length < 10; i++) {
      var url = text(previews[i] && (previews[i].large_url || previews[i].thumb_url));
      if (url && samples.indexOf(url) < 0) samples.push(url);
    }
    var cover = text(movie.cover_url) || text(movie.thumb_url) || text(found.cover_url) || text(found.thumb_url);
    return {
      provider: manifest.ID,
      source_url: "https://javdb.com/v/" + (movie.id || found.id),
      number: host.normalize(text(movie.number)) || number,
      title: text(movie.title) || text(found.title) || number,
      original_title: text(movie.origin_title) || text(movie.title) || number,
      outline: text(movie.summary),
      rating: text(movie.score),
      director: text(movie.director_name),
      studio: text(movie.maker_name),
      publisher: text(movie.publisher_name),
      series: text(movie.series_name),
      cover: cover,
      poster: cover,
      release: text(movie.release_date).replace(/\//g, "-"),
      runtime: text(movie.duration).replace(/\D+/g, ""),
      actors: actors,
      tags: names(movie.tags),
      samples: samples,
      trailer: text(movie.preview_video_url)
    };
  },
  image: function(address, referer) {
    var page = host.request(address, {binary: true, referer: referer});
    if (page.status !== 200) fail("image_upstream", "图床拒绝访问或图片不存在（HTTP " + page.status + "）");
    var bytes = base64ToBytes(page.body_base64);
    var decoded = decodeImage(bytes);
    if (!decoded) fail("invalid_image", "图床返回的数据无法识别为图片");
    return {body_base64: bytesToBase64(decoded), content_type: "image/jpeg"};
  }
};