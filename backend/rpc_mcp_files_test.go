package main

// MCP 文件传输走完整的 dispatch、连接前缀和本机 S3 HTTP 服务。

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func setupMCPFiles(t *testing.T) *fakeS3 {
	t.Helper()
	resetSessions()
	t.Cleanup(resetSessions)
	fake := newFakeS3()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := ConnConfig{
		Provider: ProviderS3, Endpoint: srv.URL, PathStyle: true,
		AccessKeyID: "AK", AccessKeySecret: "SK",
		Bucket: "bucket-files", ObjectPrefix: "team/",
	}
	d, err := newDriver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	putSession("rw", cfg, d)
	cfg.ReadOnly = true
	putSession("ro", cfg, d)
	return fake
}

func callMCPFile(t *testing.T, tool string, args map[string]interface{}, wantErr bool) map[string]interface{} {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{"tool": tool, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	result, rerr := call(t, "mcp/call", string(params))
	if rerr != nil {
		t.Fatalf("%s 返回 JSON-RPC 错误: %s", tool, rerr.Message)
	}
	res := result.(map[string]interface{})
	if res["isError"] != wantErr {
		t.Fatalf("%s 期望 isError=%v，实际返回 %#v", tool, wantErr, res)
	}
	if wantErr {
		return nil
	}
	text := res["content"].([]map[string]interface{})[0]["text"].(string)
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		t.Fatalf("%s 结果不是 JSON 对象: %v, %q", tool, err, text)
	}
	return data
}

func TestMCPFiles_BinaryRoundTrip(t *testing.T) {
	fake := setupMCPFiles(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "上传 文件.bin")
	dst := filepath.Join(dir, "下载 文件.bin")
	const key = "docs/data.bin"
	data := bytes.Repeat([]byte{0x00, 0xff, 0x80, 0x0d, 0x0a}, 16384)
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(result map[string]interface{}, localPath string) {
		t.Helper()
		if result["bucket"] != "bucket-files" || result["path"] != key ||
			result["local_path"] != filepath.ToSlash(localPath) || result["size"] != float64(len(data)) {
			t.Fatalf("传输结果不符: %#v", result)
		}
	}
	check(callMCPFile(t, "oss_upload_file", map[string]interface{}{
		"connectionId": "rw", "path": key, "local_path": src,
	}, false), src)
	fake.mu.Lock()
	obj := fake.get("bucket-files", "team/"+key)
	fake.mu.Unlock()
	if obj == nil || !bytes.Equal(obj.data, data) {
		t.Fatal("默认桶下未找到带连接前缀的完整二进制对象")
	}
	check(callMCPFile(t, "oss_download_file", map[string]interface{}{
		"connectionId": "ro", "path": key, "local_path": dst,
	}, false), dst)
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("只读连接下载内容不符，得到 %d 字节，错误 %v", len(got), err)
	}
}

func TestMCPFiles_UploadReadOnlyAndOverwrite(t *testing.T) {
	fake := setupMCPFiles(t)
	fake.put("bucket-files", "team/a.txt", &fakeS3Object{data: []byte("old"), contentType: "text/plain", etag: "e1"})
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkRemote := func(want string) {
		t.Helper()
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if obj := fake.get("bucket-files", "team/a.txt"); obj == nil || string(obj.data) != want {
			t.Fatalf("云端对象内容应为 %q，实际为 %#v", want, obj)
		}
	}
	args := map[string]interface{}{"connectionId": "rw", "path": "a.txt", "local_path": src}
	callMCPFile(t, "oss_upload_file", args, true)
	checkRemote("old")
	args["overwrite"] = true
	args["connectionId"] = "ro"
	callMCPFile(t, "oss_upload_file", args, true)
	checkRemote("old")
	args["connectionId"] = "rw"
	callMCPFile(t, "oss_upload_file", args, false)
	checkRemote("new")
}

func TestMCPFiles_DownloadRefusesExistingFile(t *testing.T) {
	fake := setupMCPFiles(t)
	fake.put("bucket-files", "team/a.txt", &fakeS3Object{data: []byte("remote"), contentType: "text/plain", etag: "e1"})
	dst := filepath.Join(t.TempDir(), "existing.txt")
	if err := os.WriteFile(dst, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	callMCPFile(t, "oss_download_file", map[string]interface{}{
		"connectionId": "rw", "path": "a.txt", "local_path": dst,
	}, true)
	if got, err := os.ReadFile(dst); err != nil || string(got) != "local" {
		t.Fatalf("原有本地文件被改变: %q, %v", got, err)
	}
}

func TestMCPFiles_EmptyAndDefaultDownload(t *testing.T) {
	fake := setupMCPFiles(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	src := filepath.Join(home, "empty.txt")
	if err := os.WriteFile(src, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	args := map[string]interface{}{"connectionId": "rw", "bucket": "other-bucket", "path": "dir/empty", "local_path": src}
	callMCPFile(t, "oss_upload_file", args, false)
	fake.mu.Lock()
	obj := fake.get("other-bucket", "team/dir/empty")
	fake.mu.Unlock()
	if obj == nil || obj.contentType != "text/plain" {
		t.Fatalf("未使用指定桶或未按本地扩展名推断 MIME: %#v", obj)
	}
	delete(args, "local_path")
	info := callMCPFile(t, "oss_download_file", args, false)
	dst := filepath.Join(home, "Downloads", "empty")
	if info["local_path"] != filepath.ToSlash(dst) || info["size"] != float64(0) {
		t.Fatalf("默认下载结果错误: %#v", info)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() != 0 {
		t.Fatalf("未下载空文件: %v, %v", fi, err)
	}
}

func TestMCPFiles_PathRestrictions(t *testing.T) {
	driver := &mockDriver{objects: map[string]mockObject{"file": {data: []byte("abc")}}}
	withTestSession(t, ConnConfig{Bucket: "test"}, driver)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, home)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "relative.txt", home, outside, home + "/../outside.txt"} {
		callMCPFile(t, "oss_upload_file", map[string]interface{}{
			"path": "file", "local_path": name, "picked": true, "overwrite": true,
		}, true)
	}
	dst := filepath.Join(home, "test.txt")
	for _, args := range []map[string]interface{}{
		{"local_path": dst},
		{"path": "dir/", "local_path": dst},
		{"path": "../file", "local_path": dst},
		{"path": "file", "local_path": "relative.txt"},
		{"path": "file", "local_path": filepath.Join(root, "escape.txt"), "picked": true},
		{"path": "file", "local_path": home + "/../escape.txt"},
	} {
		callMCPFile(t, "oss_download_file", args, true)
	}
	t.Run("Symlink", func(t *testing.T) {
		link := filepath.Join(home, "link")
		if err := os.Symlink(root, link); err != nil {
			t.Skipf("当前系统无法创建符号链接: %v", err)
		}
		callMCPFile(t, "oss_upload_file", map[string]interface{}{
			"path": "file", "local_path": filepath.Join(link, "outside.txt"), "overwrite": true,
		}, true)
		callMCPFile(t, "oss_download_file", map[string]interface{}{
			"path": "file", "local_path": filepath.Join(link, "new", "out.txt"),
		}, true)
		if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
			t.Fatalf("在链接目标下创建了目录: %v", err)
		}
	})
}

type brokenMCPStream struct{ *mockDriver }

func (d *brokenMCPStream) OpenStream(bucket, path string) (io.ReadCloser, error) {
	return io.NopCloser(io.MultiReader(bytes.NewBufferString("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
}

func TestMCPFiles_TransferErrors(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "file")
	withTestSession(t, ConnConfig{Bucket: "test"}, &brokenMCPStream{&mockDriver{}})
	args := map[string]interface{}{"path": "file", "local_path": name}
	callMCPFile(t, "oss_download_file", args, true)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("中断后下载目录应为空: %v, %v", files, err)
	}
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	withTestSession(t, ConnConfig{Bucket: "test"}, &statErrorDriver{&mockDriver{}})
	callMCPFile(t, "oss_upload_file", args, true)
}
