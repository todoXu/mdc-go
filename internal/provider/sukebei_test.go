package provider

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// 同一个番号有两个版本，插件要取发行日期最新的那个（46008 / mono）。
const sukebeiSearchFixture = `{
  "count": 2,
  "items": [
    {"id": 20392, "code": "ABP-100", "content_class": "av", "title": "old digital edition", "release_date": "2014-02-11", "main_cid": "118abp00100", "main_svc": "digital"},
    {"id": 46008, "code": "ABP-100", "content_class": "av", "title": "絶対的美少女は、僕のペット。 芽森しずく （DOD）", "release_date": "2017-11-14", "main_cid": "118abp100dod", "main_svc": "mono"}
  ]
}`

const sukebeiWorkFixture = `{
  "id": 46008,
  "code": "ABP-100",
  "title": "絶対的美少女は、僕のペット。 芽森しずく （DOD）",
  "release_date": "2017-11-14",
  "duration_sec": 7200,
  "main_cid": "118abp100dod",
  "cover_url": "https://pics.dmm.co.jp/mono/movie/adult/118abp100dod/118abp100dodpl.jpg",
  "sample_images": ["https://pics.dmm.co.jp/digital/video/118abp00100/118abp00100-1.jpg"],
  "comment_stats": {"count": 0, "avg_rating": 0},
  "entities": {
    "actress": [{"kind": "actress", "id": 1, "name_ja": "朝日奈るみな（芽森しずく）"}],
    "director": [{"kind": "director", "id": 2, "name_ja": "Example Director"}],
    "genre": [{"kind": "genre", "id": 3, "name_ja": "美少女", "name_zh": "美少女"}],
    "maker": [{"kind": "maker", "id": 4, "name_ja": "プレステージ"}],
    "label": [{"kind": "label", "id": 5, "name_ja": "ABSOLUTELY PERFECT"}],
    "series": [{"kind": "series", "id": 6, "name_ja": "絶対的美少女は、僕のペット。"}]
  }
}`

// powSatisfied 按站点规则校验：sha256(salt+":"+nonce) 前 bits 位为 0。
func powSatisfied(salt string, bits, nonce int) bool {
	sum := sha256.Sum256([]byte(salt + ":" + strconv.Itoa(nonce)))
	head := binary.BigEndian.Uint32(sum[:4])
	return head < uint32(1)<<(32-bits)
}

func TestSolveProofOfWork(t *testing.T) {
	salt, bits := "a618e23b0a9091bd", 12
	nonce := solveProofOfWork(salt, bits)
	if !powSatisfied(salt, bits, nonce) {
		t.Fatalf("nonce %d 不满足 %d 位的挑战", nonce, bits)
	}
	// 必须是能通过的最小 nonce，否则说明跳过了有效解。
	for i := 0; i < nonce; i++ {
		if powSatisfied(salt, bits, i) {
			t.Fatalf("存在更小的解 %d（返回了 %d）", i, nonce)
		}
	}
}

// 匿名时搜索接口返回 428，插件要自己走 tick/a -> pow -> tick/b，再带着拿到的 Cookie 重试。
func TestSukebeiSolvesChallengeBeforeSearch(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/v1/ui/tick/a":
			w.Write([]byte(`{"challenge":"abc","salt":"a618e23b0a9091bd","bits":10,"exp":1,"sig":"sig"}`))
		case "/v1/ui/tick/b":
			var body struct {
				Salt  string `json:"salt"`
				Bits  int    `json:"bits"`
				Nonce int    `json:"nonce"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("挑战请求不是 JSON：%v", err)
			}
			if !powSatisfied(body.Salt, body.Bits, body.Nonce) {
				t.Errorf("nonce %d 未通过 %d 位校验", body.Nonce, body.Bits)
			}
			w.Header().Set("Set-Cookie", "trusted=1; Path=/; HttpOnly")
			w.Write([]byte(`{"ok":true}`))
		case "/v1/ui/c":
			if r.URL.Query().Get("code") != "ABP-100" {
				t.Errorf("按番号查询参数不对：%s", r.URL.Query().Get("code"))
			}
			if !strings.Contains(r.Header.Get("Cookie"), "trusted=1") {
				w.WriteHeader(428)
				w.Write([]byte(`{"code":"POW_REQUIRED","error":"verification required"}`))
				return
			}
			w.Write([]byte(sukebeiSearchFixture))
		case "/v1/ui/c/46008":
			w.Write([]byte(sukebeiWorkFixture))
		default:
			t.Errorf("未预期的请求：%s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("sukebei")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := source.Fetch(context.Background(), Config{BaseURL: upstream.URL}, "ABP-100")
	if err != nil {
		t.Fatal(err)
	}
	// 两个版本里取发行日期最新的 46008。
	if meta.Number != "ABP-100" || meta.PublishNumber != "118abp100dod" {
		t.Fatalf("没有选中最新版本：%+v", meta)
	}
	if meta.Poster != "https://awsimgsrc.dmm.co.jp/pics_dig/mono/movie/118abp100dod/118abp100dodps.jpg" {
		t.Fatalf("海报地址不对：%s", meta.Poster)
	}
	if len(meta.Actors) != 1 || meta.Actors[0] != "朝日奈るみな" {
		t.Fatalf("演员没有去掉括号别名：%v", meta.Actors)
	}
	if meta.Studio != "プレステージ" || meta.Publisher != "ABSOLUTELY PERFECT" || meta.Runtime != "120" || meta.Release != "2017-11-14" {
		t.Fatalf("字段映射不对：%+v", meta)
	}
	want := []string{"GET /v1/ui/c?code=ABP-100", "GET /v1/ui/tick/a", "POST /v1/ui/tick/b", "GET /v1/ui/c?code=ABP-100", "GET /v1/ui/c/46008"}
	if len(paths) != len(want) {
		t.Fatalf("请求序列不对：%v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("第 %d 个请求是 %q，期望 %q（完整：%v）", i+1, paths[i], want[i], paths)
		}
	}
}

// 配了账号密码时，先用账号登录拿 Cookie，之后的查询都带登录态，不再触发验证。
func TestSukebeiLoginUsesSessionCookie(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/v1/auth/login":
			var body struct {
				Username string `json:"username"`
				Password string `json:"password"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("登录请求不是 JSON：%v", err)
			}
			if body.Username != "user" || body.Password != "secret" {
				t.Errorf("登录参数不对：%+v", body)
			}
			w.Header().Set("Set-Cookie", "fanza_sess=token; Path=/; HttpOnly")
			w.Write([]byte(`{"user":{"id":1}}`))
		case "/v1/ui/c":
			if !strings.Contains(r.Header.Get("Cookie"), "fanza_sess=token") {
				w.WriteHeader(401)
				w.Write([]byte(`{"code":"LOGIN_REQUIRED"}`))
				return
			}
			w.Write([]byte(sukebeiSearchFixture))
		case "/v1/ui/c/46008":
			w.Write([]byte(sukebeiWorkFixture))
		default:
			t.Errorf("未预期的请求：%s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("sukebei")
	if err != nil {
		t.Fatal(err)
	}
	config := Config{BaseURL: upstream.URL, Options: map[string]any{"username": "user", "password": "secret"}}
	meta, err := source.Fetch(context.Background(), config, "ABP-100")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Number != "ABP-100" {
		t.Fatalf("元数据不对：%+v", meta)
	}
	want := []string{"POST /v1/auth/login", "GET /v1/ui/c?code=ABP-100", "GET /v1/ui/c/46008"}
	if len(paths) != len(want) {
		t.Fatalf("请求序列不对：%v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("第 %d 个请求是 %q，期望 %q", i+1, paths[i], want[i])
		}
	}
}

func TestSukebeiLoginFailureMessage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"code":"LOGIN_REQUIRED","error":"invalid credentials"}`))
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("sukebei")
	if err != nil {
		t.Fatal(err)
	}
	config := Config{BaseURL: upstream.URL, Options: map[string]any{"username": "user", "password": "wrong"}}
	if _, err := source.Fetch(context.Background(), config, "ABP-100"); err == nil || !strings.Contains(err.Error(), "账号或密码") {
		t.Fatalf("登录失败提示不对：%v", err)
	}
}

// 作品链接直接走 /v1/ui/c/<id>，不需要登录也不需要过验证。
func TestSukebeiWorkURLSkipsChallenge(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.URL.Path != "/v1/ui/c/46008" {
			t.Errorf("未预期的请求：%s", r.URL.Path)
		}
		w.Write([]byte(sukebeiWorkFixture))
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("sukebei")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := source.Fetch(context.Background(), Config{BaseURL: upstream.URL}, "https://www.sukebei.cv/works/46008")
	if err != nil {
		t.Fatal(err)
	}
	if meta.SourceURL != "https://www.sukebei.cv/works/46008" || len(paths) != 1 {
		t.Fatalf("作品链接路径不对：%s %v", meta.SourceURL, paths)
	}
}

func TestSukebeiLoginRequiredMessage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"code":"IP_LOGIN_REQUIRED","error":"当前网络请求较频繁，请登录后继续访问"}`))
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("sukebei")
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Fetch(context.Background(), Config{BaseURL: upstream.URL}, "ABP-100")
	if err == nil {
		t.Fatal("没有返回错误")
	}
	if !strings.Contains(err.Error(), "username") {
		t.Fatalf("错误提示没有给出解决办法：%v", err)
	}
}
