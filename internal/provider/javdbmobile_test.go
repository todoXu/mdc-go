package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	jdBlock1 = "5307070e02520e03530e530e04530200005355550052000f050402000453535753065350000e0300500703040e0e040404040502520706015407500e07045400"
	jdBlock2 = "396d6d6468386469396439646e39686a6a393f3f6a386a656f6e686a6e39393d396c393a6a64696a3a6d696e64646e6e6e6e6f68386d6c6b3e6d3a646d6e3e6a"
)

func jdSignV2(message string) string {
	b1, _ := hex.DecodeString(jdBlock1)
	b2, _ := hex.DecodeString(jdBlock2)
	inner := sha256.Sum256(append(append([]byte{}, b1...), []byte(message)...))
	outer := sha256.Sum256(append(append([]byte{}, b2...), inner[:]...))
	return hex.EncodeToString(outer[:])
}

func jdSHA(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func jdCheckSignature(t *testing.T, r *http.Request, secret, method, path string) {
	t.Helper()
	if r.Header.Get("X-JD-Device") != "zgderkluz0.TESTDEVICE" {
		t.Errorf("X-JD-Device 不对: %q", r.Header.Get("X-JD-Device"))
	}
	canonical := strings.Join([]string{"JD2", method, path, r.URL.RawQuery,
		jdSHA(""), r.Header.Get("X-JD-Ts"), r.Header.Get("X-JD-Nonce"), "zgderkluz0.TESTDEVICE"}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	if want := hex.EncodeToString(mac.Sum(nil)); r.Header.Get("X-JD-Sign") != want {
		t.Errorf("业务签名不对：%s", r.URL.Path)
	}
}

// 设备注册 + 搜索 + 详情：校验签名/鉴权头，并解析详情接口返回的全部字段。
func TestJavDbMobileRegisterAndSearch(t *testing.T) {
	deviceSecret := "s3cr3t"
	deviceID := "zgderkluz0.TESTDEVICE"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/devices":
			if r.Header.Get("X-JD-Key") != "zgderkluz0" {
				t.Errorf("设备注册缺少 X-JD-Key: %q", r.Header.Get("X-JD-Key"))
			}
			if r.Header.Get("X-JD-Sign") == "" || r.Header.Get("X-JD-Nonce") == "" || r.Header.Get("X-JD-Ts") == "" {
				t.Errorf("设备注册缺少签名头")
			}
			raw, _ := io.ReadAll(r.Body)
			canonical := strings.Join([]string{"JD2", "POST", "/api/v2/devices", "", jdSHA(string(raw)),
				r.Header.Get("X-JD-Ts"), r.Header.Get("X-JD-Nonce"), "zgderkluz0"}, "\n")
			if want := jdSignV2(canonical); r.Header.Get("X-JD-Sign") != want {
				t.Errorf("设备签名不对\n got=%s\nwant=%s", r.Header.Get("X-JD-Sign"), want)
			}
			fmt.Fprintf(w, `{"success":1,"data":{"device_id":%q,"device_secret":%q}}`, deviceID, deviceSecret)
		case "/api/v1/advanced_search":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("缺少登录 token 头: %q", r.Header.Get("Authorization"))
			}
			jdCheckSignature(t, r, deviceSecret, "GET", "/api/v1/advanced_search")
			w.Write([]byte(`{"success":1,"data":{"movies":[
				{"id":"9DWV8","number":"ABP-100","title":"テスト","origin_title":"テスト原題"}]}}`))
		case "/api/v4/movies/9DWV8":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("详情接口缺少登录 token 头: %q", r.Header.Get("Authorization"))
			}
			jdCheckSignature(t, r, deviceSecret, "GET", "/api/v4/movies/9DWV8")
			w.Write([]byte(`{"success":1,"data":{"movie":{
				"id":"9DWV8","number":"ABP-100","title":"テスト","origin_title":"テスト原題",
				"summary":"あらすじ","score":"4.22",
				"maker_name":"メーカー","publisher_name":"パブリッシャー","series_name":"シリーズ","director_name":null,
				"cover_url":"https://tp.mllsh.com/covers/9d/9DWV8.jpg",
				"release_date":"2014-02-11","duration":120,
				"preview_video_url":"https://example.test/preview.m3u8",
				"preview_images":[{"large_url":"https://tp.mllsh.com/samples/9d/9DWV8_l_1.jpg"}],
				"tags":[{"name":"タグ1"},{"name":"タグ2"}],
				"actors":[{"name":"女優","gender":0},{"name":"男優","gender":1}]}}}`))
		default:
			t.Errorf("未预期的请求: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()

	registry, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := registry.Get("javdbmobile")
	if err != nil {
		t.Fatal(err)
	}
	config := Config{BaseURL: upstream.URL, Options: map[string]any{"token": "test-token"}}
	meta, err := source.Fetch(context.Background(), config, "ABP-100")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Number != "ABP-100" || meta.Title != "テスト" || meta.OriginalTitle != "テスト原題" {
		t.Fatalf("元数据不对: %+v", meta)
	}
	if meta.Cover != "https://tp.mllsh.com/covers/9d/9DWV8.jpg" {
		t.Fatalf("封面不对: %s", meta.Cover)
	}
	if meta.Release != "2014-02-11" || meta.Runtime != "120" {
		t.Fatalf("发行日/时长不对: %+v", meta)
	}
	if meta.Outline != "あらすじ" || meta.Rating != "4.22" || meta.Studio != "メーカー" ||
		meta.Publisher != "パブリッシャー" || meta.Series != "シリーズ" || meta.Director != "" {
		t.Fatalf("详情字段不对: %+v", meta)
	}
	if meta.Trailer != "https://example.test/preview.m3u8" {
		t.Fatalf("预告片不对: %s", meta.Trailer)
	}
	if strings.Join(meta.Tags, ",") != "タグ1,タグ2" {
		t.Fatalf("标签不对: %v", meta.Tags)
	}
	if strings.Join(meta.Actors, ",") != "女優" {
		t.Fatalf("演员应只保留女演员: %v", meta.Actors)
	}
	if len(meta.MaleActors) != 0 {
		t.Fatalf("男演员不应返回: %v", meta.MaleActors)
	}
	if len(meta.Samples) != 1 {
		t.Fatalf("样张不对: %v", meta.Samples)
	}
}
