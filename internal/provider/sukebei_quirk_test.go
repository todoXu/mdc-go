package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 站点里有番号被登记成带前缀的形式（IPZZ-034 -> 9IPZZ-034），按番号查询仍要能命中。
func TestSukebeiAcceptsCatalogCodeQuirk(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/login":
			w.Header().Set("Set-Cookie", "fanza_sess=token; Path=/; HttpOnly")
			w.Write([]byte(`{"user":{"id":1}}`))
		case "/v1/ui/c":
			w.Write([]byte(`{"count":1,"items":[{"id":336689,"code":"9IPZZ-034","title":"BEAUTY VENUS VIII","release_date":"2023-05-05","main_cid":"ipzz00034"}]}`))
		case "/v1/ui/c/336689":
			w.Write([]byte(`{"id":336689,"code":"9IPZZ-034","title":"BEAUTY VENUS VIII","release_date":"2023-05-05","main_cid":"ipzz00034","duration_sec":10800,"cover_url":"https://pics.dmm.co.jp/digital/video/ipzz00034/ipzz00034pl.jpg","entities":{"actress":[{"name_ja":"伊藤舞雪"}]}}`))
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
	meta, err := source.Fetch(context.Background(), config, "IPZZ-034")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Title != "BEAUTY VENUS VIII" || meta.Number != "9IPZZ-034" || len(meta.Actors) != 1 {
		t.Fatalf("带前缀的番号没有命中：%+v", meta)
	}
}

// 详情里没有 actress 时，用列表项里的演员兜底（素人作品常见）。
func TestSukebeiActressFallbackFromList(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/login":
			w.Header().Set("Set-Cookie", "fanza_sess=token; Path=/; HttpOnly")
			w.Write([]byte(`{"user":{"id":1}}`))
		case "/v1/ui/c":
			w.Write([]byte(`{"count":1,"items":[{"id":1623473,"code":"PIYO-244","title":"example","release_date":"2026-12-13","actresses":[{"id":1,"name":"示例演员"}]}]}`))
		case "/v1/ui/c/1623473":
			w.Write([]byte(`{"id":1623473,"code":"PIYO-244","title":"example","release_date":"2026-12-13","entities":{"genre":[{"name_zh":"美少女"}]}}`))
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
	meta, err := source.Fetch(context.Background(), config, "PIYO-244")
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.Actors) != 1 || meta.Actors[0] != "示例演员" {
		t.Fatalf("没有用列表项兜底演员：%v", meta.Actors)
	}
}
