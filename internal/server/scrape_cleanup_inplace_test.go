package server

import (
	"os"
	"path/filepath"
	"testing"
)

// 原地整理时同一个文件夹里放着多个视频，重试其中一个不能删掉别人的 NFO 和图片。
func TestRemoveRetryProductsInPlaceKeepsOtherVideos(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "ABP-123.mp4")
	other := filepath.Join(dir, "ABP-124.mp4")
	base := filepath.Join(dir, "ABP-123")
	otherBase := filepath.Join(dir, "ABP-124")

	mine := []string{
		base + ".nfo", base + ".mdc.json",
		base + "-poster.jpg", base + "-poster.original.jpg",
		base + "-thumb.png", base + "-fanart.webp",
		base + "-extrafanart-001.jpg", base + "-extrafanart-012.webp",
		base + "-trailer.mp4",
	}
	keep := []string{
		video, other,
		base + ".srt", base + "-中文.ass",
		base + "-notes.txt", base + "-extrafanart-custom.jpg",
		// 同目录另一位视频的全部产物
		otherBase + ".nfo", otherBase + ".mdc.json",
		otherBase + "-poster.jpg", otherBase + "-thumb.jpg", otherBase + "-fanart.jpg",
		otherBase + "-extrafanart-001.jpg", otherBase + "-trailer.mp4",
		// 前缀相近但属于别的视频
		filepath.Join(dir, "ABP-1234-poster.jpg"),
		// 百位数字的番号不能被当成前缀
		filepath.Join(dir, "ABP-12345.nfo"),
		// 无前缀的公共图片
		filepath.Join(dir, "poster.jpg"), filepath.Join(dir, "thumb.jpg"),
	}
	for _, path := range append(append([]string{}, mine...), keep...) {
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	job := &scrapeJob{ID: "inplace", LinkMode: linkModeInPlace}
	removed, err := removeRetryProducts(job, video, scrapeSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != len(mine) {
		t.Fatalf("删除了 %d 个文件：%v", len(removed), removed)
	}
	for _, path := range mine {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("自己的产物没删掉：%s", path)
		}
	}
	for _, path := range keep {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("误删了别人的文件：%s：%v", path, err)
		}
	}
}

// 重新刮削改过文件名时，旧名字下的产物也要清掉，但只能清同目录里属于这条记录的。
func TestRemoveRetryProductsInPlaceCleansRenamedVideo(t *testing.T) {
	dir := t.TempDir()
	oldVideo := filepath.Join(dir, "ABP-123.mp4")
	newVideo := filepath.Join(dir, "ABP-123-中文.mp4")
	oldBase := filepath.Join(dir, "ABP-123")
	newBase := filepath.Join(dir, "ABP-123-中文")
	otherBase := filepath.Join(dir, "ABP-124")

	mine := []string{oldBase + ".nfo", oldBase + "-poster.jpg", newBase + ".nfo", newBase + "-poster.jpg"}
	keep := []string{newVideo, otherBase + ".nfo", otherBase + "-poster.jpg"}
	for _, path := range append(append([]string{}, mine...), keep...) {
		if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	job := &scrapeJob{ID: "renamed", LinkMode: linkModeInPlace, Path: oldVideo, Output: newVideo}
	removed, err := removeRetryProducts(job, newVideo, scrapeSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != len(mine) {
		t.Fatalf("删除了 %d 个文件：%v", len(removed), removed)
	}
	for _, path := range keep {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("误删了别的文件：%s：%v", path, err)
		}
	}
}

// 原地整理下没有前缀的共用图片不能动，否则会删掉同目录其它视频的封面。
func TestIsInPlaceProductOfRules(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"ABP-123.nfo", true},
		{"ABP-123.mdc.json", true},
		{"ABP-123-poster.jpg", true},
		{"ABP-123-poster.original.png", true},
		{"ABP-123-thumb.webp", true},
		{"ABP-123-fanart.png", true},
		{"ABP-123-extrafanart-007.jpg", true},
		{"ABP-123-trailer.mp4", true},
		{"ABP-123.srt", false},
		{"ABP-123-中文.ass", false},
		{"ABP-123-notes.txt", false},
		{"ABP-123-extrafanart-custom.jpg", false},
		{"ABP-1234-poster.jpg", false},
		{"ABP-12345.nfo", false},
		{"poster.jpg", false},
		{"ABP-123", false},
	}
	for _, c := range cases {
		if got := isInPlaceProductOf("ABP-123", c.name); got != c.want {
			t.Errorf("isInPlaceProductOf(%q) = %v，期望 %v", c.name, got, c.want)
		}
	}
}
